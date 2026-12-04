//go:build integration

package main

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func testSelectedConversions(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	base := readFile(t, path) + `
variable "pick" {
  type=bool
  nullable=false
}
variable "other" { type=bool }
variable "extra" { type=list(string) }
variable "numbers" { type=list(number) }
locals {
  bad=jsonencode({size={min=18,max=7},message=var.mark})
  second=jsonencode({size={min=9,max=4},message=var.mark})
  input_rules=[local.bad]
  numeric_prefix=concat(tolist([8]),var.numbers)
  marked_message=concat(tolist([jsonencode({size={min=14,max=3},message=sensitive(var.mark)})]),var.extra)
  prefix=concat(tolist([local.bad]),var.extra)
  suffix=concat(var.extra,tolist([local.bad]))
  stored_prefix=concat(tolist([sensitive(local.bad)]),var.extra)
  selected=true ? local.input_rules : []
  shape = length([var.mark])==1
  record={slot=var.mark}
  enabled=true
  guarded = try(true || (var.pick?"invalid":"true"),false) ? local.bad : jsonencode({unique=true})
  nested=true ? [{rules=local.input_rules,n=1}] : [{rules=[],n="2"},{rules=[],n="3"}]
}
`
	const title = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const message = "size.max must be at least min"
	for _, tc := range []struct{ name, rules, span string }{
		{"true tuple", `true ? [local.bad] : []`, "7"},
		{"false tuple", `false ? [] : [local.bad]`, "7"},
		{"alias", `local.selected`, "7"},
		{"index", `[local.selected[0]]`, "7"},
		{"converted object key", `[(true ? {bad=local.bad} : {other=local.second}).bad]`, "7"},
		{"known comprehension", `true ? [for rule in local.input_rules:rule] : []`, "7"},
		{"list with an unchanged nested prefix", `[tolist([local.prefix])[0][0]]`, "7"},
		{"map with an unchanged nested prefix", `[tomap({r=local.prefix}).r[0]]`, "7"},
		{"conditional with an unchanged nested prefix", `[(true ? [local.prefix] : [])[0][0]]`, "7"},
		{"ambiguous nested position", `[tolist([local.suffix])[0][0]]`, ""},
		{"protected nested position", `[tomap({r=local.stored_prefix}).r[0]]`, ""},
		{"changed nested result uses string type", `[jsonencode({regexp={pattern=tolist([local.numeric_prefix,tolist(["9"])])[0][0]}})]`, ""},
		{"stored nested marked message", `[(true ? [local.marked_message] : [])[0][0]]`, ""},
		{"protected nested conditional", `[(true ? [local.stored_prefix] : [])[0][0]]`, ""},
		{"nested object", `local.nested[0].rules`, "7"},
		{"marked sibling", `true ? [sensitive(local.bad),local.second] : []`, "4"},
		{"unknown selector", `var.pick ? [local.bad] : []`, ""},
		{"constructed map keys", `[length(keys(local.record))==1 ? local.bad : jsonencode({unique=true})]`, "7"},
		{"caught fixed constructor length", `[try(local.shape,false) ? local.bad : jsonencode({unique=true})]`, "7"},
		{"caught fallible constructor length", `[try(length([tonumber(var.mark)])==1,false) ? local.bad : jsonencode({unique=true})]`, ""},
		{"new converted shape", `local.shape ? [local.bad] : []`, "7"},
		{"converted public comparison", `local.enabled || var.mark=="on" ? [local.bad] : []`, "7"},
		{"converted unsafe string comparison", `try(local.enabled || var.mark, false) ? [local.bad] : []`, ""},
		{"stable string comparison", `local.enabled || var.mark=="on" ? [local.bad] : [jsonencode({unique=true})]`, "7"},
		{"multiple public Boolean inputs", `local.enabled || var.pick || var.other ? [local.bad] : [jsonencode({unique=true})]`, "7"},
		{"fixed shape selects a scalar", `[local.shape ? local.bad : jsonencode({unique=true})]`, "7"},
		{"fallible conversion in new collection", `(true || (var.pick?"invalid":"true")) ? [local.bad] : []`, ""},
		{"failure caught by caller", `try((true || (var.pick?"invalid":"true")) ? [local.bad] : [], [jsonencode({unique=true})])`, ""},
		{"fallible guard in stored rule", `true ? [local.guarded] : []`, ""},
		{"fallible guard", `try(true || (var.pick?"invalid":"true"),false) ? [local.bad] : []`, ""},
		{"safe guard", `try(true || (var.pick?"false":"true"),false) ? [local.bad] : []`, "7"},
		{"unselected whole mark", `true ? [local.bad] : sensitive([])`, ""},
		{"private stored string", `true ? [jsonencode({size={min=18,max=7},message=sensitive(var.mark)}),local.second] : []`, "4"},
		{"fallback after failed index", `[try(local.selected[3],jsonencode({unique=true}))]`, ""},
		{"unknown set order", `[tolist(true ? toset([local.bad,var.mark]) : toset([]))[0]]`, ""},
		{"marked selector", `sensitive(true) ? [local.bad] : []`, ""},
		{"unselected arm", `true ? [] : [local.bad]`, ""},
		{"primitive becomes valid string", `[jsonencode({in=[(true ? [8] : ["9","10"])[0]]})]`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := replaceOnce(t, base, title, tc.rules)
			writeFile(t, path, src)
			command(t, root, 0, "terraform", "validate")
			if tc.span != "" {
				lintSpans(t, root, "main.tf", src, map[string]string{message: tc.span})
				if tc.span == "7" {
					src = replaceOnce(t, src, "min=18", "min=1")
				} else {
					src = replaceOnce(t, src, "min=9", "min=1")
				}
				writeFile(t, path, src)
			}
			lint(t, root)
		})
	}
	t.Run("explicit conversions retain authored public terms", func(t *testing.T) {
		const mixed = `
variable "stored" {
  type = string
  sensitive = true
  default = "{\"size\":{\"min\":16,\"max\":6}}"
}
locals { mixed = jsonencode({size={min=16,max=6},message=sensitive(var.mark)}) }
`
		for _, tc := range []struct {
			name, rules     string
			hasPublicBounds bool
		}{
			{"list", `tolist([local.mixed])`, true},
			{"list selection", `[tolist([local.mixed])[0]]`, true},
			{"map selection", `[tomap({x=local.mixed}).x]`, true},
			{"explicitly protected rule", `tolist([sensitive(local.mixed)])`, false},
			{"stored string", `[tomap({x=var.stored}).x]`, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := replaceOnce(t, base, title, tc.rules) + mixed
				writeFile(t, path, src)
				command(t, root, 0, "terraform", "validate")
				if tc.hasPublicBounds {
					lintSpans(t, root, "main.tf", src, map[string]string{message: "6"})
					writeFile(t, path, replaceOnce(t, src, "min=16", "min=1"))
				}
				lint(t, root)
			})
		}
	})
	t.Run("opaque call in a scoped guard", func(t *testing.T) {
		guard := `try(length([file(each.value)]) == 1, false)`
		for _, tc := range []struct{ name, rules string }{
			{"selected list member", `[(GUARD ? [local.bad] : [jsonencode({unique=true}),jsonencode({unique=true})])[0]]`},
			{"selected map member", `[(GUARD ? {v=local.bad} : {v=jsonencode({unique=true}),n=local.bad}).v]`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				file := filepath.Join(root, tc.name+".txt")
				resource := `resource "contentful_content_type" "article" {`
				source := replaceOnce(t, base, resource, resource+"\n  for_each = {site="+strconv.Quote(file)+"}")
				// Keep the expanded fields attribute available to the host.
				source = replaceOnce(t, source, "    local.rich_field,\n", "")
				source = replaceOnce(t, source, title, strings.ReplaceAll(tc.rules, "GUARD", guard))
				writeFile(t, path, source)
				command(t, root, 0, "terraform", "validate")
				lint(t, root)
				t.Setenv("TF_VAR_mark", "bold")
				lint(t, root)
				writeFile(t, file, "present")
				lint(t, root, message)
				writeFile(t, path, replaceOnce(t, source, "min=18", "min=1"))
				lint(t, root)
			})
		}
	})
	t.Run("resource guard inherits its binding", func(t *testing.T) {
		for _, tc := range []struct {
			name, choice string
			reports      bool
		}{
			{"caught conversion", "invalid", false},
			{"convertible alternatives", "false", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := replaceOnce(t, base, `resource "contentful_content_type" "article" {`, `resource "contentful_content_type" "article" {
  for_each = { site={flag=local.flag} }`)
				src = replaceOnce(t, src, title, `[each.value.flag ? local.bad : jsonencode({unique=true})]`) +
					"\nlocals { flag=try(true || (var.pick ? " + strconv.Quote(tc.choice) + ` : "true"),false) }` + "\n"
				writeFile(t, path, src)
				command(t, root, 0, "terraform", "validate")
				if tc.reports {
					lintSpans(t, root, "main.tf", src, map[string]string{message: "7"})
					writeFile(t, path, replaceOnce(t, src, "min=18", "min=1"))
				}
				lint(t, root)
			})
		}
	})
	t.Run("separate instance bounds", func(t *testing.T) {
		src := replaceOnce(t, base, `resource "contentful_content_type" "article" {`, `resource "contentful_content_type" "article" {
  for_each = { first=3, second=5 }`)
		src = replaceOnce(t, src, title, `true ? [jsonencode({size={min=8,max=each.value},message=var.mark})] : []`)
		for _, tc := range []struct {
			first, second string
			count         int
		}{
			{"3", "5", 2}, {"10", "5", 1}, {"3", "10", 1}, {"10", "10", 0},
		} {
			current := replaceOnce(t, src, "first=3, second=5", "first="+tc.first+", second="+tc.second)
			writeFile(t, path, current)
			command(t, root, 0, "terraform", "validate")
			sarifIdentities(t, root, tc.count)
			for _, issue := range domainIssues(t, root, tc.count) {
				if !strings.Contains(issue.Message, message) {
					t.Fatal(issue)
				}
				checkSpan(t, issue.Range, "main.tf", current, "each.value")
			}
		}
	})
	t.Run("primitive conversion inside number bounds", func(t *testing.T) {
		const conditional = `true ? [8] : ["9","10"]`
		src := replaceOnce(t, base, title, `[jsonencode({size={min=(`+conditional+`)[0]}})]`)
		writeFile(t, path, src)
		command(t, root, 0, "terraform", "validate")
		lint(t, root, "size.min must be number (got string)")
		writeFile(t, path, replaceOnce(t, src, `["9","10"]`, "[9,10]"))
		lint(t, root)
	})
}
