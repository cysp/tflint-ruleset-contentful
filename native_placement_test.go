//go:build integration

package main

import (
	"path/filepath"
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
