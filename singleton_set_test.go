//go:build integration

package main

import (
	"path/filepath"
	"testing"
)

func testSingletonSet(t *testing.T) {
	const original = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const definitions = `
variable "note" {
  type = string
  nullable = false
}
variable "pick" { type = bool }
locals {
  rule = jsonencode({size={min=9,max=2},message=var.note})
  single = toset([local.rule])
  good = jsonencode({size={min=1,max=10}})
  held = sensitive(["unused"])
  released_words = nonsensitive(local.held)
  released = nonsensitive(var.secret)
}
`
	root := fixture(t)
	file := filepath.Join(root, "main.tf")
	base := readFile(t, file) + definitions
	for _, tc := range []struct {
		name, rules string
		invalid     bool
	}{
		{"singleton", "tolist(local.single)", true},
		{"sole position", "[tolist(local.single)[0]]", true},
		{"protected member", "tolist(toset([sensitive(local.rule)]))", false},
		{"protected set", "tolist(sensitive(local.single))", false},
		{"ambiguous first position", "[tolist(toset([local.rule, local.good]))[0]]", false},
		{"coerced member", `[jsonencode({in=tolist(toset([var.pick ? 2 : "gold"]))})]`, false},
		{"optional only member", "tolist(toset(var.pick ? [local.rule] : []))", false},
		{"released local in member", "concat(tolist(toset([jsonencode({size={min=1,max=2},message=join(\"\",[var.note,local.released])})])),[local.rule])", true},
		{"released container in member", "concat(tolist(toset([jsonencode({size={min=1,max=2},message=join(\"\",concat([var.note],local.released_words))})])),[local.rule])", true},
		{"protected local in member", "concat(tolist(toset([jsonencode({size={min=1,max=2},message=join(\"\",[var.note,var.secret])})])),[local.rule])", false},
		{"declassified set", "concat(tolist(nonsensitive(toset(var.pick ? [sensitive(local.good)] : [local.good]))), [local.rule])", true},
		{"protected choice of mark", "concat(tolist(toset([var.pick ? sensitive(local.good) : local.good])), [local.rule])", false},
		{"protected choice of list", "concat(tolist(toset(var.pick ? [sensitive(local.good)] : [local.good])), [local.rule])", false},
		{"protected choice of partial list", "concat(tolist(toset(var.pick ? [sensitive(local.rule)] : [local.rule])), [local.rule])", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := replaceOnce(t, base, original, tc.rules)
			writeFile(t, file, src)
			command(t, root, 0, "terraform", "validate")
			if tc.invalid {
				lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
				writeFile(t, file, replaceOnce(t, src, "min=9,max=2", "min=1,max=2"))
			}
			lint(t, root)
		})
	}
	t.Run("release preserves ephemerality", func(t *testing.T) {
		const rules = `concat(tolist(toset([jsonencode({size={min=1,max=2},message=join("",[var.note,nonsensitive(var.temporary)])})])),[local.rule])`
		source := replaceOnce(t, base, original, rules) + "\nvariable \"temporary\" {\n  type = string\n  ephemeral = true\n}\n"
		writeFile(t, file, source)
		t.Setenv("TF_VAR_temporary", "example")
		lint(t, root)
	})
	t.Run("host file path", func(t *testing.T) {
		writeFile(t, filepath.Join(root, "note.txt"), "ok")
		const rules = `concat(tolist(toset([jsonencode({size={min=1,max=2},message=join("",[var.note,file("note.txt")])})])), [local.rule])`
		src := replaceOnce(t, base, original, rules)
		writeFile(t, file, src)
		lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, file, replaceOnce(t, src, "min=9,max=2", "min=1,max=2"))
		lint(t, root)
		writeFile(t, file, replaceOnce(t, src, `file("note.txt")`, `file(sensitive("note.txt"))`))
		lint(t, root)
	})
	t.Run("selected public arm", func(t *testing.T) {
		const rules = "concat(tolist(toset(var.pick ? [sensitive(local.good)] : [local.good])), [local.rule])"
		src := replaceOnce(t, base, original, rules)
		writeFile(t, file, src)
		t.Setenv("TF_VAR_pick", "true")
		lint(t, root)
		t.Setenv("TF_VAR_pick", "false")
		lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, file, replaceOnce(t, src, "min=9,max=2", "min=1,max=2"))
		lint(t, root)
	})
}
