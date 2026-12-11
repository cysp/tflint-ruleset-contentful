//go:build integration

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func testConditionalAgreement(t *testing.T) {
	t.Run("partial arms", testPartialConditionalArms)

	const original = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const defs = "\nvariable \"pick\" { type = bool }\n"
	const selectBounds = "var.pick ? {size={min=9,max=2}} : {size={min=8,max=1}}"
	const issue = "size.max must be at least min"
	for _, tc := range []struct{ name, rule, condition, wanted string }{
		{"payload", "jsonencode(" + selectBounds + ")", selectBounds, issue + ` (at "/size/max")`},
		{"subobject", "jsonencode({size=var.pick ? {min=9,max=2} : {min=8,max=1}})", "var.pick ? {min=9,max=2} : {min=8,max=1}", issue + ` (at "/max")`},
		{"encoded arms", "var.pick ? jsonencode({size={min=9,max=2}}) : jsonencode({size={min=8,max=1}})", "var.pick ? jsonencode({size={min=9,max=2}}) : jsonencode({size={min=8,max=1}})", issue + ` (at "/size/max")`},
		{"other selector", "var.pick ? jsonencode({unique=1}) : jsonencode({unique=2})", "var.pick ? jsonencode({unique=1}) : jsonencode({unique=2})", "unique must be boolean (got number)" + ` (at "/unique")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			p := filepath.Join(root, "main.tf")
			src := replaceOnce(t, readFile(t, p), original, "["+tc.rule+"]") + defs
			writeFile(t, p, src)
			command(t, root, 0, "terraform", "validate")
			lintSpans(t, root, "main.tf", src, map[string]string{tc.wanted: tc.condition})
			if strings.Contains(tc.rule, "min=8") {
				writeFile(t, p, replaceOnce(t, src, "min=8", "min=0"))
			} else {
				writeFile(t, p, replaceOnce(t, src, "unique=2", "unique=true"))
			}
			lint(t, root)
		})
	}
	t.Run("validation list and field collections", func(t *testing.T) {
		const list = "var.pick ? [jsonencode({size={min=9,max=2}})] : [jsonencode({size={min=8,max=1}})]"
		const field = `{id="title",name="Title",type="Symbol",required=true,localized=false,validations=[jsonencode({size={min=9,max=2}})]}`
		selected := "var.pick ? " + field + " : " + strings.Replace(field, "min=9", "min=8", 1)
		const extra = `{id="subtitle",name="Subtitle",type="Symbol",required=false,localized=false,validations=[]}`
		fields := "var.pick ? [" + field + "," + extra + "] : [" + strings.Replace(field, "min=9", "min=8", 1) + "]"
		const item = `{type="Symbol",validations=[jsonencode({size={min=8,max=2}})]}`
		items := "var.pick ? " + item + " : " + strings.Replace(item, "min=8", "min=9", 1)
		const rich = `var.pick ? [jsonencode({enabledNodeTypes=["embedded-resource-block"]})] : [jsonencode({enabledNodeTypes=["embedded-resource-block","paragraph"]})]`
		const richRule = `var.pick ? jsonencode({enabledNodeTypes=["embedded-resource-block"]}) : jsonencode({enabledNodeTypes=["embedded-resource-block","paragraph"]})`
		for _, tc := range []struct{ name, fields, span, message, before, after string }{
			{"rules", "[" + strings.Replace(field, "[jsonencode({size={min=9,max=2}})]", list, 1) + "]", list, issue + ` (at "/0/size/max")`, "min=8", "min=1"},
			{"field", "concat([" + selected + "],var.pick ? [" + extra + "] : [])", selected, issue + ` (at "/validations/0/size/max")`, "min=8", "min=1"},
			{"fields", fields, fields, issue + ` (at "/0/validations/0/size/max")`, "min=8", "min=1"},
			{"items", `[{id="tags",name="Tags",type="Array",required=false,localized=false,items=` + items + "}]", items, issue + ` (at "/validations/0/size/max")`, "min=8", "min=1"},
			{"resource nodes", "[merge(local.rich_field,{validations=" + rich + "})]", rich, `enabled embedded-resource-block requires nodes.embedded-resource-block.allowedResources (at "/0/enabledNodeTypes/0")`, `"embedded-resource-block","paragraph"`, `"paragraph"`},
			{"encoded resource node rule", "[merge(local.rich_field,{validations=[" + richRule + "]})]", richRule, `enabled embedded-resource-block requires nodes.embedded-resource-block.allowedResources (at "/enabledNodeTypes/0")`, `"embedded-resource-block","paragraph"`, `"paragraph"`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				root := fixture(t)
				path := filepath.Join(root, "override.tf")
				source := `resource "contentful_content_type" "article" {
  fields = ` + tc.fields + "\n}\n"
				writeFile(t, path, source)
				writeFile(t, filepath.Join(root, "inputs.tf"), defs)
				command(t, root, 0, "terraform", "validate")
				lintSpans(t, root, "override.tf", source, map[string]string{tc.message: tc.span})
				for _, pick := range []string{"true", "false"} {
					t.Run(pick, func(t *testing.T) {
						t.Setenv("TF_VAR_pick", pick)
						lint(t, root, strings.Split(tc.message, " (at ")[0])
					})
				}
				writeFile(t, path, replaceOnce(t, source, tc.before, tc.after))
				lint(t, root)
			})
		}
	})
	t.Run("a field choice controls which checks apply", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "inputs.tf"), defs)
		path := filepath.Join(root, "override.tf")
		const checks = `items={type="Symbol",validations=[jsonencode(var.pick ? {size={min=9,max=2}} : {size={min=8,max=1}})]}`
		source := `resource "contentful_content_type" "article" {
  fields = [{id="title",name="Title",localized=false,required=true,type=var.pick ? "Array" : "Symbol",` + checks + `}]
}`
		writeFile(t, path, source)
		lint(t, root)
		for _, pick := range []string{"true", "false"} {
			t.Run(pick, func(t *testing.T) {
				t.Setenv("TF_VAR_pick", pick)
				if pick == "true" {
					lint(t, root, issue)
				} else {
					lint(t, root)
				}
			})
		}
		source = strings.Replace(source, `"Array" : "Symbol"`, `"Text" : "Symbol"`, 1)
		source = replaceOnce(t, source, checks, `validations=[jsonencode(var.pick ? {size={min=9,max=2}} : {size={min=8,max=1}})]`)
		writeFile(t, path, source)
		lint(t, root, issue)
	})
	t.Run("uncertain or protected choices", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		base := readFile(t, path) + defs
		for _, rule := range []string{
			"jsonencode(sensitive(var.pick) ? {size={min=9,max=2}} : {size={min=8,max=1}})",
			"jsonencode(var.pick ? sensitive({size={min=9,max=2}}) : {size={min=8,max=1}})",
			"jsonencode(var.pick ? {regexp={pattern=123,flags=\"\"}} : {regexp={pattern=456}})",
			"jsonencode(var.pick ? {size={min=9,max=2}} : {size={min=8,max=element([],0)}})",
		} {
			writeFile(t, path, replaceOnce(t, base, original, "["+rule+"]"))
			lint(t, root)
		}
	})
	t.Run("protection survives an unmarked function result", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const rule = `jsonencode(var.pick ? {size={min=9,max=local.cap}} : {size={min=8,max=1}})`
		const inputs = `
variable "probe" {
  type = string
  sensitive = true
}
locals { cap = can(tobool(var.probe)) ? 2 : 10 }
`
		source := replaceOnce(t, readFile(t, path), original, "["+rule+"]") + defs + inputs
		for _, protected := range []bool{true, false} {
			current := source
			if !protected {
				current = strings.Replace(current, "type = string\n  sensitive = true\n}", "type = string\n  sensitive = false\n}", 1)
			}
			writeFile(t, path, current)
			for _, probe := range []string{"true", "invalid"} {
				t.Setenv("TF_VAR_probe", probe)
				if !protected && probe == "true" {
					lint(t, root, issue)
				} else {
					lint(t, root)
				}
			}
		}
	})
	t.Run("instance inputs", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "override.tf")
		writeFile(t, filepath.Join(root, "inputs.tf"), defs)
		const choice = "var.pick ? {size={min=8,max=each.value}} : {size={min=9,max=each.value}}"
		source := `resource "contentful_content_type" "article" {
  for_each = {article=2}
  fields = [{id="title",name="Title",type="Symbol",localized=false,required=true,validations=[jsonencode(` + choice + `)]}]
}`
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "override.tf", source, map[string]string{issue + ` (at "/size/max")`: choice})
		writeFile(t, path, replaceOnce(t, source, "article=2", "article=12"))
		lint(t, root)
		writeFile(t, path, replaceOnce(t, source, "min=9", "min=1"))
		lint(t, root)
		byCount := strings.ReplaceAll(replaceOnce(t, source, "for_each = {article=2}", "count = 2"), "each.value", "count.index")
		writeFile(t, path, byCount)
		lint(t, root, issue)
		writeFile(t, path, replaceOnce(t, byCount, "count = 2", "count = 0"))
		lint(t, root)
		for _, input := range []string{"true", "invalid"} {
			t.Setenv("TF_VAR_probe", input)
			writeFile(t, filepath.Join(root, "inputs.tf"), defs+"\nvariable \"probe\" {\n type=string\n sensitive=true\n}\n")
			writeFile(t, path, replaceOnce(t, source, "article=2", "article=(can(tobool(var.probe)) ? 2 : 12)"))
			lint(t, root)
		}
	})
	t.Run("instance member provenance", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		writeFile(t, filepath.Join(root, "inputs.tf"), defs+`
variable "probe" {
  type = string
  sensitive = true
}
`)
		const choice = "var.pick ? {size={min=8,max=each.value.cap}} : {size={min=9,max=each.value.cap}}"
		const row = `{cap=2, note=sensitive("private")}`
		const rows = "{article=" + row + "}"
		const resource = `resource "contentful_content_type" "article" {`
		source := replaceOnce(t, readFile(t, path), resource, resource+"\n  for_each = "+rows)
		source = replaceOnce(t, source, original, "[jsonencode("+choice+")]")
		for _, tc := range []struct{ name, config string }{
			{"public cap", source},
			{"local rows", replaceOnce(t, source, rows, "local.rows") + "\nlocals { rows = " + rows + " }\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				writeFile(t, path, tc.config)
				command(t, root, 0, "terraform", "validate")
				lintSpans(t, root, "main.tf", tc.config, map[string]string{issue + ` (at "/size/max")`: choice})
				writeFile(t, path, replaceOnce(t, tc.config, "min=9", "min=1"))
				lint(t, root)
				writeFile(t, path, replaceOnce(t, tc.config, "cap=2", "cap=12"))
				lint(t, root)
			})
		}
		for _, tc := range []struct{ name, before, after string }{
			{"sensitive cap", "cap=2", "cap=sensitive(2)"},
			{"cap from protected conversion", "cap=2", "cap=can(tobool(var.probe)) ? 2 : 12"},
			{"protected instance key", "article=", `(can(tobool(var.probe)) ? "article" : "other")=`},
			{"protected member key", "cap=2", `cap=2, (can(tobool(var.probe)) ? "cap" : "other")=12`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				writeFile(t, path, replaceOnce(t, source, tc.before, tc.after))
				for _, probe := range []string{"true", "invalid"} {
					t.Setenv("TF_VAR_probe", probe)
					lint(t, root)
				}
			})
		}
	})
	t.Run("independent bounds", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const bounds = "jsonencode({size={min=var.pick ? 8 : 9,max=var.other ? 2 : 1}})"
		source := replaceOnce(t, readFile(t, path), original, "["+bounds+"]") + defs + "\nvariable \"other\" { type=bool }\n"
		writeFile(t, path, source)
		lintSpans(t, root, "main.tf", source, map[string]string{issue: "var.other ? 2 : 1"})
		// The two mixed bindings must also agree. With this change one of
		// the four combinations admits a value (min=8, max=8).
		writeFile(t, path, replaceOnce(t, source, "2 : 1", "8 : 1"))
		lint(t, root)
	})
}

func testPartialConditionalArms(t *testing.T) {
	const original = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const problem = "size.max must be at least min"
	const defs = `
variable "pick" {
  type = bool
  nullable = false
}
variable "note" { type = string }
locals {
  left  = {size = {min = 9, max = 2}, message = var.note}
  right = {size = {min = 8, max = 3}, message = var.note}
  a = jsonencode(local.left)
  b = jsonencode(local.right)
}
`
	for _, tc := range []struct{ name, rules, span, path string }{
		{"object", "[jsonencode(var.pick ? local.left : local.right)]", "var.pick ? local.left : local.right", "/size/max"},
		{"encoded strings", "[var.pick ? local.a : local.b]", "var.pick ? local.a : local.b", "/size/max"},
		{"validation list", "var.pick ? [local.a] : [local.b]", "var.pick ? [local.a] : [local.b]", "/0/size/max"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			path := filepath.Join(root, "main.tf")
			src := replaceOnce(t, readFile(t, path), original, tc.rules) + defs
			writeFile(t, path, src)
			command(t, root, 0, "terraform", "validate")
			lintSpans(t, root, "main.tf", src, map[string]string{problem + ` (at "` + tc.path + `")`: tc.span})
			fixed := replaceOnce(t, src, "min = 9", "min = 1")
			writeFile(t, path, fixed)
			lint(t, root)
			for _, pick := range []string{"false", "true"} {
				t.Run(pick, func(t *testing.T) {
					t.Setenv("TF_VAR_pick", pick)
					if pick == "false" {
						lint(t, root, problem)
					} else {
						lint(t, root)
					}
				})
			}
			writeFile(t, path, replaceOnce(t, fixed, "min = 8", "min = 2"))
			lint(t, root)
			writeFile(t, path, replaceOnce(t, src, "nullable = false", "nullable = false\n  sensitive = true"))
			lint(t, root)
		})
	}

	t.Run("literal encoded arm", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const choice = `var.pick ? local.a : "{\"size\":{\"min\":8,\"max\":3}}"`
		src := replaceOnce(t, readFile(t, path), original, "["+choice+"]") + defs
		writeFile(t, path, src)
		lintSpans(t, root, "main.tf", src, map[string]string{problem + ` (at "/size/max")`: choice})
		writeFile(t, path, replaceOnce(t, src, `\"min\":8`, `\"min\":1`))
		lint(t, root)
	})
	t.Run("binding changes the collection conversion", func(t *testing.T) {
		for _, tc := range []struct{ name, rule string }{
			{"untyped tuple members", `[jsonencode(var.pick ? {in=[true,var.x]} : {in=[false,var.x,var.y]})]`},
			{"encoded set members", `[var.pick ? jsonencode({in=toset([true,var.x])}) : jsonencode({in=toset([true,var.y])})]`},
			{"decoded member type", `[var.pick ? jsonencode({in=toset([true,jsondecode(var.note)])}) : jsonencode({in=toset([false,jsondecode(var.note)])})]`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				root := fixture(t)
				path := filepath.Join(root, "main.tf")
				src := replaceOnce(t, readFile(t, path), original, tc.rule) + defs + "\nvariable \"x\" {}\nvariable \"y\" {}\n"
				writeFile(t, path, src)
				lint(t, root)
				t.Setenv("TF_VAR_x", "abc")
				t.Setenv("TF_VAR_y", "xyz")
				t.Setenv("TF_VAR_note", `"abc"`)
				for _, pick := range []string{"true", "false"} {
					t.Setenv("TF_VAR_pick", pick)
					lint(t, root)
				}
			})
		}
	})
	t.Run("unresolved set position", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const marks = `{enabledMarks=toset(["itlaic",var.known_mark]), message=var.note}`
		const choice = "var.pick ? " + marks + " : " + marks
		src := replaceOnce(t, readFile(t, path), "validations = local.rules", "validations = [jsonencode("+choice+")]") + defs + "\nvariable \"known_mark\" { type=string }\n"
		writeFile(t, path, src)
		lint(t, root)
		t.Setenv("TF_VAR_known_mark", "bold")
		t.Setenv("TF_VAR_note", "stored")
		lintSpans(t, root, "main.tf", src, map[string]string{`unknown enabledMarks value "itlaic"; did you mean "italic"? (at "/enabledMarks/1")`: choice})
		writeFile(t, path, strings.ReplaceAll(src, "itlaic", "italic"))
		lint(t, root)
	})
	t.Run("implicit set conversion", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const choice = `var.pick ? {enabledMarks=["itlaic",var.known_mark]} : {enabledMarks=var.held}`
		src := replaceOnce(t, readFile(t, path), "validations = local.rules", "validations = [jsonencode("+choice+")]") + defs + `
variable "known_mark" { type=string }
variable "held" {
  type=set(string)
  default=["itlaic"]
}
`
		writeFile(t, path, src)
		lint(t, root)
		t.Setenv("TF_VAR_known_mark", "bold")
		lint(t, root)
		for _, pick := range []string{"true", "false"} {
			t.Setenv("TF_VAR_pick", pick)
			lint(t, root, `unknown enabledMarks value "itlaic"`)
		}
		writeFile(t, path, strings.ReplaceAll(src, "itlaic", "italic"))
		lint(t, root)
	})
	t.Run("converted bounds", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const choice = "var.pick ? local.left : local.right"
		src := replaceOnce(t, readFile(t, path), original, "[jsonencode("+choice+")]") + defs
		src = replaceOnce(t, src, "min = 8, max = 3", `min = "8", max = 3`)
		writeFile(t, path, src)
		lintSpans(t, root, "main.tf", src, map[string]string{`size.min must be number (got string) (at "/size/min")`: choice})
		src = replaceOnce(t, src, `min = "8"`, "min = 1")
		writeFile(t, path, src)
		lint(t, root)
	})
	t.Run("caught endpoint conversion", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		src := replaceOnce(t, readFile(t, path), original, "[jsonencode(var.pick ? local.left : local.right)]") + defs
		for _, endpoint := range []string{"max = 2", "max = 3"} {
			src = replaceOnce(t, src, endpoint, "max = try(length([tonumber(var.note)]), 10)")
		}
		writeFile(t, path, src)
		lint(t, root)
		t.Setenv("TF_VAR_note", "unconvertible")
		lint(t, root)
		t.Setenv("TF_VAR_note", "5")
		lint(t, root, problem)
	})
	t.Run("reachable fallback", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const rules = `[try(jsonencode(var.pick ? {size={min=8,max=3},message=tostring(tonumber(var.note))} : {size={min=9,max=2},message=tostring(tonumber(var.note))}), jsonencode({size={min=1,max=3}}))]`
		src := replaceOnce(t, readFile(t, path), original, rules) + defs
		writeFile(t, path, src)
		lint(t, root)
		t.Setenv("TF_VAR_note", "unconvertible")
		lint(t, root)
		t.Setenv("TF_VAR_note", "5")
		t.Setenv("TF_VAR_pick", "true")
		lint(t, root, problem)
	})
}
