//go:build integration

package main

import (
	"path/filepath"
	"testing"
)

func testSelectedInstanceValues(t *testing.T) {
	t.Run("tuple arity", testTupleArity)
	const hostRule = `jsonencode({size={min=8,max=lookup({a=2}, each.key, 8)}})`
	const authoredRule = `jsonencode({size={min=8,max=2},message=lookup({a="selected"}, each.key, "")})`
	const issue = "size.max must be at least min"
	for _, tc := range []struct{ name, rule, suffix, message, span string }{
		{"unknown sibling value", hostRule, "[var.serialized]", issue + ` (at "/size/max")`, ""},
		{"unknown sibling membership", authoredRule, `var.pick ? [var.serialized] : []`, issue, "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			model := filepath.Join(root, "model.tf")
			selected := "concat([" + tc.rule + "], " + tc.suffix + ")[0]"
			source := `variable "pick" { type = bool }
resource "contentful_content_type" "model" {
  for_each        = toset(["a"])
  provider        = cms.editor
  space_id        = "example"
  environment_id  = "master"
  content_type_id = "model"
  name            = "Model"
  description     = "Selected validation"
  display_field   = "title"
  fields = [{
    id = "title", name = "Title", type = "Symbol", required = true, localized = false
    validations = [` + selected + `]
  }]
}`
			writeFile(t, model, source)
			command(t, root, 0, "terraform", "validate")
			span := tc.span
			if span == "" {
				span = selected
			}
			lintSpans(t, root, "model.tf", source, map[string]string{tc.message: span})
			writeFile(t, model, replaceOnce(t, source, "min=8", "min=1"))
			lint(t, root)
		})
	}
}

func testTupleArity(t *testing.T) {
	const title = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const bad = `jsonencode({size={min=8,max=2}})`
	const seq = "concat(var.prefix, [" + bad + "])"
	for _, tc := range []struct{ name, typ, rules string }{
		{"empty tuple", "tuple([])", "[" + seq + "[0]]"},
		{"one tuple member", "tuple([string])", "[" + seq + "[1]]"},
		{"element wraparound", "tuple([string])", "[element(" + seq + ", 3)]"},
		{"slice", "tuple([string])", "slice(" + seq + ", 1, 2)"},
		{"unknown list length", "list(string)", "[" + seq + "[1]]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			main := filepath.Join(root, "main.tf")
			source := replaceOnce(t, readFile(t, main), title, tc.rules) +
				"\nvariable \"prefix\" {\n  type = " + tc.typ + "\n  nullable = false\n}\n"
			writeFile(t, main, source)
			command(t, root, 0, "terraform", "validate")
			if tc.typ == "list(string)" {
				lint(t, root)
				return
			}
			lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, main, replaceOnce(t, source, "min=8", "min=1"))
			lint(t, root)
		})
	}
}
