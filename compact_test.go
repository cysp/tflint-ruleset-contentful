//go:build integration

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func testCompactPartialStrings(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	const title = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	base := readFile(t, path) + `
variable "pick" { type = bool }
variable "untyped" { type = any }
locals {
  good = jsonencode({size={min=1,max=8}})
  bad = jsonencode({size={min=12,max=3},message=var.mark}) # first
  other = jsonencode({size={min=9,max=2},message=var.mark}) # second
}
`
	const boundsIssue = "size.max must be at least min"
	t.Run("surviving members", func(t *testing.T) {
		src := replaceOnce(t, base, title, `compact([var.pick ? local.good : null, local.bad, local.other, local.bad])`)
		writeFile(t, path, src)
		command(t, root, 0, "terraform", "validate")
		first, second := useSiteFinding{boundsIssue, "3"}, useSiteFinding{boundsIssue, "2"}
		checkUseSiteFindings(t, root, "main.tf", src, map[string]useSiteFinding{"first": first, "second": second})
		src = replaceOnce(t, src, "min=12,max=3", "min=1,max=3")
		writeFile(t, path, src)
		checkUseSiteFindings(t, root, "main.tf", src, map[string]useSiteFinding{"second": second})
		writeFile(t, path, replaceOnce(t, src, "min=9,max=2", "min=1,max=2"))
		lint(t, root)
	})
	t.Run("independent comprehension uses", func(t *testing.T) {
		const rules = "compact([for row in local.rows : row.v])"
		const fields = `resource "contentful_content_type" "article" {
  fields=[
    {id="one",name="One",type="Symbol",required=true,localized=false,validations=RULES},
    {id="two",name="Two",type="Symbol",required=true,localized=false,validations=RULES},
  ]
}`
		source := base + `
locals {
  first_range = jsonencode({range={min=4},message=var.mark})
  next_range = jsonencode({range={min=6},message=var.mark})
  rows = [{v=var.pick ? jsonencode({unique=true}) : null},{v=local.first_range},{v=local.next_range}]
}
`
		writeFile(t, path, source)
		override := filepath.Join(root, "override.tf")
		t.Cleanup(func() { writeFile(t, override, "") })
		body := strings.ReplaceAll(fields, "RULES", rules)
		writeFile(t, override, body)
		const msg = "range does not apply to Symbol"
		all := lint(t, root, msg, msg, msg, msg)
		ids := map[issue]bool{}
		for _, finding := range all {
			checkSpan(t, finding.Range, "override.tf", body, rules)
			ids[issue{finding.Message, finding.Range}] = true
		}
		if len(ids) != 4 {
			t.Fatal("expected four independent selector and field placements")
		}
		for _, selector := range []string{"range={min=4}", "range={min=6}"} {
			writeFile(t, path, replaceOnce(t, source, selector, "unique=true"))
			for _, finding := range lint(t, root, msg, msg) {
				key := issue{finding.Message, finding.Range}
				if !ids[key] {
					t.Fatalf("unexpected surviving placement: %+v", key)
				}
				delete(ids, key)
			}
		}
		writeFile(t, override, replaceOnce(t, body, `name="One",type="Symbol"`, `name="One",type="Number"`))
		remaining := lint(t, root, msg)
		if remaining[0].Range.Start.Line != 4 {
			t.Fatalf("expected the remaining Symbol field: %+v", remaining)
		}
		writeFile(t, override, strings.ReplaceAll(body, `type="Symbol"`, `type="Number"`))
		lint(t, root)
	})
	for _, tc := range []struct {
		name, expression string
		want             bool
	}{
		{"known prefix", `[compact([local.bad, var.pick ? "" : local.good])[0]]`, true},
		{"known suffix", `[element(compact([var.pick ? null : local.good, local.bad]),-1)]`, true},
		{"ambiguous index", `[compact([var.pick ? null : local.good, local.bad])[0]]`, false},
		{"optional bad only", `compact([var.pick ? local.bad : "",local.good])`, false},
		{"protected sibling", `compact([var.pick ? sensitive(local.good) : null,local.bad])`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := replaceOnce(t, base, title, tc.expression)
			writeFile(t, path, src)
			if tc.want {
				lintSpans(t, root, "main.tf", src, map[string]string{boundsIssue: "3"})
				writeFile(t, path, replaceOnce(t, src, "min=12,max=3", "min=1,max=3"))
			}
			lint(t, root)
		})
	}
	t.Run("fallible member conversion", func(t *testing.T) {
		src := replaceOnce(t, base, title, `try(compact([var.untyped,local.bad]),[local.good])`)
		writeFile(t, path, src)
		t.Setenv("TF_VAR_mark", "bold")
		lint(t, root)
		t.Setenv("TF_VAR_untyped", "[]")
		lint(t, root)
		t.Setenv("TF_VAR_untyped", "null")
		lint(t, root, boundsIssue)
		writeFile(t, path, replaceOnce(t, src, "min=12,max=3", "min=1,max=3"))
		lint(t, root)
	})
	t.Run("converted public mark", func(t *testing.T) {
		const expr = `[jsonencode({enabledMarks=compact([var.mark,false])})]`
		src := replaceOnce(t, base, "validations = local.rules", "validations = "+expr)
		writeFile(t, path, src)
		lintSpans(t, root, "main.tf", src, map[string]string{`unknown enabledMarks value "false"`: "false"})
		writeFile(t, path, replaceOnce(t, src, "var.mark,false", `var.mark,"bold"`))
		lint(t, root)
	})
}
