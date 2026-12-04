//go:build integration

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func testPartialSequencePlacements(t *testing.T) {
	root := fixture(t)
	main := filepath.Join(root, "main.tf")
	const use = "local.partial_probe"
	consumer := replaceOnce(t, readFile(t, main), `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`, use)
	writeFile(t, main, consumer)
	const rules = `variable "pick" { type = bool }
locals {
  partial_probe = concat(
    var.pick ? [jsonencode({size={min=1}})] : [],
    [
      jsonencode({range={min=1}}),
      jsonencode({range={min=2}}),
    ],
  )
  shared = jsonencode({range={min=3}})
}
`
	path := filepath.Join(root, "rules.tf")
	writeFile(t, path, rules)
	command(t, root, 0, "terraform", "validate")

	const diagnostic = "range does not apply to Symbol"
	const first = diagnostic + " (source rules.tf:6:19)"
	const second = diagnostic + " (source rules.tf:7:19)"
	lintSpans(t, root, "main.tf", consumer, map[string]string{first: use, second: use})
	for _, tc := range []struct{ pick, first, second string }{
		{"false", "/0", "/1"}, {"true", "/1", "/2"},
	} {
		t.Run(tc.pick, func(t *testing.T) {
			t.Setenv("TF_VAR_pick", tc.pick)
			lintSpans(t, root, "main.tf", consumer, map[string]string{
				diagnostic + ` (at "` + tc.first + `")`:  use,
				diagnostic + ` (at "` + tc.second + `")`: use,
			})
		})
	}
	fixed := replaceOnce(t, rules, "range={min=1}", "size={min=1}")
	writeFile(t, path, fixed)
	lintSpans(t, root, "main.tf", consumer, map[string]string{second: use})
	writeFile(t, path, replaceOnce(t, fixed, "range={min=2}", "size={min=2}"))
	lint(t, root)

	shared := replaceOnce(t, rules, "jsonencode({range={min=1}})", "local.shared")
	shared = replaceOnce(t, shared, "jsonencode({range={min=2}})", "local.shared")
	writeFile(t, path, shared)
	lintSpans(t, root, "main.tf", consumer, map[string]string{diagnostic + " (source rules.tf:10:24)": use})
	writeFile(t, path, replaceOnce(t, shared, "range={min=3}", "size={min=3}"))
	lint(t, root)
}

func testScopedValidationPlacements(t *testing.T) {
	const definitions = `locals {
  partial = jsonencode({range={min=8},message=var.mark})
  valid = jsonencode({unique=true})
  slots = [local.valid,local.partial]
  rules_by_key = {a=local.partial,b=local.valid}
}`
	const resource = `resource "contentful_content_type" "article" {
  for_each = {a="b",z="a"}
  fields = [
    {id="title",name="Title",type="Symbol",required=true,localized=false,validations=[RULE]},
    {id="subtitle",name="Subtitle",type="Symbol",required=true,localized=false,validations=[RULE]},
  ]
}`
	for _, tc := range []struct{ name, expr string }{
		{"zipmap", `zipmap(["a",each.value],local.slots).a`},
		{"index", `local.rules_by_key[each.value]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			path := filepath.Join(root, "override.tf")
			shared := filepath.Join(root, "shared.tf")
			writeFile(t, shared, definitions)
			original := strings.ReplaceAll(resource, "RULE", tc.expr)
			var before map[string]bool
			for _, repairs := range []string{"", "Title", "Subtitle", "Title Subtitle"} {
				src := original
				for field := range strings.FieldsSeq(repairs) {
					from := `name="` + field + `",type="Symbol"`
					src = replaceOnce(t, src, from, strings.Replace(from, "Symbol", "Number", 1))
				}
				writeFile(t, path, src)
				if before == nil {
					command(t, root, 0, "terraform", "validate")
				}
				n := 2 - len(strings.Fields(repairs))
				for _, issue := range domainIssues(t, root, n) {
					checkSpan(t, issue.Range, "override.tf", src, tc.expr)
					line := strings.Split(src, "\n")[issue.Range.Start.Line-1]
					if !strings.Contains(line, `type="Symbol"`) || !strings.HasPrefix(issue.Message, "range does not apply to Symbol") {
						t.Fatalf("unexpected contextual finding: %+v", issue)
					}
				}
				ids := sarifIdentities(t, root, n)
				if before == nil {
					before = ids
				}
				for id := range ids {
					if !before[id] {
						t.Fatalf("repair changed the remaining SARIF finding: %s", id)
					}
				}
			}
			writeFile(t, path, original)
			bad := replaceOnce(t, definitions, "range={min=8}", "size={min=8,max=2}")
			writeFile(t, shared, bad)
			lintSpans(t, root, "shared.tf", bad, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, shared, replaceOnce(t, bad, "min=8,max=2", "min=1,max=2"))
			lint(t, root)
		})
	}
}
