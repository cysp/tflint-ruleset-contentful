//go:build integration

package main

import (
	"path/filepath"
	"testing"
)

func testIntermediateGroup(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	const original = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const defs = `
variable "pick" { type = bool }
locals {
  good = jsonencode({size={min=1,max=8},message=var.mark})
  bad = jsonencode({size={min=8,max=2},message=var.mark})
  rows = [{rule=local.good, force=false, word="visible"}, {rule=local.bad, force=true, word="other"}, {rule=local.good, force=false, word="hidden"}]
  grouped = {for r in local.rows : "s" => r.rule... if r.force ? true : strcontains(r.word,var.pick ? "vis":"hid")}
}
`
	const issue = "size.max must be at least min"
	base := readFile(t, path) + defs
	for _, expr := range []string{"local.grouped.s", "flatten(values(local.grouped))"} {
		t.Run(expr, func(t *testing.T) {
			source := replaceOnce(t, base, original, expr)
			writeFile(t, path, source)
			command(t, root, 0, "terraform", "validate")
			lintSpans(t, root, "main.tf", source, map[string]string{issue: "2"})
			for _, pick := range []string{"false", "true"} {
				t.Setenv("TF_VAR_pick", pick)
				writeFile(t, path, source)
				lintSpans(t, root, "main.tf", source, map[string]string{issue: "2"})
				writeFile(t, path, replaceOnce(t, source, "min=8,max=2", "min=1,max=2"))
				lint(t, root)
				writeFile(t, path, replaceOnce(t, source, "rule=local.bad", "rule=sensitive(local.bad)"))
				lint(t, root)
				writeFile(t, path, replaceOnce(t, source, "force=true", "force=false"))
				lint(t, root)
			}
		})
	}

	t.Run("host and authored diagnostics", func(t *testing.T) {
		// The host knows the optional rule that was included. Its endpoints
		// also rule out its slot for the required, partly known rule.
		source := replaceOnce(t, base, original, "local.grouped.s")
		source = replaceOnce(t, source, "min=1,max=8},message=var.mark", "min=11,max=3}")
		for _, pick := range []string{"false", "true"} {
			t.Setenv("TF_VAR_pick", pick)
			writeFile(t, path, source)
			lint(t, root, issue, issue)
			writeFile(t, path, replaceOnce(t, source, "min=11,max=3", "min=1,max=3"))
			lintSpans(t, root, "main.tf", readFile(t, path), map[string]string{issue: "2"})
			writeFile(t, path, replaceOnce(t, source, "min=8,max=2", "min=1,max=2"))
			lint(t, root, issue)
			writeFile(t, path, replaceOnce(t, replaceOnce(t, source, "min=11,max=3", "min=1,max=3"), "min=8,max=2", "min=1,max=2"))
			lint(t, root)
		}
	})
	t.Run("unplaced member is not a fixed index", func(t *testing.T) {
		source := replaceOnce(t, base, original, "[local.grouped.s[0]]")
		writeFile(t, path, source)
		lint(t, root)
		t.Setenv("TF_VAR_mark", "bold")
		t.Setenv("TF_VAR_pick", "true")
		lint(t, root)
		t.Setenv("TF_VAR_pick", "false")
		lint(t, root, issue)
	})
	for _, expr := range []string{"local.grouped.s", "flatten(values(local.grouped))"} {
		t.Run("intrinsic and contextual identity "+expr, func(t *testing.T) {
			source := replaceOnce(t, base, original, expr)
			// Both field types used below accept this independent control rule.
			source = replaceOnce(t, source, "size={min=1,max=8}", "unique=true")
			field := `{id="other",name="Other",type="Symbol",required=true,localized=false,validations=` + expr + `}`
			source = replaceOnce(t, source, "    local.rich_field,", "    "+field+",\n    local.rich_field,")
			writeFile(t, path, source)
			t.Setenv("TF_VAR_pick", "true")
			lintSpans(t, root, "main.tf", source, map[string]string{issue: "2"})
			source = replaceOnce(t, source, "size={min=8,max=2}", "range={min=8}")
			writeFile(t, path, source)
			const context = "range does not apply to Symbol"
			findings := lint(t, root, context, context)
			for _, finding := range findings {
				checkSpan(t, finding.Range, "main.tf", source, expr)
			}
			if findings[0].Range == findings[1].Range {
				t.Fatal("expected distinct placements for the shared rule")
			}
			source = replaceOnce(t, source, `name="Other",type="Symbol"`, `name="Other",type="Number"`)
			writeFile(t, path, source)
			remaining := lint(t, root, context)
			if remaining[0].Range != findings[0].Range && remaining[0].Range != findings[1].Range {
				t.Fatal("remaining placement changed")
			}
			writeFile(t, path, replaceOnce(t, source, "range={min=8}", "unique=true"))
			lint(t, root)
		})
	}
	t.Run("known suffix in a slice", func(t *testing.T) {
		source := replaceOnce(t, base, original, "slice(local.grouped.s,2,3)")
		source = replaceOnce(t, source, `word="hidden"}]`, `word="hidden"},{rule=jsonencode({range={min=1}}),force=true,word=""},{rule=local.good,force=true,word=""}]`)
		writeFile(t, path, source)
		for _, pick := range []string{"true", "false"} {
			t.Setenv("TF_VAR_pick", pick)
			lint(t, root, "range does not apply to Symbol")
		}
		writeFile(t, path, replaceOnce(t, source, "range={min=1}", "unique=true"))
		lint(t, root)
	})

	t.Run("protected mandatory slot and independently known host error", func(t *testing.T) {
		source := replaceOnce(t, base, original, "local.grouped.s")
		source = replaceOnce(t, source, "min=8,max=2},message=var.mark", "min=8,max=2},message=var.secret")
		source = replaceOnce(t, source, "min=1,max=8},message=var.mark", "min=11,max=3}")
		for _, pick := range []string{"true", "false"} {
			t.Setenv("TF_VAR_pick", pick)
			writeFile(t, path, source)
			lint(t, root, issue)
			writeFile(t, path, replaceOnce(t, source, "min=11,max=3", "min=1,max=3"))
			lint(t, root)
		}
	})
}
