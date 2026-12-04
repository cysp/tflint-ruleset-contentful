//go:build integration

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func testPartialJSONSequences(t *testing.T) {
	const prefix = "var.pick ? [local.good] : []"
	const defs = `variable "pick" { type = bool }
locals {
  good = jsonencode({size={min=1,max=2}})
  shared = jsonencode({size={min=8,max=2}})
}
`
	const first = "jsonencode({size={min=8,max=2}})"
	const second = "jsonencode({size={min=9,max=2}})"
	const issue = "size.max must be at least min"
	t.Run("partly known fields retain their validation siblings", func(t *testing.T) {
		const fields = `locals {
  wrapped = merge(local.rich_field, {validations = [
    jsonencode({size={min=8,max=2}, message=var.mark}),
    jsonencode({enabledMarks=["redacted-control"], message=sensitive(var.mark)}),
    jsonencode({enabledMarks=["hostMark"]}),
  ]})
}
`
		for _, call := range []string{"reverse([local.wrapped])", "flatten([[local.wrapped]])"} {
			t.Run(call, func(t *testing.T) {
				root := fixture(t)
				path := filepath.Join(root, "fields.tf")
				writeFile(t, path, fields)
				override := `resource "contentful_content_type" "article" { fields = ` + call + " }"
				writeFile(t, filepath.Join(root, "override.tf"), override)
				command(t, root, 0, "terraform", "validate")
				const hostError = `unknown enabledMarks value "hostMark" (at "/0/validations/2/enabledMarks/0")`
				for _, finding := range lint(t, root, issue, hostError) {
					if finding.Message == issue {
						checkSpan(t, finding.Range, "fields.tf", fields, "2")
					} else {
						checkSpan(t, finding.Range, "override.tf", override, call)
					}
				}
				fixed := replaceOnce(t, fields, "min=8", "min=1")
				writeFile(t, path, fixed)
				lintSpans(t, root, "override.tf", override, map[string]string{hostError: call})
				writeFile(t, path, replaceOnce(t, fixed, "hostMark", "bold"))
				lint(t, root)
			})
		}
	})
	t.Run("partly known operation results", func(t *testing.T) {
		const definitions = defs + `variable "note" { type=string }
locals {
  optional = var.pick ? [local.good] : []
  required = jsonencode({size={min=8,max=2},message=var.note})
}
`
		for _, tc := range []struct{ name, rules string }{
			{"reverse", "reverse(concat(local.optional,[local.required]))"},
			{"flatten", "flatten([local.optional,[local.required]])"},
		} {
			for _, syntax := range []string{"native", "json"} {
				t.Run(tc.name+"_"+syntax, func(t *testing.T) {
					root := fixture(t)
					path := filepath.Join(root, "rules.tf")
					writeFile(t, path, definitions)
					if syntax == "json" {
						writeJSONRules(t, root, tc.rules)
					} else {
						main := filepath.Join(root, "main.tf")
						writeFile(t, main, replaceOnce(t, readFile(t, main), `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`, tc.rules))
					}
					command(t, root, 0, "terraform", "validate")
					for _, pick := range []string{"false", "true"} {
						t.Setenv("TF_VAR_pick", pick)
						lintSpans(t, root, "rules.tf", definitions, map[string]string{issue: "2"})
					}
					writeFile(t, path, replaceOnce(t, definitions, "min=8,max=2},message=var.note", "min=1,max=2},message=var.note"))
					lint(t, root)
				})
			}
		}
	})
	t.Run("bound gaps around an unknown encoded rule", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "rules.tf"), defs+`
variable "other" { type=bool }
variable "note" { type=string }
`)
		const rules = "concat(" + prefix + ",[jsonencode({size={min=8,max=2},message=var.note})],var.other ? [local.good] : [])"
		src, span := writeJSONRules(t, root, rules)
		command(t, root, 0, "terraform", "validate")
		for _, tc := range []struct{ pick, other, index string }{
			{"false", "false", "0"},
			{"false", "true", "0"},
			{"true", "false", "1"},
			{"true", "true", "1"},
		} {
			t.Run(tc.pick+"_"+tc.other, func(t *testing.T) {
				t.Setenv("TF_VAR_pick", tc.pick)
				t.Setenv("TF_VAR_other", tc.other)
				lintSpans(t, root, "model.tf.json", src, map[string]string{issue + ` (at "/` + tc.index + `/size/max")`: span})
				writeJSONRules(t, root, strings.Replace(rules, "min=8", "min=1", 1))
				lint(t, root)
				writeJSONRules(t, root, rules)
			})
		}
	})
	t.Run("public unknown slots around an unpositioned rule", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "rules.tf"), defs+`
variable "other" { type=bool }
variable "note" { type=string }
variable "opaque" { type=string }
`)
		const rule = "jsonencode({size={min=8,max=2},message=var.note})"
		const rules = "concat(var.pick ? [var.opaque] : [],[" + rule + "],var.other ? [var.opaque] : [])"
		src, span := writeJSONRules(t, root, rules)
		command(t, root, 0, "terraform", "validate")
		column := strings.Index("${"+rules, "max=2") + len("max=") + 1
		for _, pick := range []bool{false, true} {
			t.Setenv("TF_VAR_pick", strconv.FormatBool(pick))
			t.Setenv("TF_VAR_other", strconv.FormatBool(!pick))
			lintSpans(t, root, "model.tf.json", src, map[string]string{fmt.Sprintf("%s (template line 1, column %d)", issue, column): span})
		}
		writeJSONRules(t, root, strings.Replace(rules, "min=8", "min=1", 1))
		lint(t, root)
	})
	t.Run("mixed gaps retain the host and authored rules", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "rules.tf"), defs+`
variable "other" { type=bool }
variable "note" { type=string }
`)
		const optional = "[jsonencode({size={min=3,max=1}})]"
		const required = "[jsonencode({size={min=8,max=2},message=var.note})]"
		const rules = "concat(var.pick ? " + optional + " : []," + required + ",var.other ? " + optional + " : [])"
		t.Setenv("TF_VAR_pick", "true")
		t.Setenv("TF_VAR_other", "false")
		src, span := writeJSONRules(t, root, rules)
		lintSpans(t, root, "model.tf.json", src, map[string]string{
			issue + ` (at "/0/size/max")`: span, issue + ` (at "/1/size/max")`: span,
		})
		corrected := strings.Replace(rules, "min=8", "min=1", 1)
		src, span = writeJSONRules(t, root, corrected)
		lintSpans(t, root, "model.tf.json", src, map[string]string{issue + ` (at "/0/size/max")`: span})
		writeJSONRules(t, root, strings.ReplaceAll(corrected, "min=3", "min=1"))
		lint(t, root)
	})
	t.Run("mixed gaps locate a partly known field by its type", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "fields.tf")
		const source = `variable "before" { type=bool }
variable "after" { type=bool }
locals {
  symbol = merge(local.rich_field, {type="Symbol", validations=[]})
  rich = merge(local.rich_field, {validations=[
    jsonencode({size={min=8,max=2}, message=var.mark}),
    jsonencode({enabledMarks=["hostMark"]}),
  ]})
}
`
		const call = "concat(var.before ? [local.symbol] : [], [local.rich], var.after ? [local.symbol] : [])"
		span := strconv.Quote("${" + call + "}")
		override := `{"resource":{"contentful_content_type":{"article":{"fields":` + span + `}}}}`
		writeFile(t, filepath.Join(root, "override.tf.json"), override)
		for _, tc := range []struct{ before, after, index string }{{"true", "false", "1"}, {"false", "true", "0"}} {
			t.Setenv("TF_VAR_before", tc.before)
			t.Setenv("TF_VAR_after", tc.after)
			writeFile(t, path, source)
			hostError := `unknown enabledMarks value "hostMark" (at "/` + tc.index + `/validations/1/enabledMarks/0")`
			for _, finding := range lint(t, root, issue, hostError) {
				if finding.Message == issue {
					checkSpan(t, finding.Range, "fields.tf", source, "2")
				} else {
					checkSpan(t, finding.Range, "override.tf.json", override, span)
				}
			}
			fixed := replaceOnce(t, source, "min=8", "min=1")
			writeFile(t, path, fixed)
			lintSpans(t, root, "override.tf.json", override, map[string]string{hostError: span})
			writeFile(t, path, replaceOnce(t, fixed, "hostMark", "bold"))
			lint(t, root)
		}
	})
	t.Run("known length with an unknown encoded rule", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "rules.tf"), defs+`variable "note" { type = string }`+"\n")
		const rule = "jsonencode({size={min=8,max=2},message=var.note})"
		// The known prefix supplies an independent selector error when enabled.
		const enabled = `var.pick ? [jsonencode({range={min=1}})] : []`
		const rules = "concat(" + enabled + ",[" + rule + "])"
		src, span := writeJSONRules(t, root, rules)
		command(t, root, 0, "terraform", "validate")
		column := strings.Index("${"+rules, "max=2") + len("max=") + 1
		lintSpans(t, root, "model.tf.json", src, map[string]string{fmt.Sprintf("%s (template line 1, column %d)", issue, column): span})
		for _, pick := range []string{"false", "true"} {
			t.Run(pick, func(t *testing.T) {
				t.Setenv("TF_VAR_pick", pick)
				want := map[string]string{issue + ` (at "/0/size/max")`: span}
				if pick == "true" {
					want = map[string]string{
						"range does not apply to Symbol" + ` (at "/0/range")`: span,
						issue + ` (at "/1/size/max")`:                         span,
					}
				}
				lintSpans(t, root, "model.tf.json", src, want)
				t.Setenv("TF_VAR_note", "note")
				lintSpans(t, root, "model.tf.json", src, want)
			})
		}
		t.Setenv("TF_VAR_note", "note")
		lintSpans(t, root, "model.tf.json", src, map[string]string{fmt.Sprintf("%s (template line 1, column %d)", issue, column): span})
	})
	t.Run("protected inline operands", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "rules.tf"), defs)
		writeFile(t, filepath.Join(root, "override.tf"), `variable "pick" { sensitive = true }`)
		writeJSONRules(t, root, "concat("+prefix+",["+first+"])")
		command(t, root, 0, "terraform", "validate")
		lint(t, root)
		t.Setenv("TF_VAR_pick", "false")
		lint(t, root)
	})
	t.Run("protected sibling of an unobserved operand", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "rules.tf"), defs)
		writeJSONRules(t, root, "concat("+prefix+",sensitive([local.good]),["+first+"])")
		command(t, root, 0, "terraform", "validate")
		lint(t, root)
	})
	t.Run("ephemeral root input", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "rules.tf"), defs)
		writeFile(t, filepath.Join(root, "override.tf"), `variable "pick" { ephemeral = true }`)
		writeJSONRules(t, root, "concat("+prefix+",["+first+"])")
		lint(t, root)
	})
	t.Run("input protected by module caller", func(t *testing.T) {
		root := fixture(t)
		child := filepath.Join(root, "child")
		if err := os.Mkdir(child, 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(child, "rules.tf"), defs+`
terraform {
  required_providers {
    cms = { source = "cysp/contentful", configuration_aliases = [cms.editor] }
  }
}
`)
		writeJSONRules(t, child, "concat("+prefix+",["+first+"])")
		config := filepath.Join(root, ".tflint.hcl")
		writeFile(t, config, readFile(t, config)+"\n"+`config { call_module_type = "local" }`)
		caller := filepath.Join(root, "caller.tf")
		source := `variable "condition" { type = bool }
module "model" {
  source = "./child"
  providers = { cms.editor = cms.editor }
  pick = sensitive(var.condition)
}`
		writeFile(t, caller, source)
		command(t, root, 0, "terraform", "get")
		command(t, root, 0, "terraform", "validate")
		lint(t, root)
		t.Setenv("TF_VAR_condition", "false")
		lint(t, root)
		writeFile(t, caller, replaceOnce(t, source, "sensitive(var.condition)", "var.condition"))
		lint(t, root, issue)
	})
	for _, tc := range []struct{ name, optional string }{
		{"local prefix", "local.optional"},
		{"inline prefix", prefix},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			writeFile(t, filepath.Join(root, "rules.tf"), defs)
			if tc.optional == "local.optional" {
				writeFile(t, filepath.Join(root, "optional.tf"), "locals { optional = "+prefix+" }")
			}
			labels := "[" + first + "," + second + "]"
			pending := "concat(" + tc.optional + "," + labels + ")"
			src, span := writeJSONRules(t, root, pending)
			command(t, root, 0, "terraform", "validate")
			template := "${" + pending + "}"
			firstColumn := strings.Index(template, "max=2") + len("max=") + 1
			secondColumn := strings.LastIndex(template, "max=2") + len("max=") + 1
			firstIssue := fmt.Sprintf("%s (template line 1, column %d)", issue, firstColumn)
			secondIssue := fmt.Sprintf("%s (template line 1, column %d)", issue, secondColumn)
			lintSpans(t, root, "model.tf.json", src, map[string]string{firstIssue: span, secondIssue: span})
			fixedFirst := strings.Replace(pending, "min=8", "min=1", 1)
			src, span = writeJSONRules(t, root, fixedFirst)
			lintSpans(t, root, "model.tf.json", src, map[string]string{secondIssue: span})
			writeJSONRules(t, root, strings.Replace(fixedFirst, "min=9", "min=1", 1))
			lint(t, root)

			// Reusing a single authored invalid value is one repair.
			writeJSONRules(t, root, "concat("+tc.optional+",[local.shared,local.shared])")
			lintSpans(t, root, "rules.tf", defs, map[string]string{issue: "2"})

			// One encoded expression can itself contain two independent errors.
			encoded := strconv.Quote(`{"in":[true,true]}`)
			rules := "concat(" + tc.optional + ",[" + encoded + "])"
			src, span = writeJSONRules(t, root, rules)
			col := strings.Index("${"+rules+"}", encoded) + 1
			const choice = "in choice must be string or number or null (got boolean)"
			lintSpans(t, root, "model.tf.json", src, map[string]string{
				fmt.Sprintf(`%s (template line 1, column %d, value path "/in/0")`, choice, col): span,
				fmt.Sprintf(`%s (template line 1, column %d, value path "/in/1")`, choice, col): span,
			})

			for _, setup := range []struct{ pick, firstIndex, secondIndex string }{
				{"false", "0", "1"}, {"true", "1", "2"},
			} {
				t.Setenv("TF_VAR_pick", setup.pick)
				src, span = writeJSONRules(t, root, pending)
				lintSpans(t, root, "model.tf.json", src, map[string]string{
					issue + ` (at "/` + setup.firstIndex + `/size/max")`:  span,
					issue + ` (at "/` + setup.secondIndex + `/size/max")`: span,
				})
			}
		})
	}
}

func writeJSONRules(t *testing.T, root, rules string) (source, span string) {
	t.Helper()
	span = strconv.Quote("${" + rules + "}")
	source = `{"resource":{"contentful_content_type":{"json_model":{
  "provider":"cms.editor","space_id":"example","environment_id":"master","content_type_id":"model",
  "name":"Model","description":"","display_field":"title",
  "fields":[{"id":"title","name":"Title","type":"Symbol","localized":false,"required":false,
    "validations":` + span + `}]
}}}}`
	writeFile(t, filepath.Join(root, "model.tf.json"), source)
	return source, span
}
