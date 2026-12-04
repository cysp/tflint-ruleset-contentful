//go:build integration

package main

import (
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

func testProtectedDecisions(t *testing.T) {
	t.Run("decision declassification", testDecisionDeclassification)
	t.Run("JSON decision", testJSONDecision)
	t.Run("JSON local decision", testJSONLocalDecision)
	t.Run("protected decision siblings", testProtectedDecisionSiblings)

	const attribute = `validations = [jsonencode({ size = { min = 1 } })]`
	for _, protection := range []string{"sensitive", "ephemeral"} {
		t.Run(protection, func(t *testing.T) {
			root := fixture(t)
			main := filepath.Join(root, "main.tf")
			source := replaceOnce(t, readFile(t, main), attribute, `validations = [
        jsonencode({size = {min = 8, max = try(tonumber(local.input), 2)}}),
        local.parsed ? jsonencode({size = {min = 9, max = 3}}) : jsonencode({size = {min=1}}),
        jsonencode({size = {min=8,max=4}}),
      ]`) + "\nvariable \"candidate\" {\n type=string\n " + protection + `=true
}
locals {
  input = var.candidate
  parsed = can(tonumber(local.input))
}
`
			writeFile(t, main, source)
			for _, input := range []string{"11", "text"} {
				t.Setenv("TF_VAR_candidate", input)
				lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "4"})
			}
			public := replaceOnce(t, source, protection+"=true", protection+"=false")
			writeFile(t, main, public)
			for _, input := range []string{"11", "text"} {
				t.Setenv("TF_VAR_candidate", input)
				findings := lint(t, root, "size.max must be at least min", "size.max must be at least min")
				spans := []string{"try(tonumber(local.input), 2)", "4"}
				if input == "11" {
					spans[0] = "3"
				}
				slices.SortFunc(findings, func(a, b cliIssue) int { return a.Range.Start.Line - b.Range.Start.Line })
				for i, f := range findings {
					checkSpan(t, f.Range, "main.tf", public, spans[i])
				}
			}
			fixed := replaceOnce(t, public, "min=8,max=4", "min=1,max=4")
			fixed = replaceOnce(t, fixed, "min = 9, max = 3", "min = 1, max = 3")
			writeFile(t, main, replaceOnce(t, fixed, "min = 8, max = try", "min = 1, max = try"))
			lint(t, root)
		})
	}
}

func testDecisionDeclassification(t *testing.T) {
	root := fixture(t)
	main := filepath.Join(root, "main.tf")
	base := readFile(t, main)
	const target = "validations = local.rules"
	const vars = `
variable "probe" {
  type = string
  sensitive = true
}
variable "temporary" {
  type = string
  ephemeral = true
}
locals {
  parsed = can(tonumber(var.probe))
  mixed = {hidden = local.parsed, public = startswith(var.mark, "vis")}
}
`
	const terms = `validations = [jsonencode({enabledMarks = [
        can(tonumber(nonsensitive(var.probe))) ? "declassifiedMark" : "italic",
        can(tonumber(nonsensitive(var.temporary))) ? "redacted-control-ephemeral" : "italic",
        can(tonumber(var.probe)) ? nonsensitive(sensitive("redacted-control-sibling")) : "italic",
        local.mixed.public ? "publicMark" : "italic",
    ]})]`
	source := replaceOnce(t, base, target, terms) + vars
	writeFile(t, main, source)
	t.Setenv("TF_VAR_mark", "visible")
	for _, val := range []string{"12", "unconvertible"} {
		t.Setenv("TF_VAR_probe", val)
		t.Setenv("TF_VAR_temporary", val)
		if val == "12" {
			lint(t, root, `unknown enabledMarks value "declassifiedMark"`, `unknown enabledMarks value "publicMark"`)
		} else {
			lint(t, root, `unknown enabledMarks value "publicMark"`)
		}
	}
}

func testJSONDecision(t *testing.T) {
	root := fixture(t)
	params := filepath.Join(root, "flags.tf")
	const expr = `[jsonencode({size={min=9,max=can(tonumber(var.probe)) ? 2 : 10}}),jsonencode({size={min=9,max=4}})]`
	for _, flag := range []string{"sensitive", "ephemeral"} {
		writeFile(t, params, "variable \"probe\" {\n type=string\n "+flag+"=true\n}\n")
		for _, v := range []string{"12", "unconvertible"} {
			t.Setenv("TF_VAR_probe", v)
			src, span := writeJSONRules(t, root, expr)
			lintSpans(t, root, "model.tf.json", src, map[string]string{`size.max must be at least min (at "/1/size/max")`: span})
			declassified := replaceOnce(t, expr, "tonumber(var.probe)", "tonumber(nonsensitive(var.probe))")
			src, span = writeJSONRules(t, root, declassified)
			want := map[string]string{`size.max must be at least min (at "/1/size/max")`: span}
			if flag == "sensitive" && v == "12" {
				want[`size.max must be at least min (at "/0/size/max")`] = span
			}
			lintSpans(t, root, "model.tf.json", src, want)
		}
	}
}

func testProtectedDecisionSiblings(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	const original = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const definitions = `
variable "public_word" { type=string }
variable "probe" {
 type=string
 sensitive=true
}
locals {
  selected = lookup({numeric="12", word="text"},var.probe,"text")
  cap=can(tonumber(local.selected)) ? 2 : 10
}
`
	const public = `[for word in [var.public_word] : jsonencode({size={min=8,max=strcontains(word,"vis") ? 1 : 9}})]`
	const private = `[jsonencode({size={min=9,max=local.cap}})]`
	const call = "reverse(concat(" + private + "," + public + "))"
	source := replaceOnce(t, readFile(t, path), original, call) + definitions
	writeFile(t, path, source)
	command(t, root, 0, "terraform", "validate")
	for _, probe := range []string{"numeric", "word"} {
		t.Setenv("TF_VAR_probe", probe)
		t.Setenv("TF_VAR_public_word", "visible")
		lintSpans(t, root, "main.tf", source, map[string]string{`size.max must be at least min (at "/0/size/max")`: call})
		t.Setenv("TF_VAR_public_word", "hidden")
		lint(t, root)
	}
}

func testJSONLocalDecision(t *testing.T) {
	root := fixture(t)
	main := filepath.Join(root, "main.tf")
	const original = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	source := replaceOnce(t, readFile(t, main), original, "[local.ruleset.private, local.ruleset.public, local.ruleset.released]")
	writeFile(t, main, source)
	const rule = `{"size":{"min":9,"max":${can(tonumber(var.probe)) ? 2 : 10}}}`
	const public = `{"size":{"min":8,"max":${startswith(var.word,"vis") ? 4 : 10}}}`
	const released = `${nonsensitive(jsonencode({size={min=9,max=can(tonumber(var.probe)) ? 2 : 10}}))}`
	data := `{"locals":{"ruleset":{"private":` + strconv.Quote(rule) + `,"public":` + strconv.Quote(public) + `,"released":` + strconv.Quote(released) + `}}}`
	writeFile(t, filepath.Join(root, "locals.tf.json"), data)
	for _, flag := range []string{"sensitive", "ephemeral"} {
		writeFile(t, filepath.Join(root, "inputs.tf"), "variable \"probe\" {\n type=string\n "+flag+"=true\n}\nvariable \"word\" {type=string}\n")
		for _, val := range []string{"12", "text"} {
			t.Setenv("TF_VAR_probe", val)
			t.Setenv("TF_VAR_word", "visible")
			if flag == "sensitive" && val == "12" {
				findings := lint(t, root, "size.max must be at least min", "size.max must be at least min")
				slices.SortFunc(findings, func(a, b cliIssue) int { return a.Range.Start.Column - b.Range.Start.Column })
				checkSpan(t, findings[0].Range, "locals.tf.json", data, strconv.Quote(public))
				checkSpan(t, findings[1].Range, "locals.tf.json", data, strconv.Quote(released))
			} else {
				lintSpans(t, root, "locals.tf.json", data, map[string]string{`size.max must be at least min (at "/size/max")`: strconv.Quote(public)})
			}
			t.Setenv("TF_VAR_word", "hidden")
			if flag == "sensitive" && val == "12" {
				lintSpans(t, root, "locals.tf.json", data, map[string]string{`size.max must be at least min (at "/size/max")`: strconv.Quote(released)})
			} else {
				lint(t, root)
			}
		}
	}
}
