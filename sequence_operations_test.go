//go:build integration

package main

import (
	"path/filepath"
	"testing"
)

func testSequenceOperations(t *testing.T) {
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
