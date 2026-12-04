//go:build integration

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func testFallback(t *testing.T) {
	const original = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	base := readFile(t, path) + `
variable "pick" {
  type = bool
  nullable = false
}
locals {
  bad = jsonencode({size={min=8,max=2}})
  good = jsonencode({size={min=1,max=2}})
  optional = var.pick ? [local.bad] : []
  aliased = local.optional
  private_optional = sensitive(var.pick) ? [local.bad] : []
  partial = jsonencode({size={min=7,max=3},message=tostring(var.pick)})
}
`
	with := func(expr string) string {
		src := replaceOnce(t, base, original, expr)
		writeFile(t, path, src)
		return src
	}
	const key = `var.pick ? "a" : "absent"`
	for _, tc := range []struct{ name, bad, good string }{
		{"try", `[try({a=local.bad}[` + key + `],local.bad)]`, `[try({a=local.bad}[` + key + `],local.good)]`},
		{"lookup", `[lookup({a=local.bad},` + key + `,local.bad)]`, `[lookup({a=local.bad},` + key + `,local.good)]`},
		{"aliased coalescelist", `coalescelist(local.aliased,[local.bad])`, `coalescelist(local.aliased,[local.good])`},
		{"coalescelist", `coalescelist(var.pick ? [local.bad] : [], [local.bad])`, `coalescelist(var.pick ? [local.bad] : [], [local.good])`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := with(tc.bad)
			command(t, root, 0, "terraform", "validate")
			lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
			lint(t, root)
			with(tc.good)
			lint(t, root)
			t.Setenv("TF_VAR_pick", "false")
			lint(t, root)
			t.Setenv("TF_VAR_pick", "true")
			lint(t, root, "size.max must be at least min")
		})
	}
	for _, tc := range []struct{ name, expr string }{
		{"protected lookup key", `[lookup({a=local.bad}, sensitive(` + key + `), local.bad)]`},
		{"protected success", `[try({a=sensitive(local.bad)}[` + key + `], local.bad)]`},
		{"protected aliased choice", `coalescelist(local.private_optional,[local.bad])`},
		{"protected fallback", `coalescelist(var.pick ? [local.bad] : [], [sensitive(local.bad)])`},
		{"one independent unknown", `[lookup({a=local.partial},` + key + `,local.bad)]`},
		{"invalid fallback conversion", `[try(lookup(tomap({a=local.bad}),` + key + `,[]),local.good)]`},
		{"failed selection", `[try({a=local.bad}[null],local.good)]`},
		{"coerced map default", `[jsonencode({in=[lookup(tomap({a="7"}),` + key + `,7)]})]`},
		{"different branch element types", `[jsonencode({in=coalescelist(var.pick ? ["7"] : [], [7])})]`},
		{"later operand fails on both routes", `try(coalescelist(var.pick ? [local.bad] : [],[local.bad],{}),[local.good])`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			with(tc.expr)
			command(t, root, 0, "terraform", "validate")
			lint(t, root)
		})
	}

	t.Run("equal generated rules", func(t *testing.T) {
		const call = `lookup({a=local.generated[0]},var.pick ? "a" : "absent",local.generated[1])`
		const defs = `
locals {
  generated = [for cap in [
    2, # first
    2, # last
  ] : jsonencode({size={min=7,max=cap}})]
}
`
		original := with("["+call+"]") + defs
		for _, tc := range []struct {
			name        string
			first, last bool
		}{
			{"both bad", true, true},
			{"first repaired", false, true},
			{"last repaired", true, false},
			{"both repaired", false, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := original
				if !tc.first {
					src = replaceOnce(t, src, "2, # first", "8, # first")
				}
				if !tc.last {
					src = replaceOnce(t, src, "2, # last", "8, # last")
				}
				writeFile(t, path, src)
				if tc.first && tc.last {
					lintSpans(t, root, "main.tf", src, map[string]string{
						`size.max must be at least min (at "/size/max")`: call,
					})
				} else {
					lint(t, root)
				}
				for _, pick := range []string{"false", "true"} {
					t.Setenv("TF_VAR_pick", pick)
					if pick == "true" && tc.first || pick == "false" && tc.last {
						lint(t, root, "size.max must be at least min")
					} else {
						lint(t, root)
					}
				}
			})
		}
	})

	t.Run("distinct repair sites", func(t *testing.T) {
		const same = `jsonencode({in=[true,false]})`
		src := with(`[lookup({a=` + same + `},` + key + `,` + same + `)]`)
		findings := lint(t, root, "/in/0", "/in/1")
		if findings[0].Range != findings[1].Range {
			t.Fatalf("expected both intrinsic paths at the supplying call: %+v", findings)
		}
		original := sarifIdentities(t, root, 2)
		for _, tc := range []struct{ correction, remaining string }{
			{`in=["ok",false]`, "/in/1"}, {`in=[true,"yes"]`, "/in/0"},
		} {
			writeFile(t, path, strings.ReplaceAll(src, "in=[true,false]", tc.correction))
			lint(t, root, tc.remaining)
			for id := range sarifIdentities(t, root, 1) {
				if !original[id] {
					t.Fatalf("repair changed the remaining SARIF finding: %s", id)
				}
			}
		}
		writeFile(t, path, strings.ReplaceAll(src, "in=[true,false]", `in=["ok","yes"]`))
		sarifIdentities(t, root, 0)
	})
	t.Run("one shared intrinsic error", func(t *testing.T) {
		src := with(`[lookup({a=local.bad},` + key + `,local.bad),try({a=local.bad}[` + key + `],local.bad)]`)
		lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
		lint(t, root)
	})

	t.Run("ephemeral choice", func(t *testing.T) {
		const defs = "\nvariable \"temporary\" {\n type=string\n ephemeral=true\n}\n"
		src := with(`[try({a=local.bad}[var.pick ? nonsensitive(var.temporary) : "missing"], local.bad)]`)
		writeFile(t, path, src+defs)
		t.Setenv("TF_VAR_temporary", "a")
		lint(t, root)
	})

	t.Run("unused failing fallback", func(t *testing.T) {
		src := with(`concat([try({a=local.good}[var.pick ? "a" : "a"],tonumber("invalid"))],[local.bad])`)
		lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
		lint(t, root)
	})
}
