//go:build integration

package main

import (
	"path/filepath"
	"testing"
)

func testZipmap(t *testing.T) {
	const original = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	base := readFile(t, path) + `
variable "pick" {
  type = bool
  nullable = false
}
locals {
  good = jsonencode({size={min=1,max=2}})
  partial = jsonencode({size={min=7,max=3},message=tostring(var.pick)})
  winners = [sensitive(local.good),local.partial]
  aliased = local.winners
  protected_winner = [local.good,sensitive(local.partial)]
  partial_good = jsonencode({size={min=1,max=3},message=tostring(var.pick)})
}
`
	with := func(expr string) string {
		src := replaceOnce(t, base, original, expr)
		writeFile(t, path, src)
		return src
	}
	const zipped = `[zipmap(["a","a"],[local.partial_good,local.partial])["a"]]`
	src := with(zipped)
	command(t, root, 0, "terraform", "validate")
	lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "3"})
	writeFile(t, path, replaceOnce(t, src, "min=7,max=3", "min=1,max=3"))
	lint(t, root)
	with(replaceOnce(t, zipped, "local.partial_good,local.partial", "local.partial,local.partial_good"))
	lint(t, root)
	for _, tc := range []struct {
		name, rules string
		bad         bool
	}{
		{"coerced duplicate keys", `[zipmap([1,"1"],[local.partial_good,local.partial])["1"]]`, true},
		{"expanded aliased operands", `[zipmap([["a","a"],local.aliased]...).a]`, true},
		{"aliased overwritten protected member", `[zipmap(["a","a"],local.aliased).a]`, true},
		{"aliased protected winner", `[zipmap(["a","a"],local.protected_winner).a]`, false},
		{"overwritten protected member", `[zipmap(["a","a"],[sensitive(local.partial_good),local.partial])["a"]]`, true},
		{"protected winning member", `[zipmap(["a","a"],[local.partial_good,sensitive(local.partial)])["a"]]`, false},
		{"protected key", `[zipmap([sensitive("a"),"a"],[local.partial_good,local.partial])["a"]]`, false},
		{"unknown overriding key", `[zipmap(["a",var.pick ? "a" : "b"],[local.partial,local.partial_good])["a"]]`, false},
		{"failed pair count", `[try(zipmap(["a", "a"],[local.partial])["a"],local.good)]`, false},
		{"all effective values", `values(zipmap(["a","a"],[local.partial_good,local.partial]))`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := with(tc.rules)
			if tc.bad {
				lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "3"})
				writeFile(t, path, replaceOnce(t, src, "min=7,max=3", "min=1,max=3"))
			}
			lint(t, root)
		})
	}
	t.Run("protected key decision", func(t *testing.T) {
		with(`[zipmap(["a",can(tonumber(var.secret)) ? "a" : "b"],[local.partial_good,local.partial])["a"]]`)
		for _, input := range []string{"text", "9"} {
			t.Setenv("TF_VAR_secret", input)
			lint(t, root)
		}
	})
	t.Run("two winning terms", func(t *testing.T) {
		src := with(`values(zipmap(["a","a","b"],[
				local.partial_good,
				jsonencode({size={min=17,max=local.cap},message=tostring(var.pick)}),
				jsonencode({size={min=18,max=local.cap},message=tostring(var.pick)}),
			]))`) + "\nlocals { cap=2 }\n"
		writeFile(t, path, src)
		found := lint(t, root, "size.max must be at least min", "size.max must be at least min")
		for _, issue := range found {
			checkSpan(t, issue.Range, "main.tf", src, "local.cap")
		}
		if found[0].Range == found[1].Range {
			t.Fatal("the two independently authored winning values need distinct repair sites")
		}
		src = replaceOnce(t, src, "min=17", "min=1")
		writeFile(t, path, src)
		lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "local.cap"})
		writeFile(t, path, replaceOnce(t, src, "min=18", "min=1"))
		lint(t, root)
	})
}
