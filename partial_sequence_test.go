//go:build integration

package main

import (
	"path/filepath"
	"testing"
)

func testPartialSequences(t *testing.T) {
	t.Run("selected instance values", testSelectedInstanceValues)
	t.Run("collection sources", testExpandedConcatAndMappingValues)
	const definitions = `
variable "pick" { type = bool }
locals {
  bad  = jsonencode({ size = { min = 8, max = 2 } })
  good = jsonencode({ size = { min = 2, max = 8 } })
  optional = var.pick ? [local.good] : []
  rows = [{ include = var.pick, rule = local.good }, { include = true, rule = local.bad }]
}
`
	const titleRules = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const filteredPrefix = "[for row in [{include=true, rule=local.bad}, {include=var.pick, rule=local.good}] : row.rule if row.include]"
	for _, tc := range []struct{ name, rules string }{
		{"known prefix", "concat([local.bad], local.optional)"},
		{"known suffix", "concat(local.optional, [local.bad])"},
		{"nested concat and filter", "concat([for row in local.rows : row.rule if row.include], local.optional)"},
		{"filtered suffix", "[for row in local.rows : row.rule if row.include]"},
		{"filtered prefix", filteredPrefix},
		{"select fixed prefix", "[" + filteredPrefix + "[0]]"},
		{"index concat prefix", "[concat([local.bad], local.optional)[0]]"},
		{"slice concat prefix", "slice(concat([local.bad], local.optional), 0, 1)"},
		{"element concat suffix", "[element(concat(local.optional, [local.bad]), -1)]"},
		{"slice across gap", "slice(concat([local.bad], local.optional, [local.good]), 0, 2)"},
		{"select nested member", "[concat([{rules = [local.bad]}], var.pick ? [{rules = [local.good]}] : [])[0].rules[0]]"},
		{"negative element after two gaps", "[element(concat(local.optional, [local.good], local.optional, [local.bad, local.good]), -2)]"},
		{"negative element of filtered rows", "[element([for row in local.rows : row.rule if row.include], -1)]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			path := filepath.Join(root, "main.tf")
			source := replaceOnce(t, readFile(t, path), titleRules, tc.rules) + definitions
			writeFile(t, path, source)
			command(t, root, 0, "terraform", "validate")
			lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, path, replaceOnce(t, source, "min = 8, max = 2", "min = 2, max = 8"))
			lint(t, root)
		})
	}
	t.Run("index after optional prefix", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		source := replaceOnce(t, readFile(t, path), titleRules, "[concat(local.optional, [local.bad])[0]]") + definitions
		writeFile(t, path, source)
		lint(t, root)
		t.Setenv("TF_VAR_pick", "true")
		lint(t, root)
		t.Setenv("TF_VAR_pick", "false")
		lint(t, root, "size.max must be at least min")
	})
	t.Run("partial fields and item validations", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "rules.tf")
		writeFile(t, path, definitions)
		writeFile(t, filepath.Join(root, "override.tf"), `
resource "contentful_content_type" "article" {
  fields = concat(var.pick ? [local.rich_field] : [], [{
    id = "tags", name = "Tags", type = "Array", localized = false, required = false
    items = { type = "Symbol", validations = concat(local.optional, [local.bad]) }
  }])
}
`)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "rules.tf", definitions, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, path, replaceOnce(t, definitions, "min = 8, max = 2", "min = 2, max = 8"))
		lint(t, root)
	})
	t.Run("optional membership and protection", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		base := readFile(t, path) + definitions
		for _, rules := range []string{
			"[for row in [{include=var.pick, rule=local.bad}] : row.rule if row.include]",
			"[[for row in local.rows : row.rule if row.include][0]]",
			"[element(concat(local.optional, [local.bad], local.optional, [local.good]), -2)]",
			"[element(concat([local.bad], local.optional), 3)]",
			"slice(concat(local.optional, [local.good, local.bad]), 1, 2)",
			"[element(concat([local.bad], local.optional), sensitive(0))]",
			"slice(concat([local.bad], local.optional), 0, sensitive(1))",
			"concat(sensitive(local.optional), [local.bad])",
			"concat([local.bad], concat(sensitive([local.good]), local.optional))",
			"[for row in local.rows : row.rule if sensitive(row.include)]",
			"[jsonencode({in=concat([], var.pick ? [1] : [])})]",
		} {
			writeFile(t, path, replaceOnce(t, base, titleRules, rules))
			lint(t, root)
		}
	})
	t.Run("list element coercion", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		source := replaceOnce(t, readFile(t, path), "validations = local.rules", `validations = [jsonencode({
      enabledMarks = concat(tolist([false]), var.pick ? tolist(["bold"]) : tolist([]))
    })]`) + definitions
		writeFile(t, path, source)
		lintSpans(t, root, "main.tf", source, map[string]string{`unknown enabledMarks value "false" (at "/0")`: "tolist([false])"})
		writeFile(t, path, replaceOnce(t, source, "tolist([false])", `tolist(["italic"])`))
		lint(t, root)
	})
	t.Run("unbound list element type", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		source := replaceOnce(t, readFile(t, path), titleRules, `[jsonencode({in=concat(tolist([false]), var.choices)})]`) +
			"\nvariable \"choices\" { type = list(any) }\n"
		writeFile(t, path, source)
		lint(t, root)
		t.Setenv("TF_VAR_choices", `["choice"]`)
		lint(t, root)
		t.Setenv("TF_VAR_choices", "[]")
		lint(t, root, "in choice must be string or number or null (got boolean)")
	})
	t.Run("context errors after optional prefix", testPartialSequencePlacements)
	t.Run("unknown rules can supply a required node", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		source := replaceOnce(t, readFile(t, path), "validations = local.rules", `validations = concat(
      [jsonencode({enabledNodeTypes=["embedded-resource-block"]})],
      var.pick ? [jsonencode({nodes={"embedded-resource-block"={
        validations=[], allowedResources=[{type="Contentful:Entry",source="crn:contentful:::content:spaces/other",contentTypes=["article"]}]
      }}})] : []
    )`) + definitions
		writeFile(t, path, source)
		lint(t, root)
		t.Setenv("TF_VAR_pick", "false")
		lint(t, root, "requires nodes.embedded-resource-block.allowedResources")
		t.Setenv("TF_VAR_pick", "true")
		lint(t, root)
	})
}

func testExpandedConcatAndMappingValues(t *testing.T) {
	const titleRules = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const definitions = `
variable "pick" { type = bool }
variable "note" { type = string }
locals {
  bad = jsonencode({size={min=8,max=2}, message=var.note})
  good = jsonencode({size={min=2,max=8}})
  rules_by_key = {z=local.good, a=local.bad}
  parts = [var.pick ? [local.good] : [], [local.bad]]
  choices = [tolist([false]), var.pick ? tolist(["valid"]) : tolist([])]
  empty = []
  invalid_parts = [[local.bad], null]
}
`
	t.Run("expanded argument placements", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		source := replaceOnce(t, readFile(t, path), titleRules, "concat(local.parts...) # first")
		source = replaceOnce(t, source, "    local.rich_field,", `    {
      id="subtitle", name="Subtitle", type="Symbol", required=true, localized=false
      validations = concat(local.parts...) # second
    },
    local.rich_field,`)
		source += replaceOnce(t, definitions, "size={min=8,max=2}", "range={min=8}")
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		const issue = `range does not apply to Symbol (at "/1/0")`
		checkUseSiteFindings(t, root, "main.tf", source, map[string]useSiteFinding{
			"first":  {issue, "local.parts"},
			"second": {issue, "local.parts"},
		})
		writeFile(t, path, replaceOnce(t, source, "range={min=8}", "size={min=8}"))
		lint(t, root)
	})
	for _, tc := range []struct {
		name, rules string
		want        bool
	}{
		{"values", "values({length=local.bad})", true},
		{"values empty", "values({})", false},
		{"values lexicographic first", "[values(tomap(local.rules_by_key))[0]]", true},
		{"values lexicographic last", "[values(tomap(local.rules_by_key))[1]]", false},
		{"values unknown key", "values({a=local.bad, (var.note)=local.good})", false},
		{"values protected map", "values(sensitive(local.rules_by_key))", false},
		{"values protected key", "values({(sensitive(var.note))=local.bad})", false},
		{"values protected sibling", "values({a=local.bad, z=sensitive(local.bad)})", true},
		{"values protected member", "values({a=local.good, z=sensitive(local.bad)})", false},
		{"expanded concat", "concat(local.parts...)", true},
		{"expanded concat with leading argument", "concat([local.good], local.parts...)", true},
		{"empty expansion with leading argument", "concat([local.bad], local.empty...)", true},
		{"empty protected expansion", "concat([local.bad], sensitive(local.empty)...)", true},
		{"expanded element coercion", "[jsonencode({in=concat(local.choices...)})]", false},
		{"expanded invalid operand", "try(concat(local.invalid_parts...), [local.good])", false},
		{"expanded concat optional first", "[concat(local.parts...)[0]]", false},
		{"expanded protected arguments", "concat(sensitive(local.parts)...)", false},
		{"nested expanded protected arguments", "concat([local.bad], concat(sensitive(local.parts)...))", false},
		{"expanded unknown arguments", "concat((var.pick ? [[local.bad]] : [[local.good]])...)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			path := filepath.Join(root, "main.tf")
			source := replaceOnce(t, readFile(t, path), titleRules, tc.rules) + definitions
			writeFile(t, path, source)
			command(t, root, 0, "terraform", "validate")
			if !tc.want {
				lint(t, root)
				return
			}
			lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, path, replaceOnce(t, source, "min=8,max=2", "min=1,max=2"))
			lint(t, root)
		})
	}
}
