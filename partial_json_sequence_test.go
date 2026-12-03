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
	t.Run("known total resolves both gap lengths", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "rules.tf"), defs+`
variable "other" { type=bool }
variable "note" { type=string }
`)
		const rules = "concat(" + prefix + ",[jsonencode({size={min=8,max=2},message=var.note})],var.other ? [local.good] : [])"
		src, span := writeJSONRules(t, root, rules)
		command(t, root, 0, "terraform", "validate")
		for _, tc := range []struct{ binding, index string }{{"false", "0"}, {"true", "1"}} {
			t.Run(tc.binding, func(t *testing.T) {
				t.Setenv("TF_VAR_pick", tc.binding)
				t.Setenv("TF_VAR_other", tc.binding)
				lintSpans(t, root, "model.tf.json", src, map[string]string{issue + ` (at "/` + tc.index + `/size/max")`: span})
				writeJSONRules(t, root, strings.Replace(rules, "min=8", "min=1", 1))
				lint(t, root)
				writeJSONRules(t, root, rules)
			})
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
