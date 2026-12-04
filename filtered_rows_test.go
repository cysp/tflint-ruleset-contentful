//go:build integration

package main

import (
	"path/filepath"
	"testing"
)

func testFilteredRowSelections(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	const title = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const defs = `
variable "pick" { type = bool }
locals {
  bad = jsonencode({size={min=8,max=2},message=var.mark})
  good = jsonencode({size={min=1,max=2}})
  rows = [{v=local.good, k="s", keep=var.pick},{v=local.bad, k="s", keep=true}]
  kept = [for r in local.rows : r if r.keep]
  grouped = {for r in local.rows : r.k => r.v... if r.keep}
}
`
	base := readFile(t, path) + defs
	for _, tc := range []struct{ name, expr string }{
		{"full splat", "local.kept[*].v"},
		{"selected group", "local.grouped[\"s\"]"},
		{"flattened groups", "flatten(values(local.grouped))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := replaceOnce(t, base, title, tc.expr)
			writeFile(t, path, source)
			command(t, root, 0, "terraform", "validate")
			lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, path, replaceOnce(t, source, "min=8,max=2", "min=1,max=2"))
			lint(t, root)
			onlyOptional := replaceOnce(t, source, "k=\"s\", keep=var.pick", "k=\"s\", keep=true")
			onlyOptional = replaceOnce(t, onlyOptional, "v=local.bad, k=\"s\", keep=true", "v=local.bad, k=\"s\", keep=var.pick")
			writeFile(t, path, onlyOptional)
			lint(t, root)
			t.Setenv("TF_VAR_pick", "false")
			lint(t, root)
			t.Setenv("TF_VAR_pick", "true")
			lint(t, root, "size.max must be at least min")
		})
	}

	t.Run("optional position", func(t *testing.T) {
		for _, expr := range []string{"(local.kept[*].v)[0]", "local.grouped.s[0]", "flatten(values(local.grouped))[0]"} {
			t.Run(expr, func(t *testing.T) {
				source := replaceOnce(t, base, title, "["+expr+"]")
				writeFile(t, path, source)
				lint(t, root)
				t.Setenv("TF_VAR_pick", "true")
				lint(t, root)
				t.Setenv("TF_VAR_pick", "false")
				lint(t, root, "size.max must be at least min")
			})
		}
	})
	t.Run("groups in lexical order", func(t *testing.T) {
		const expr = "[element(flatten(values(local.grouped)), -1)]"
		source := replaceOnce(t, base, title, expr)
		source = replaceOnce(t, source, `v=local.good, k="s"`, `v=local.good, k="a"`)
		writeFile(t, path, source)
		lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, path, replaceOnce(t, source, `v=local.good, k="a"`, `v=local.good, k="z"`))
		lint(t, root)
	})
	t.Run("protection", func(t *testing.T) {
		for _, expr := range []string{"local.kept[*].v", "local.grouped.s", "flatten(values(local.grouped))"} {
			source := replaceOnce(t, base, title, expr)
			writeFile(t, path, replaceOnce(t, source, "v=local.bad", "v=sensitive(local.bad)"))
			lint(t, root)
			writeFile(t, path, replaceOnce(t, source, "v=local.good", "v=sensitive(local.good)"))
			lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, path, replaceOnce(t, source, "keep=var.pick", "keep=sensitive(var.pick)"))
			lint(t, root)
		}
		for _, expr := range []string{"local.grouped.s", "flatten(values(local.grouped))"} {
			source := replaceOnce(t, base, title, expr)
			writeFile(t, path, replaceOnce(t, source, "r.k => r.v", "sensitive(r.k) => r.v"))
			lint(t, root)
		}
	})

	t.Run("optional row may fail its splat traversal", func(t *testing.T) {
		const expr = "try(local.kept[*].v, [local.good])"
		source := replaceOnce(t, base, title, expr)
		source = replaceOnce(t, source, "v=local.good", "other=local.good")
		writeFile(t, path, source)
		lint(t, root)
		t.Setenv("TF_VAR_mark", "bold")
		t.Setenv("TF_VAR_pick", "true")
		lint(t, root)
		t.Setenv("TF_VAR_pick", "false")
		lint(t, root, "size.max must be at least min")
	})
	t.Run("optional nested mark can protect flattened result", func(t *testing.T) {
		const expr = "flatten(values(local.grouped))"
		source := replaceOnce(t, base, title, expr)
		source = replaceOnce(t, source, "v=local.good", "v=sensitive([local.good])")
		writeFile(t, path, source)
		lint(t, root)
		t.Setenv("TF_VAR_pick", "true")
		lint(t, root)
		t.Setenv("TF_VAR_pick", "false")
		lint(t, root, "size.max must be at least min")
	})

	t.Run("independent sources and repeated local", func(t *testing.T) {
		for _, expr := range []string{"local.kept[*].v", "local.grouped.s", "flatten(values(local.grouped))"} {
			source := replaceOnce(t, base, title, expr)
			source = replaceOnce(t, source, "max=2},message=var.mark})", "max=2},message=var.mark}) # first")
			source = replaceOnce(t, source, `{v=local.bad, k="s", keep=true}]`, `{v=local.bad, k="s", keep=true},{v=local.second, k="s", keep=true},{v=local.bad, k="s", keep=true}]`)
			source += "\nlocals { second = jsonencode({size={min=9,max=3},message=var.mark}) } # second\n"
			writeFile(t, path, source)
			const msg = "size.max must be at least min"
			first, second := useSiteFinding{msg, "2"}, useSiteFinding{msg, "3"}
			checkUseSiteFindings(t, root, "main.tf", source, map[string]useSiteFinding{"first": first, "second": second})
			source = replaceOnce(t, source, "min=8,max=2", "min=1,max=2")
			writeFile(t, path, source)
			checkUseSiteFindings(t, root, "main.tf", source, map[string]useSiteFinding{"second": second})
			writeFile(t, path, replaceOnce(t, source, "min=9,max=3", "min=1,max=3"))
			lint(t, root)
		}
	})
}
