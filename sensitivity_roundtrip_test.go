//go:build integration

package main

import (
	"path/filepath"
	"testing"
)

func testSensitivityRoundTrip(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	const old = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const issue = "size.max must be at least min"
	base := readFile(t, path) + `
variable "note" { type = string }
variable "pick" { type = bool }
variable "temporary" {
  type = string
  ephemeral = true
}
locals {
  bad = jsonencode({size={min=11,max=7},message=var.note}) # first
  good = jsonencode({size={min=1,max=4}})
  held = sensitive(local.bad)
  released = nonsensitive(local.held)
  rows = [{rule=local.good,keep=var.pick}, {rule=local.released,keep=true}]
  grouped = {for r in local.rows : "section" => r.rule... if r.keep}
}
`
	for _, tc := range []struct {
		name, expression string
		report           bool
	}{
		{"public", "[local.bad]", true},
		{"round trip", "[nonsensitive(sensitive(local.bad))]", true},
		{"local aliases", "[local.released]", true},
		{"group", `local.grouped["section"]`, true},
		{"release iterator", "[for x in [local.held] : nonsensitive(x)]", true},
		{"release object iterator", `[for key,x in {r=local.held} : nonsensitive(x)]`, true},
		{"release iterated list", "[for x in [sensitive([local.bad])] : nonsensitive(x)[0]]", true},
		{"release after selecting from a protected list", "[for x in [sensitive([sensitive(local.bad)])] : nonsensitive(x[0])]", true},
		{"direct scalar selection before release", "[nonsensitive(sensitive([local.bad])[0])]", true},
		{"direct object selection before release", "[nonsensitive(sensitive({r=local.bad}).r)]", true},
		{"release inherited container mark on scalar", "[for x in [sensitive([local.bad])] : nonsensitive(x[0])]", true},
		{"release selected scalar", "[for x in [[local.held]] : nonsensitive(x[0])]", true},
		{"release iterator protected child", "[for x in [sensitive([local.held])] : nonsensitive(x)[0]]", false},
		{"group iterator", `{for r in local.rows : "section" => nonsensitive(sensitive(r.rule))... if r.keep}["section"]`, true},
		{"marked data survives outer release", "nonsensitive(sensitive([jsonencode({size={min=13,max=2},message=var.secret}),local.bad]))", true},
		{"group ambiguous index", `[local.grouped["section"][0]]`, false},
		{"whole sensitive", "[local.held]", false},
		{"protected sibling", "nonsensitive(sensitive([local.bad,local.held]))", true},
		{"protected indexed member", "[nonsensitive(sensitive([local.bad,local.held]))[1]]", false},
		{"public indexed member", "[nonsensitive(sensitive([local.bad,local.held]))[0]]", true},
		{"surviving ephemeral", "[nonsensitive(sensitive(jsonencode({size={min=11,max=7},message=var.temporary})))]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := replaceOnce(t, base, old, tc.expression)
			writeFile(t, path, src)
			if tc.report {
				checkUseSiteFindings(t, root, "main.tf", src, map[string]useSiteFinding{"first": {issue, "7"}})
				src = replaceOnce(t, src, "min=11,max=7},message=var.note", "min=1,max=7},message=var.note")
				writeFile(t, path, src)
			}
			lint(t, root)
		})
	}
	t.Run("ambiguous index across public bindings", func(t *testing.T) {
		src := replaceOnce(t, base, old, `[local.grouped["section"][0]]`)
		writeFile(t, path, src)
		t.Setenv("TF_VAR_pick", "true")
		lint(t, root)
		t.Setenv("TF_VAR_pick", "false")
		lint(t, root, issue)
		t.Setenv("TF_VAR_note", "bound")
		lint(t, root, issue)
		writeFile(t, path, replaceOnce(t, src, "min=11,max=7", "min=1,max=7"))
		lint(t, root)
	})
	t.Run("bound and unbound surviving ephemeral", func(t *testing.T) {
		src := replaceOnce(t, base, old, "[for x in [sensitive(jsonencode({size={min=13,max=2},message=var.temporary}))] : nonsensitive(x)]")
		writeFile(t, path, src)
		lint(t, root)
		t.Setenv("TF_VAR_temporary", "ephemeral")
		lint(t, root)
	})
	t.Run("conditional stored mark", func(t *testing.T) {
		src := replaceOnce(t, base, old, "nonsensitive(sensitive([local.mixed,local.bad]))") + `
locals {
  mixed = jsonencode({size={min=91,max=1},message=join("",[for r in [{keep=var.pick,v=var.secret},{keep=true,v=var.note}]:r.v if r.keep])}) # conditional
}
`
		writeFile(t, path, src)
		checkUseSiteFindings(t, root, "main.tf", src, map[string]useSiteFinding{"first": {issue, "7"}})
		for _, input := range []string{"true", "false"} {
			t.Setenv("TF_VAR_pick", input)
			t.Setenv("TF_VAR_note", "public")
			if input == "true" {
				lint(t, root, issue)
			} else {
				lint(t, root, issue, issue)
			}
		}
	})
	for _, tc := range []struct{ name, expression string }{
		{"aliased object rows", "[for k,v in local.alias : nonsensitive(v)[0]]"},
		{"same object in different iterator scopes", "[for local in [local.bad,local.bad,local.other,sensitive(local.hidden)] : [for k,v in {row=sensitive([local])} : nonsensitive(v)[0]][0]]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := replaceOnce(t, base, old, tc.expression) + `
locals {
  entries = {first=sensitive([local.bad]),again=sensitive([local.bad]),second=sensitive([local.other]),private=sensitive([sensitive(local.hidden)])}
  alias   = local.entries
  other   = jsonencode({size={min=9,max=3},message=var.note}) # second
  hidden  = jsonencode({size={min=13,max=4},message=var.note})
}
`
			writeFile(t, path, src)
			first, second := useSiteFinding{issue, "7"}, useSiteFinding{issue, "3"}
			checkUseSiteFindings(t, root, "main.tf", src, map[string]useSiteFinding{"first": first, "second": second})
			src = replaceOnce(t, src, "min=11,max=7", "min=1,max=7")
			writeFile(t, path, src)
			checkUseSiteFindings(t, root, "main.tf", src, map[string]useSiteFinding{"second": second})
			writeFile(t, path, replaceOnce(t, src, "min=9,max=3", "min=1,max=3"))
			lint(t, root)
		})
	}
	t.Run("override replaces the indexed constructor", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		src := replaceOnce(t, base, old, "[nonsensitive(local.alias.selected)]") + `
locals {
  alias = local.entries
  entries = {selected=local.held}
  other = jsonencode({size={min=9,max=3},message=var.note}) # second
}
`
		writeFile(t, path, src)
		checkUseSiteFindings(t, root, "main.tf", src, map[string]useSiteFinding{"first": {issue, "7"}})
		override := filepath.Join(root, "override.tf")
		writeFile(t, override, "locals { entries = {selected=sensitive(local.other)} }")
		checkUseSiteFindings(t, root, "main.tf", src, map[string]useSiteFinding{"second": {issue, "3"}})
		writeFile(t, path, replaceOnce(t, src, "min=9,max=3", "min=1,max=3"))
		lint(t, root)
	})
	t.Run("independent repairs and repeated use", func(t *testing.T) {
		src := replaceOnce(t, base, old, "[local.released,local.released,nonsensitive(sensitive(local.other))]") +
			"\nlocals { other = jsonencode({size={min=9,max=3},message=var.note}) } # second\n"
		writeFile(t, path, src)
		first, second := useSiteFinding{issue, "7"}, useSiteFinding{issue, "3"}
		checkUseSiteFindings(t, root, "main.tf", src, map[string]useSiteFinding{"first": first, "second": second})
		src = replaceOnce(t, src, "min=11,max=7", "min=1,max=7")
		writeFile(t, path, src)
		checkUseSiteFindings(t, root, "main.tf", src, map[string]useSiteFinding{"second": second})
		writeFile(t, path, replaceOnce(t, src, "min=9,max=3", "min=1,max=3"))
		lint(t, root)
	})
}
