//go:build integration

package main

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func testSequenceOperations(t *testing.T) {
	t.Run("protection of filtered inputs", testFilteredInputProtection)
	t.Run("sorted marks", testSortedMarks)
	const rules = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const defs = `
variable "pick" { type = bool }
locals {
  good = jsonencode({size = {min = 1, max = 8}})
  bad = jsonencode({size = {min = 8, max = 2}})
  optional = var.pick ? [local.good] : []
}
`
	for _, tc := range []struct{ name, expr string }{
		{"reverse", "reverse(concat(local.optional, [local.bad]))"},
		{"reversed fixed prefix", "[reverse(concat(local.optional, [local.bad]))[0]]"},
		{"reversed fixed suffix", "[element(reverse(concat([local.bad], local.optional)), -1)]"},
		{"two reversed gaps", "[element(reverse(concat([local.good, local.bad], local.optional, [local.good], local.optional)), -2)]"},
		{"flatten", "flatten([[local.bad], local.optional])"},
		{"flattened fixed suffix", "[element(flatten([local.optional, [[local.bad]]]), -1)]"},
		{"flatten preserves scalar protection", "flatten([[[local.bad]], local.optional, [sensitive(local.good)]])"},
		{"compact removes null and empty", `compact(concat([null, "", local.bad], local.optional))`},
		{"compact shared conditional prefix", "compact(var.pick ? [local.bad, local.good] : [local.bad])"},
		{"selected compact prefix", "[compact(var.pick ? [local.bad, local.good] : [local.bad])[0]]"},
		{"distinct keeps first duplicate", "distinct(concat([local.bad, local.bad], local.optional))"},
		{"distinct shared conditional prefix", "distinct(var.pick ? [local.bad, local.good] : [local.bad])"},
		{"selected distinct prefix", "[distinct(var.pick ? [local.bad, local.good] : [local.bad])[0]]"},
		{"compact suffix", "[element(compact(concat(local.optional, [local.bad])), -1)]"},
		{"distinct suffix", "[element(distinct(concat(local.optional, [local.bad])), -1)]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			path := filepath.Join(root, "main.tf")
			source := replaceOnce(t, readFile(t, path), rules, tc.expr) + defs
			writeFile(t, path, source)
			command(t, root, 0, "terraform", "validate")
			lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, path, replaceOnce(t, source, "max = 2", "max = 8"))
			lint(t, root)
		})
	}
	t.Run("flatten stored validation lists", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const definitions = `
locals {
  private_rule = sensitive(jsonencode({size={min=9,max=2}}))
  public_rule  = jsonencode({size={min=8,max=3}, message=var.mark})
  rows = [[local.private_rule], [local.public_rule]]
  groups = {for row in local.rows : "s" => row...}
}
`
		template := readFile(t, path) + definitions
		for _, operand := range []string{"local.rows", "local.groups.s", "[[local.private_rule], [local.public_rule]]"} {
			t.Run(operand, func(t *testing.T) {
				source := replaceOnce(t, template, rules, "flatten("+operand+")")
				writeFile(t, path, source)
				command(t, root, 0, "terraform", "validate")
				lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "3"})
				writeFile(t, path, replaceOnce(t, source, "min=8,max=3", "min=1,max=3"))
				lint(t, root)
			})
		}
		t.Run("protected nested collection", func(t *testing.T) {
			source := replaceOnce(t, template, rules, "flatten(local.rows)")
			source = replaceOnce(t, source, "[local.private_rule],", "sensitive([local.private_rule]),")
			writeFile(t, path, source)
			lint(t, root)
			t.Setenv("TF_VAR_mark", "italic")
			lint(t, root)
		})
		t.Run("nested numeric object attributes remain distinct", func(t *testing.T) {
			const expr = `flatten(local.tables)[0]`
			source := replaceOnce(t, template, rules, "["+expr+`["0"],`+expr+`["1"]]`)
			source += "\nlocals { tables = concat([[{\"0\"=local.private_rule,\"1\"=local.public_rule}]], []) }\n"
			writeFile(t, path, source)
			lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "3"})
			writeFile(t, path, replaceOnce(t, source, "min=8,max=3", "min=1,max=3"))
			lint(t, root)
		})

		t.Run("field context follows each consumer", func(t *testing.T) {
			source := replaceOnce(t, template, "size={min=8,max=3}", "range={min=8}")
			writeFile(t, path, source)
			const fields = `resource "contentful_content_type" "article" {
  fields=[
    {id="one",name="One",type="Symbol",required=true,localized=false,validations=flatten(local.rows)},
    {id="two",name="Two",type="Symbol",required=true,localized=false,validations=flatten(local.rows)},
  ]
}
`
			override := filepath.Join(root, "override.tf")
			writeFile(t, override, fields)
			const msg = "range does not apply to Symbol"
			found := lint(t, root, msg, msg)
			for _, issue := range found {
				checkSpan(t, issue.Range, "override.tf", fields, "local.rows")
			}
			if found[0].Range == found[1].Range {
				t.Fatal("expected distinct consumer locations")
			}
			writeFile(t, override, replaceOnce(t, fields, `name="One",type="Symbol"`, `name="One",type="Number"`))
			if issue := lint(t, root, msg)[0]; issue.Range.Start.Line != 4 {
				t.Fatalf("unexpected remaining location: %+v", issue.Range)
			}
			writeFile(t, override, strings.ReplaceAll(fields, `type="Symbol"`, `type="Number"`))
			lint(t, root)
		})
	})
	t.Run("filters retain the provider's converted element", func(t *testing.T) {
		for _, op := range []string{"compact", "distinct"} {
			t.Run(op, func(t *testing.T) {
				root := fixture(t)
				path := filepath.Join(root, "main.tf")
				source := replaceOnce(t, readFile(t, path), "validations = local.rules", `validations = [jsonencode({enabledMarks = `+
					op+`(concat([false, "false"], var.pick ? ["italic"] : []))})]`) + defs
				writeFile(t, path, source)
				n := 1
				if op == "compact" {
					n = 2
				}
				for i, issue := range domainIssues(t, root, n) {
					if issue.Message != `unknown enabledMarks value "false"` {
						t.Fatalf("unexpected converted mark: %s", issue.Message)
					}
					span := "false"
					if i == 1 {
						span = `"false"`
					}
					checkSpan(t, issue.Range, "main.tf", source, span)
				}
				writeFile(t, path, replaceOnce(t, source, `[false, "false"]`, `["italic", "italic"]`))
				lint(t, root)
			})
		}
	})
	t.Run("shared conditional prefix after type conversion", func(t *testing.T) {
		for _, op := range []string{"compact", "distinct"} {
			t.Run(op, func(t *testing.T) {
				root := fixture(t)
				path := filepath.Join(root, "main.tf")
				const choice = `var.pick ? [false,"bold"] : ["false"]`
				source := replaceOnce(t, readFile(t, path), "validations = local.rules",
					"validations = [jsonencode({enabledMarks="+op+"("+choice+")})]") + defs
				writeFile(t, path, source)
				lintSpans(t, root, "main.tf", source, map[string]string{`unknown enabledMarks value "false" (at "/0")`: choice})
				writeFile(t, path, replaceOnce(t, source, choice, `var.pick ? ["italic","bold"] : ["italic"]`))
				lint(t, root)
			})
		}
	})
	t.Run("distinct with alternative first sources", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const expr = "distinct(concat(var.pick ? [local.same] : [], [local.bad]))"
		source := replaceOnce(t, readFile(t, path), rules, expr) + defs +
			"\nlocals { same = jsonencode({size = {min = 8, max = 2}}) }\n"
		writeFile(t, path, source)
		lintSpans(t, root, "main.tf", source, map[string]string{`size.max must be at least min (at "/0/size/max")`: expr})
		source = replaceOnce(t, source, "same = jsonencode({size = {min = 8, max = 2}})", "same = jsonencode({size = {min = 8, max = 8}})")
		writeFile(t, path, source)
		lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, path, replaceOnce(t, source, "max = 2", "max = 8"))
		lint(t, root)
	})
	t.Run("distinct element type depends on the optional segment", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const choices = `distinct(concat(tolist([false]), var.pick ? tolist(["choice"]) : tolist([]), [true]))`
		source := replaceOnce(t, readFile(t, path), rules, "[jsonencode({in="+choices+"})]") + defs
		writeFile(t, path, source)
		lint(t, root)
		t.Setenv("TF_VAR_pick", "true")
		lint(t, root)
		t.Setenv("TF_VAR_pick", "false")
		const wrong = "in choice must be string or number or null (got boolean)"
		lint(t, root, wrong, wrong)
		fixed := replaceOnce(t, choices, "[false]", `["false"]`)
		writeFile(t, path, replaceOnce(t, source, choices, replaceOnce(t, fixed, "[true]", `["true"]`)))
		lint(t, root)
	})
	t.Run("public non-string distinct preserves a known sibling", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const expr = `[jsonencode({in=concat([true], distinct(var.pick ? [{number=1}] : []))})]`
		source := replaceOnce(t, readFile(t, path), rules, expr) + defs
		writeFile(t, path, source)
		lintSpans(t, root, "main.tf", source, map[string]string{"in choice must be string or number or null (got boolean)": "true"})
		writeFile(t, path, replaceOnce(t, source, "concat([true]", `concat(["valid"]`))
		lint(t, root)
	})
	t.Run("an optional first occurrence can reorder distinct values", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const expr = "distinct(concat(var.pick ? [local.same] : [], [local.good, local.bad]))"
		base := readFile(t, path) + defs + "\nlocals { same = jsonencode({ size = { min=8, max=2 } }) }\n"
		source := replaceOnce(t, base, rules, expr)
		writeFile(t, path, source)
		finding := lint(t, root, `value path "/size/max"`)[0]
		checkSpan(t, finding.Range, "main.tf", source, expr)
		for _, index := range []string{"0", "-1"} {
			writeFile(t, path, replaceOnce(t, base, rules, "[element("+expr+","+index+")]"))
			lint(t, root)
		}
		writeFile(t, path, replaceOnce(t, source, "max = 2", "max = 8"))
		lint(t, root)
	})
	t.Run("distinct retains separately correctable choices", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const expr = "distinct(concat(var.pick ? [local.bad] : [], [local.good, local.bad]))"
		const wrong = "in choice must be string or number or null (got boolean)"
		source := replaceOnce(t, readFile(t, path), rules, expr) +
			replaceOnce(t, defs, "size = {min = 8, max = 2}", "in = [true, false]")
		writeFile(t, path, source)

		sarifIdentities(t, root, 2)
		for i, finding := range lint(t, root, wrong, wrong) {
			checkSpan(t, finding.Range, "main.tf", source, []string{"true", "false"}[i])
		}
		for _, tc := range []struct{ pick, index string }{{"true", "0"}, {"false", "1"}} {
			t.Run(tc.pick, func(t *testing.T) {
				t.Setenv("TF_VAR_pick", tc.pick)
				lintSpans(t, root, "main.tf", source, map[string]string{
					wrong + ` (at "/` + tc.index + `/in/0")`: expr,
					wrong + ` (at "/` + tc.index + `/in/1")`: expr,
				})
			})
		}
		corrected := replaceOnce(t, source, "in = [true, false]", `in = ["a", false]`)
		writeFile(t, path, corrected)
		sarifIdentities(t, root, 1)
		writeFile(t, path, replaceOnce(t, corrected, `in = ["a", false]`, `in = ["a", "b"]`))
		sarifIdentities(t, root, 0)

		// Equal JSON can also come from two different local definitions.
		other := strings.Replace(source, "? [local.bad]", "? [local.other]", 1) +
			"\nlocals { other = jsonencode({in = [true,false]}) }\n"
		writeFile(t, path, other)
		sarifIdentities(t, root, 2)
		for i, finding := range lint(t, root, wrong, wrong) {
			if !strings.Contains(finding.Message, `value path "/in/`+strconv.Itoa(i)+`"`) {
				t.Fatalf("missing value-relative choice path in %q", finding.Message)
			}
			checkSpan(t, finding.Range, "main.tf", other, strings.Replace(expr, "? [local.bad]", "? [local.other]", 1))
		}
		other = replaceOnce(t, other, "in = [true, false]", `in = ["a", false]`)
		writeFile(t, path, other)
		sarifIdentities(t, root, 1)
		writeFile(t, path, replaceOnce(t, other, `in = ["a", false]`, `in = ["a", "b"]`))
		sarifIdentities(t, root, 0)
	})
	t.Run("distinct preserves two shared local definitions", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		const expr = "distinct(concat(var.pick ? [local.a,local.b] : [], [local.a,local.b]))"
		source := replaceOnce(t, readFile(t, path), rules, expr) + defs + `
locals {
  a = jsonencode({size={min=8,max=2}})
  b = jsonencode({size={min=9,max=3}})
}
`
		writeFile(t, path, source)
		const issue = "size.max must be at least min"
		issues := lint(t, root, issue, issue)
		for i, span := range []string{"2", "3"} {
			checkSpan(t, issues[i].Range, "main.tf", source, span)
		}
		source = replaceOnce(t, source, "min=8,max=2", "min=1,max=2")
		writeFile(t, path, source)
		lintSpans(t, root, "main.tf", source, map[string]string{issue: "3"})
		writeFile(t, path, replaceOnce(t, source, "min=9,max=3", "min=1,max=3"))
		lint(t, root)
	})
	t.Run("many public optional segments", func(t *testing.T) {
		for _, op := range []string{"compact", "distinct"} {
			t.Run(op, func(t *testing.T) {
				root := fixture(t)
				path := filepath.Join(root, "main.tf")
				expr := op + "(concat(" + strings.Repeat("local.optional, ", 64) + "[local.bad]))"
				source := replaceOnce(t, readFile(t, path), rules, expr) + defs
				writeFile(t, path, source)
				lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
				writeFile(t, path, replaceOnce(t, source, "max = 2", "max = 8"))
				lint(t, root)
			})
		}
	})
	t.Run("ambiguous membership or protected output", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		control := readFile(t, path) + defs
		for _, expr := range []string{
			"reverse(var.pick ? [local.bad] : [])",
			"[reverse(concat([local.bad], local.optional))[0]]",
			"[element(reverse(concat(local.optional, [local.bad], local.optional, [local.good])), 1)]",
			"[element(reverse(concat([local.good], local.optional, [local.bad], local.optional)), -2)]",
			"reverse(concat(sensitive(local.optional), [local.bad]))",
			"flatten([var.pick ? [local.bad] : []])",
			"flatten([[local.bad], var.pick ? [sensitive([local.good])] : []])",
			"[flatten([local.optional, [local.bad]])[0]]",
			"compact(var.pick ? [local.bad] : [])",
			"distinct(var.pick ? [] : [local.bad])",
			"compact(var.pick ? [local.bad, local.good] : [local.good])",
			"distinct(var.pick ? [local.good] : [local.bad, local.good])",
		} {
			writeFile(t, path, replaceOnce(t, control, rules, expr))
			lint(t, root)
		}
	})
	t.Run("empty slice of a sensitive list", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		source := replaceOnce(t, readFile(t, path), rules, "concat(slice(sensitive(local.optional), 0, 0), [local.bad])") + defs
		writeFile(t, path, source)
		t.Run("unbound", func(t *testing.T) { lint(t, root) })
		for _, pick := range []string{"true", "false"} {
			t.Run(pick, func(t *testing.T) {
				t.Setenv("TF_VAR_pick", pick)
				lint(t, root)
			})
		}
		source = replaceOnce(t, source, "sensitive(local.optional)", "local.optional")
		writeFile(t, path, source)
		lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, path, replaceOnce(t, source, "max = 2", "max = 8"))
		lint(t, root)
	})
	t.Run("optional sensitive element protects the operation result", func(t *testing.T) {
		const compact = "compact(concat([local.good], local.possible))"
		const distinct = "distinct(concat([local.good], local.possible))"
		for _, tc := range []struct{ name, filtered, sequence string }{
			{"compact", compact, "local.alias"},
			{"distinct", distinct, "local.alias"},
			{"reverse", compact, "reverse(local.alias)"},
			{"flatten", compact, "flatten([local.alias])"},
			{"nested collection in flatten", "flatten([[local.good], var.pick ? [sensitive([local.good])] : []])", "local.alias"},
			{"slice", distinct, "slice(local.alias, 0, 1)"},
			{"collection conversions", distinct, "tolist(toset(local.alias))"},
			{"selected collection", compact, "element(concat([local.alias], []), 0)"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				root := fixture(t)
				path := filepath.Join(root, "main.tf")
				source := replaceOnce(t, readFile(t, path), rules, "concat("+tc.sequence+", [local.bad])") + defs + `
locals {
  possible = var.pick ? [sensitive(local.good)] : []
  filtered = ` + tc.filtered + `
  alias = local.filtered
}
`
				writeFile(t, path, source)
				command(t, root, 0, "terraform", "validate")
				t.Run("unbound", func(t *testing.T) { lint(t, root) })
				t.Run("protected", func(t *testing.T) {
					t.Setenv("TF_VAR_pick", "true")
					lint(t, root)
				})
				t.Run("public", func(t *testing.T) {
					t.Setenv("TF_VAR_pick", "false")
					lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
					writeFile(t, path, replaceOnce(t, source, "max = 2", "max = 8"))
					lint(t, root)
				})
			})
		}
	})
}

func testSortedMarks(t *testing.T) {
	const pick = "\nvariable \"pick\" { type = bool }\nvariable \"unspecified\" {}\n"
	const typo = `"itlaic"`
	const issue = `unknown enabledMarks value "itlaic"; did you mean "italic"?`
	const original = "validations = local.rules"
	const sorted = `sort(concat(var.pick ? ["bold"] : [], ["itlaic"]))`
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	base := readFile(t, path) + pick
	withMarks := func(expression string) string {
		t.Helper()
		src := replaceOnce(t, base, original, "validations = [jsonencode({enabledMarks="+expression+"})]")
		writeFile(t, path, src)
		return src
	}

	t.Run("required member", func(t *testing.T) {
		src := withMarks(sorted)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "main.tf", src, map[string]string{issue: typo})
		for _, pick := range []string{"false", "true"} {
			t.Run(pick, func(t *testing.T) {
				t.Setenv("TF_VAR_pick", pick)
				lint(t, root, issue)
			})
		}
		withMarks(replaceOnce(t, sorted, typo, `"italic"`))
		lint(t, root)
	})
	t.Run("positions", func(t *testing.T) {
		// The optional "bold" moves from the end to the start when present.
		const reordered = `sort(concat(["itlaic"], var.pick ? ["bold"] : []))`
		withMarks("[" + reordered + "[0]]")
		lint(t, root)
		src := withMarks("[element(" + reordered + ", -1)]")
		lintSpans(t, root, "main.tf", src, map[string]string{issue: typo})
		withMarks("[element(" + replaceOnce(t, reordered, typo, `"italic"`) + ", -1)]")
		lint(t, root)
		withMarks(`[sort([var.pick ? "bold" : "strikethrough", "itlaic"])[0]]`)
		lint(t, root)
	})
	t.Run("unknown public list preserves a separate mark", func(t *testing.T) {
		src := withMarks(`concat(sort(var.unknown_marks), ["itlaic"])`) + "\nvariable \"unknown_marks\" {\n  type = list(string)\n}\n"
		writeFile(t, path, src)
		lintSpans(t, root, "main.tf", src, map[string]string{issue: typo})
		writeFile(t, path, replaceOnce(t, src, typo, `"italic"`))
		lint(t, root)
		writeFile(t, path, replaceOnce(t, src, "type = list(string)", "type = list(string)\n  sensitive = true"))
		lint(t, root)
	})
	t.Run("file operand preserves a sorted literal", func(t *testing.T) {
		writeFile(t, filepath.Join(root, "mark.txt"), "bold")
		const expression = `sort(concat(["itlaic",file("mark.txt")],var.pick ? ["underline"] : []))`
		src := withMarks(expression)
		lintSpans(t, root, "main.tf", src, map[string]string{issue: typo})
		withMarks(replaceOnce(t, expression, typo, `"italic"`))
		lint(t, root)
	})
	t.Run("optional host function preserves a separate mark", func(t *testing.T) {
		writeFile(t, filepath.Join(root, "mark.txt"), "bold")
		const expr = `concat(sort(var.pick ? [file("mark.txt")] : []), ["itlaic"])`
		src := withMarks(expr)
		lintSpans(t, root, "main.tf", src, map[string]string{issue: typo})
		withMarks(replaceOnce(t, expr, typo, `"italic"`))
		lint(t, root)
		// The same real file has a protected path in this control.
		withMarks(replaceOnce(t, expr, `"mark.txt"`, `sensitive("mark.txt")`))
		lint(t, root)
		// Public arguments alone cannot establish that the result is public.
		writeFile(t, filepath.Join(root, "mark.tftpl"), `${sensitive("bold")}`)
		withMarks(replaceOnce(t, expr, `file("mark.txt")`, `templatefile("mark.tftpl", {})`))
		lint(t, root)
	})
	t.Run("template can choose whether its result is protected", func(t *testing.T) {
		writeFile(t, filepath.Join(root, "mark.tftpl"), `${[sensitive("bold"), "italic"][can(tobool(sensitive(file("probe.txt")))) ? 1 : 0]}`)
		withMarks(`concat(sort(var.pick ? [templatefile("mark.tftpl", {})] : []), ["itlaic"])`)
		for _, input := range []string{"true", "invalid"} {
			t.Run(input, func(t *testing.T) {
				writeFile(t, filepath.Join(root, "probe.txt"), input)
				lint(t, root)
			})
		}
	})
	for _, tc := range []struct{ name, expression string }{
		{"fixed length concat", `sort(concat(var.pick ? ["bold"] : ["italic"], ["itlaic"]))`},
		{"fixed length tuple", `sort([var.pick ? "bold" : "italic", "itlaic"])`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := withMarks(tc.expression)
			lintSpans(t, root, "main.tf", src, map[string]string{issue: typo})
			withMarks(replaceOnce(t, tc.expression, typo, `"italic"`))
			lint(t, root)
		})
	}
	t.Run("fixed length conditional can protect a separate mark", func(t *testing.T) {
		const expression = `concat(sort(var.pick ? [sensitive("bold")] : ["italic"]), ["itlaic"])`
		src := withMarks(expression)
		lint(t, root)
		t.Run("true", func(t *testing.T) {
			t.Setenv("TF_VAR_pick", "true")
			lint(t, root)
		})
		t.Run("false", func(t *testing.T) {
			t.Setenv("TF_VAR_pick", "false")
			lintSpans(t, root, "main.tf", src, map[string]string{issue: typo})
		})
	})
	t.Run("mark-losing computation in an optional input", func(t *testing.T) {
		const expression = `concat(sort(var.pick ? [can(tobool(var.secret)) ? "bold" : "italic"] : []), ["itlaic"])`
		src := withMarks(expression)
		for _, secret := range []string{"true", "invalid"} {
			t.Setenv("TF_VAR_secret", secret)
			writeFile(t, path, src)
			lint(t, root)
			public := replaceOnce(t, src, "sensitive = true", "sensitive = false")
			writeFile(t, path, public)
			lintSpans(t, root, "main.tf", public, map[string]string{issue: typo})
		}
	})
	t.Run("retains empty string", func(t *testing.T) {
		src := withMarks(replaceOnce(t, sorted, typo, `""`))
		lintSpans(t, root, "main.tf", src, map[string]string{`unknown enabledMarks value ""`: `""`})
		withMarks(replaceOnce(t, sorted, typo, `"italic"`))
		lint(t, root)
	})
	t.Run("converted and repeated", func(t *testing.T) {
		const sequence = `sort(concat(var.pick ? ["bold"] : [], [true,"true"]))`
		src := withMarks(sequence)
		issues := lint(t, root, `unknown enabledMarks value "true"`, `unknown enabledMarks value "true"`)
		checkSpan(t, issues[0].Range, "main.tf", src, "true")
		checkSpan(t, issues[1].Range, "main.tf", src, `"true"`)
		withMarks(replaceOnce(t, sequence, `[true,"true"]`, `["bold","true"]`))
		lint(t, root, `unknown enabledMarks value "true"`)
		withMarks(replaceOnce(t, sequence, `[true,"true"]`, `["bold","bold"]`))
		lint(t, root)
	})
	for _, tc := range []struct{ name, input string }{
		{"optional typo", `var.pick ? ["itlaic"] : []`},
		{"possible null", `concat(var.pick ? [null] : [], ["itlaic"])`},
		{"possibly null fixed member", `[var.pick ? null : "bold", "itlaic"]`},
		{"possibly non-string fixed member", `[var.unspecified, "itlaic"]`},
		{"possible non-string conversion error", `concat(var.pick ? [{k="v"}] : [], ["itlaic"])`},
		{"protected guard", `concat(sensitive(var.pick) ? ["bold"] : [], ["itlaic"])`},
		{"possible protected member", `concat(var.pick ? [sensitive("bold")] : [], ["itlaic"])`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withMarks("sort(" + tc.input + ")")
			lint(t, root)
		})
	}
}
