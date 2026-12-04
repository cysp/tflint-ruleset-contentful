//go:build integration

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func testFilteredInputProtection(t *testing.T) {
	const original = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const inputs = `
variable "pick" { type = bool }
variable "probe" {
  type = string
  sensitive = true
}
locals {
  cap = can(tobool(var.probe)) ? 2 : 10
  tested = jsonencode({size={min=9,max=local.cap}})
  good = jsonencode({size={min=1,max=2}})
  bad = jsonencode({unique=3})
}
`
	for _, op := range []string{"compact", "distinct"} {
		for _, tc := range []struct{ name, args, issue, span, repair, fixed string }{
			{"mandatory", "[local.tested],var.pick ? [local.good] : []", "size.max must be at least min", "local.cap", "min=9", "min=1"},
			{"optional", "[local.bad],var.pick ? [local.tested] : []", "unique must be boolean (got number)", "3", "unique=3", "unique=true"},
		} {
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				root := fixture(t)
				path := filepath.Join(root, "main.tf")
				source := replaceOnce(t, readFile(t, path), original, op+"(concat("+tc.args+"))")
				inputPath := filepath.Join(root, "inputs.tf")
				writeFile(t, path, source)
				for _, protected := range []bool{true, false} {
					declarations := inputs
					if !protected {
						declarations = strings.Replace(inputs, "sensitive = true", "sensitive = false", 1)
					}
					writeFile(t, inputPath, declarations)
					for _, probe := range []string{"invalid", "true"} {
						t.Setenv("TF_VAR_probe", probe)
						if !protected && (tc.name == "optional" || probe == "true") {
							lintSpans(t, root, "inputs.tf", declarations, map[string]string{tc.issue: tc.span})
						} else {
							lint(t, root)
						}
					}
				}
				current := readFile(t, inputPath)
				writeFile(t, inputPath, replaceOnce(t, current, tc.repair, tc.fixed))
				lint(t, root)
			})
		}
	}
}
