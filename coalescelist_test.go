//go:build integration

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func testCoalescelist(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	const original = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const issue = "size.max must be at least min"
	const defs = `
variable "pick" { type = bool }
variable "words" {
  type = list(string)
  sensitive = true
  default = ["unused"]
}
locals {
  good = jsonencode({size={min=2,max=9}})
  bad = jsonencode({size={min=11,max=3}})
  partial = jsonencode({size={min=11,max=3},message=var.key})
  optional = var.pick ? [local.good] : []
  mixed = { hidden = var.secret, fallback = endswith(var.key,"x") ? [local.good] : [] }
  terms = concat(local.optional,[local.bad])
  protected_list = sensitive(["unused"])
  public_list = nonsensitive(local.protected_list)
  private_child = sensitive([sensitive("unused")])
  released = nonsensitive(var.secret)
}
`
	writeFile(t, filepath.Join(root, "note.txt"), "unused")
	base := readFile(t, path)
	for _, tc := range []struct {
		name, rules string
		want        bool
	}{
		{"nonempty first argument", "coalescelist(local.terms,[local.good])", true},
		{"singleton after empty argument", "coalescelist([], [local.partial], [])", true},
		{"ambiguous first index", "[coalescelist(local.terms,[local.good])[0]]", false},
		{"fixed last member", "[element(coalescelist(local.terms,[local.good]),-1)]", true},
		{"earlier argument may win", "coalescelist(local.optional,[local.bad])", false},
		{"optional bad member", "coalescelist(var.pick ? [local.bad] : [],[local.good])", false},
		{"unselected bad member", "coalescelist([local.good],[local.partial])", false},
		{"protected later argument", "coalescelist([local.partial],sensitive([]))", false},
		{"possibly protected later argument", "coalescelist([local.bad],var.pick ? sensitive([local.good]) : [])", false},
		{"possibly protected nested argument", "coalescelist([local.partial],var.pick ? [sensitive(local.good)] : [])", false},
		{"possibly protected sibling of result", "concat(coalescelist([local.good],var.pick ? [sensitive(local.good)] : []),[local.bad])", false},
		{"declassified unused fallback", "concat(coalescelist([jsonencode({size={min=1,max=2},message=var.key})],[nonsensitive(sensitive(\"unused\"))]),[local.bad])", true},
		{"marked unused fallback", "concat(coalescelist([jsonencode({size={min=1,max=2},message=var.key})],[sensitive(\"unused\")]),[local.bad])", false},
		{"released local fallback", "concat(coalescelist([jsonencode({size={min=1,max=2},message=var.key})],[local.released]),[local.bad])", true},
		{"released container alias", "concat(coalescelist([jsonencode({size={min=1,max=2},message=var.key})],local.public_list),[local.bad])", true},
		{"nested mark through container alias", "concat(coalescelist([local.partial],nonsensitive(local.private_child)),[local.bad])", false},
		{"released typed container", "coalescelist([local.partial],nonsensitive(var.words))", true},
		{"released public partial container", "coalescelist([local.partial],nonsensitive([local.partial]))", true},
		{"public host guard in selected member", `coalescelist([local.partial], local.mixed.fallback)`, true},
		{"sensitive host guard", `coalescelist([local.partial], endswith(var.secret,"x") ? [local.good] : [])`, false},
		{"known host result", "coalescelist([local.partial],[filebase64(\"note.txt\")])", true},
		{"protected host path", "coalescelist([local.partial],[filebase64(sensitive(\"note.txt\"))])", false},
		{"unreleased local input", "concat(coalescelist([jsonencode({size={min=1,max=2},message=var.key})],[var.secret]),[local.bad])", false},
		{"release preserves nested marks", "concat(coalescelist([local.partial],nonsensitive(sensitive([sensitive(\"unused\")]))),[local.bad])", false},
		{"invalid later argument", "try(coalescelist([local.partial], 1), [local.good])", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := replaceOnce(t, base, original, tc.rules) + defs
			writeFile(t, path, source)
			command(t, root, 0, "terraform", "validate")
			if !tc.want {
				lint(t, root)
				return
			}
			lintSpans(t, root, "main.tf", source, map[string]string{issue: "3"})
			writeFile(t, path, strings.ReplaceAll(source, "min=11,max=3", "min=1,max=3"))
			lint(t, root)
		})
	}
	t.Run("release preserves ephemerality", func(t *testing.T) {
		const expression = "concat(coalescelist([local.partial],[nonsensitive(var.temporary)]),[local.bad])"
		source := replaceOnce(t, base, original, expression) + defs + "\nvariable \"temporary\" {\n  type = string\n  ephemeral = true\n}\n"
		writeFile(t, path, source)
		t.Setenv("TF_VAR_temporary", "example")
		lint(t, root)
	})
}
