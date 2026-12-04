//go:build integration

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func testMappedMembers(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	base := readFile(t, path) + `
variable "pick" {
  type = bool
  nullable = false
}
variable "records" { type=map(object({v=string})) }
locals {
  bad = jsonencode({size={min=8,max=2},message=var.mark})
  good = jsonencode({size={min=1,max=2}})
  optional = var.pick ? ["HELP"] : []
  table = {SITE=local.bad,HELP=local.good}
  ids = IDS
}
`
	const title = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	for _, tc := range []struct{ name, ids, mapping string }{
		{"concatenated IDs", `concat(local.optional,["SITE"])`, `{SITE=local.bad,HELP=local.good}[k]`},
		{"sorted set IDs", `sort(tolist(setunion(toset(["SITE"]),toset(local.optional))))`, `{site=local.bad,help=local.good}[lower(k)]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := replaceOnce(t, base, "IDS", tc.ids)
			src = replaceOnce(t, src, title, "[for k in local.ids : "+tc.mapping+"]")
			writeFile(t, path, src)
			command(t, root, 0, "terraform", "validate")
			lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
			lint(t, root)
		})
	}
	const typedLists = `concat(tolist([123]),slice(tolist(["type-marker"]),0,0),var.pick ? tolist([42]) : tolist([]))`
	const mixed = "concat(" + typedLists + ",[123])"
	for _, tc := range []struct {
		name, ids, expr string
		bad             bool
	}{
		{"required prefix", `concat(["SITE"],local.optional)`, `[[for k in local.ids : local.table[k]][0]]`, true},
		{"optional prefix", `concat(local.optional,["SITE"])`, `[[for k in local.ids : local.table[k]][0]]`, false},
		{"index-dependent mapping", `concat(local.optional,["SITE"])`, `[for i,k in local.ids : i==0 ? local.table[k] : local.good]`, false},
		{"optional mapped rule", `concat(["HELP"],var.pick?["SITE"]:[])`, `[for k in local.ids : local.table[k]]`, false},
		{"known filter clears optional invalid ID", `concat(var.pick?["absent"]:[],["SITE"])`, `[for k in local.ids : local.table[k] if k!="absent"]`, true},
		{"optional missing key", `concat(var.pick?["absent"]:[],["SITE"])`, `[for k in local.ids : local.table[k]]`, false},
		{"unresolved optional key can fail", `concat(local.optional,["SITE"])`, `[for k in local.ids : {SITE=local.bad,HELP=local.good}[k=="HELP"?var.key:k]]`, false},
		{"optional missing key can fail", `concat(var.pick?["absent"]:[],["SITE"])`, `try([for k in local.ids : local.table[k]], [local.good])`, false},
		{"unknown public filter on optional ID", `concat(local.optional,["SITE"])`, `[for k in local.ids : local.table[k] if k=="SITE" || var.pick]`, true},
		{"unresolved filter on required ID", `concat(local.optional,["SITE"])`, `[for k in local.ids : local.table[k] if k=="HELP" || var.pick]`, false},
		{"filtered required ID", `concat(local.optional,["SITE"])`, `[for k in local.ids : local.table[k] if k=="HELP"]`, false},
		{"protected filter", `concat(local.optional,["SITE"])`, `[for k in local.ids : local.table[k] if sensitive(k=="SITE")]`, false},
		{"protected collection member", `concat(var.pick?[sensitive("HELP")]:[],["SITE"])`, `[for k in local.ids : local.table[k]]`, false},
		{"iterator shadows local", `concat(local.optional,["SITE"])`, `[for local in local.ids : {SITE=jsonencode({size={min=8,max=2}}),HELP=jsonencode({unique=true})}[local]]`, true},
		{"ambiguous sorted position", `sort(tolist(setunion(["SITE"],toset(local.optional))))`, `[[for k in local.ids : local.table[k]][0]]`, false},
		{"converted list does not contain a numeric ID", typedLists, `[for k in local.ids : k==123 ? jsonencode({size={min=8,max=2}}) : local.good]`, false},
		{"mapped partial string from selected arm", typedLists, `[for k in local.ids : k=="123" ? local.bad : local.good]`, true},
		{"mapped partial string is optional", typedLists, `[for k in local.ids : k=="42" ? local.bad : local.good]`, false},
		{"optional row can fail in selected arm", typedLists, `try([for k in local.ids : k=="123" ? local.bad : var.records[var.key].v],[local.good])`, false},
		{"converted list contains a string ID", typedLists, `[for k in local.ids : k=="123" ? jsonencode({size={min=8,max=2}}) : local.good]`, true},
		{"mixed tuple retains converted string", mixed, `[for k in local.ids : k=="123" ? jsonencode({size={min=8,max=2}}) : local.good]`, true},
		{"mixed tuple retains native number", mixed, `[for k in local.ids : k==123 ? jsonencode({size={min=8,max=2}}) : local.good]`, true},
		{"mixed tuple first position is a string", mixed, `[[for k in local.ids : k==123 ? jsonencode({size={min=8,max=2}}) : local.good][0]]`, false},
		{"static attribute after lookup", `concat(local.optional,["SITE"])`, `[for k in local.ids : {SITE={v=local.bad},HELP={v=local.good}}[k].v]`, true},
		{"selected intermediate can fail", `concat(local.optional,["SITE"])`, `[for k in local.ids : {SITE={v=local.bad},HELP=var.records[var.key]}[k].v]`, false},
		{"optional row lacks selected attribute", `concat(local.optional,["SITE"])`, `[for k in local.ids : {SITE={v=local.bad},HELP={other=local.good}}[k].v]`, false},
		{"numeric object key", `concat(var.pick?[42]:[],[123])`, `[for k in local.ids : {"123"=local.bad,"42"=local.good}[k]]`, true},
		{"numeric iteration preserves type", `concat(var.pick?[42]:[],[123])`, `[for k in local.ids : k=="123" ? local.bad : local.good]`, false},
		{"protected source computation", `concat(can(tonumber(var.secret))?["HELP"]:[],["SITE"])`, `[for k in local.ids : local.table[k]]`, false},
		{"sorted numbers convert to strings", `sort(concat(["SITE"],var.pick?[42]:[]))`, `[for k in local.ids : {"42"=local.good,SITE=local.bad}[k]]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := replaceOnce(t, base, "IDS", tc.ids)
			src = replaceOnce(t, src, title, tc.expr)
			writeFile(t, path, src)
			command(t, root, 0, "terraform", "validate")
			if tc.bad {
				lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
				writeFile(t, path, strings.ReplaceAll(src, "min=8,max=2", "min=1,max=2"))
			}
			lint(t, root)
		})
	}
	t.Run("partial row decision remains valid after binding", func(t *testing.T) {
		const decision = `try((k!="GONE") || local.alias_operand,false)`
		for _, tc := range []struct {
			name, operand, expr string
			reports             bool
		}{
			{"row selector with fallible conversion", `var.pick?"invalid":"true"`, "[for k in local.ids : " + decision + " ? local.bad:local.good]", false},
			{"row filter with fallible conversion", `var.pick?"invalid":"true"`, "[for k in local.ids : local.bad if " + decision + "]", false},
			{"row selector with convertible strings", `var.pick?"false":"true"`, "[for k in local.ids : " + decision + " ? local.bad:local.good]", true},
			{"row filter with convertible strings", `var.pick?"false":"true"`, "[for k in local.ids : local.bad if " + decision + "]", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := replaceOnce(t, base, "IDS", `sort(tolist(setunion(["SITE"],toset(local.optional))))`)
				src = replaceOnce(t, src, title, tc.expr) + "\nlocals { operand = " + tc.operand + " }\nlocals { alias_operand = local.operand }\n"
				writeFile(t, path, src)
				command(t, root, 0, "terraform", "validate")
				if tc.reports {
					lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
					writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
				}
				lint(t, root)
			})
		}
	})
	t.Run("nested concat shape through aliases", func(t *testing.T) {
		const numeric = `concat([123],var.pick?[42]:[])`
		for _, tc := range []struct {
			name, inner, outer, expr string
			reports                  bool
		}{
			{"nested tuple", `concat(["SITE"],local.optional)`, `concat(local.alias,local.optional)`, `[for k in local.ids : local.table[k]]`, true},
			{"optional first position", `concat(["SITE"],local.optional)`, `concat(local.optional,local.alias)`, `[[for k in local.ids : local.table[k]][0]]`, false},
			{"protected optional input", `concat(["SITE"],var.pick?[sensitive("HELP")]:[])`, `concat(local.alias,local.optional)`, `[for k in local.ids : local.table[k]]`, false},
			{"tuple retains numeric ID", numeric, `concat(local.alias,tolist(["123"]))`, `[[for k in local.ids : k==123 ? local.bad : local.good][0]]`, true},
			{"tuple first ID stays numeric", numeric, `concat(local.alias,tolist(["123"]))`, `[[for k in local.ids : k=="123" ? local.bad : local.good][0]]`, false},
			{"nested list converts outer operand", typedLists, `concat(local.alias,tolist([456]))`, `[for k in local.ids : k==456 ? local.bad : local.good]`, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := replaceOnce(t, base, "IDS", tc.outer)
				expr := strings.ReplaceAll(tc.expr, "local.bad", `jsonencode({size={min=8,max=2}})`)
				src = replaceOnce(t, src, title, expr) + "\nlocals {\n inner=" + tc.inner + "\n alias=local.inner\n}\n"
				writeFile(t, path, src)
				command(t, root, 0, "terraform", "validate")
				if tc.reports {
					lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
					writeFile(t, path, strings.ReplaceAll(src, "min=8,max=2", "min=1,max=2"))
				}
				lint(t, root)
			})
		}
	})
	t.Run("independent definitions and repeated IDs", func(t *testing.T) {
		src := replaceOnce(t, base, "IDS", `concat(local.optional,["SITE","ALT","SITE"])`)
		src = replaceOnce(t, src, title, `[for k in local.ids : local.table[k]]`)
		src = replaceOnce(t, src, "min=8,max=2},message=var.mark})", "min=8,max=2},message=var.mark}) # first")
		src = replaceOnce(t, src, "  table = {SITE=local.bad,HELP=local.good}", "  alt = jsonencode({size={min=9,max=2}}) # second\n  table = {SITE=local.bad,HELP=local.good,ALT=local.alt}")
		one := useSiteFinding{"size.max must be at least min", "2"}
		for _, fix := range []string{"", "first", "second", "both"} {
			current := src
			want := map[string]useSiteFinding{"first": one, "second": one}
			if fix == "first" || fix == "both" {
				current = replaceOnce(t, current, "min=8,max=2", "min=1,max=2")
				delete(want, "first")
			}
			if fix == "second" || fix == "both" {
				current = replaceOnce(t, current, "min=9,max=2", "min=1,max=2")
				delete(want, "second")
			}
			writeFile(t, path, current)
			checkUseSiteFindings(t, root, "main.tf", current, want)
		}
	})
}
