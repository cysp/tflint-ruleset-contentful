//go:build integration

package main

import (
	"path/filepath"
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
	const issue = "size.max must be at least min"
	t.Run("surviving members", func(t *testing.T) {
		src := replaceOnce(t, base, title, `compact([var.pick ? local.good : null, local.bad, local.other, local.bad])`)
		writeFile(t, path, src)
		command(t, root, 0, "terraform", "validate")
		first, second := useSiteFinding{issue, "3"}, useSiteFinding{issue, "2"}
		checkUseSiteFindings(t, root, "main.tf", src, map[string]useSiteFinding{"first": first, "second": second})
		src = replaceOnce(t, src, "min=12,max=3", "min=1,max=3")
		writeFile(t, path, src)
		checkUseSiteFindings(t, root, "main.tf", src, map[string]useSiteFinding{"second": second})
		writeFile(t, path, replaceOnce(t, src, "min=9,max=2", "min=1,max=2"))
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
				lintSpans(t, root, "main.tf", src, map[string]string{issue: "3"})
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
		lint(t, root, issue)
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
