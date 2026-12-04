//go:build integration

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func testFilteredRowSelections(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	const title = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	const defs = `
variable "pick" { type = bool }
locals {
  bad = jsonencode({size={min=8,max=2},message=var.mark})
  good = jsonencode({size={min=1,max=2}})
  rows = [{v=local.good, k="s", keep=var.pick},{v=local.bad, k="s", keep=true}]
  kept = [for r in local.rows : r if r.keep]
  grouped = {for r in local.rows : r.k => r.v... if r.keep}
}
`
	fixtureSource := readFile(t, path)
	base := fixtureSource + defs
	for _, tc := range []struct{ name, expr string }{
		{"full splat", "local.kept[*].v"},
		{"selected group", "local.grouped[\"s\"]"},
		{"flattened groups", "flatten(values(local.grouped))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := replaceOnce(t, base, title, tc.expr)
			writeFile(t, path, source)
			command(t, root, 0, "terraform", "validate")
			lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, path, replaceOnce(t, source, "min=8,max=2", "min=1,max=2"))
			lint(t, root)
			onlyOptional := replaceOnce(t, source, "k=\"s\", keep=var.pick", "k=\"s\", keep=true")
			onlyOptional = replaceOnce(t, onlyOptional, "v=local.bad, k=\"s\", keep=true", "v=local.bad, k=\"s\", keep=var.pick")
			writeFile(t, path, onlyOptional)
			lint(t, root)
			t.Setenv("TF_VAR_pick", "false")
			lint(t, root)
			t.Setenv("TF_VAR_pick", "true")
			lint(t, root, "size.max must be at least min")
		})
	}

	t.Run("scoped prefix selects a fixed position", func(t *testing.T) {
		const definitions = `
variable "prefix" { type=string }
locals {
  good=jsonencode({size={min=1,max=2},message=var.mark})
  bad=jsonencode({size={min=8,max=2},message=var.mark})
  rows=[
    {word="visible", keep=false, v=local.good},
    {word="always", keep=true, v=local.bad},
    {word="hidden", keep=false, v=local.good},
  ]
  grouped={for r in local.rows : "s"=>r.v... if r.keep || PREDICATE}
}
`
		for _, tc := range []struct {
			predicate string
			bad       bool
		}{
			{`startswith(r.word,"hi")`, true},
			{`startswith(r.word,"vi")`, false},
			{`substr(r.word,0,2)=="hi"`, true},
			{`substr(r.word,0,2)=="vi"`, false},
			{`startswith(r.word,var.prefix)`, false},
			{`startswith(r.word,sensitive("hi"))`, false},
		} {
			t.Run(tc.predicate, func(t *testing.T) {
				src := replaceOnce(t, fixtureSource, title, "[local.grouped.s[0]]") + replaceOnce(t, definitions, "PREDICATE", tc.predicate)
				writeFile(t, path, src)
				command(t, root, 0, "terraform", "validate")
				if tc.bad {
					lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
					writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
				}
				lint(t, root)
			})
		}
	})

	t.Run("host resolves grouped filter", func(t *testing.T) {
		const defs = `
variable "prefix" { type=string }
locals {
  good=jsonencode({size={min=1,max=2}})
  bad=jsonencode({size={min=8,max=2}})
  rows=[{v=local.good,force=true,word="other"},{v=local.bad,force=false,word="visible"}]
  grouped={for r in local.rows:"s"=>r.v... if r.force ? true : strcontains(r.word,var.prefix)}
}
`
		source := replaceOnce(t, fixtureSource, title, "local.grouped.s") + defs
		for _, partial := range []bool{false, true} {
			name := "whole"
			if partial {
				name = "partial"
			}
			t.Run(name, func(t *testing.T) {
				src := source
				if partial {
					src = replaceOnce(t, src, "good=jsonencode({size={min=1,max=2}})", "good=jsonencode({size={min=1,max=2},message=var.mark})")
				}
				writeFile(t, path, src)
				command(t, root, 0, "terraform", "validate")
				lint(t, root)
				t.Setenv("TF_VAR_prefix", "hid")
				lint(t, root)
				t.Setenv("TF_VAR_prefix", "vis")
				lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "2"})
				writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
				lint(t, root)
			})
		}
		t.Run("host slot and predicate protection", func(t *testing.T) {
			src := source
			t.Setenv("TF_VAR_prefix", "vis")
			writeFile(t, path, replaceOnce(t, src, "bad=jsonencode({size={min=8,max=2}})", "bad=jsonencode({size={min=8,max=2},message=var.secret})"))
			lint(t, root)
			writeFile(t, path, replaceOnce(t, src, "r.word,var.prefix", "r.word,sensitive(var.prefix)"))
			lint(t, root)
		})
		t.Run("intermediate group length", func(t *testing.T) {
			src := source
			src = replaceOnce(t, src, `word="visible"}]`, `word="visible"},{v=local.good,force=false,word="hidden"}]`)
			writeFile(t, path, src)
			lint(t, root)
			t.Setenv("TF_VAR_prefix", "hid")
			lint(t, root)
			t.Setenv("TF_VAR_prefix", "vis")
			lint(t, root, "size.max must be at least min")
			writeFile(t, path, replaceOnce(t, src, "min=8,max=2", "min=1,max=2"))
			lint(t, root)
		})
	})
	t.Run("flattened groups retain independent placements", func(t *testing.T) {
		src := replaceOnce(t, base, "min=8,max=2", "min=8")
		src = replaceOnce(t, src, "bad = jsonencode({size=", "bad = jsonencode({range=")
		src = replaceOnce(t, src, "good = jsonencode({size={min=1,max=2}})", "good = jsonencode({unique=true})")
		writeFile(t, path, src)
		const expr = "flatten(values(local.grouped))"
		const fields = `resource "contentful_content_type" "article" {
  fields=[
    {id="one",name="One",type="Symbol",required=true,localized=false,validations=RULES},
    {id="two",name="Two",type="Symbol",required=true,localized=false,validations=RULES},
  ]
}
`
		override := filepath.Join(root, "override.tf")
		body := strings.ReplaceAll(fields, "RULES", expr)
		writeFile(t, override, body)
		t.Cleanup(func() { writeFile(t, override, "") })
		const msg = "range does not apply to Symbol"
		found := lint(t, root, msg, msg)
		for _, issue := range found {
			checkSpan(t, issue.Range, "override.tf", body, expr)
		}
		if found[0].Range == found[1].Range {
			t.Fatal("independent use sites share one location")
		}
		body = replaceOnce(t, body, `name="One",type="Symbol"`, `name="One",type="Number"`)
		writeFile(t, override, body)
		remaining := lint(t, root, msg)
		if remaining[0].Range.Start.Line != 4 {
			t.Fatalf("remaining finding: %+v", remaining)
		}
		writeFile(t, override, strings.ReplaceAll(body, `type="Symbol"`, `type="Number"`))
		lint(t, root)
		// Both bad selectors move after the optional prefix. Their absolute
		// positions are unknown; the source and use identify each repair.
		body = strings.ReplaceAll(fields, "RULES", expr)
		writeFile(t, override, body)
		src = replaceOnce(t, src, `{v=local.bad, k="s", keep=true}]`, `{v=local.bad, k="s", keep=true},{v=local.second,k="s",keep=true}]`)
		src += "\nlocals { second=jsonencode({range={min=9}}) }\n"
		writeFile(t, path, src)
		all := lint(t, root, msg, msg, msg, msg)
		unrepaired := map[issue]bool{}
		for _, finding := range all {
			checkSpan(t, finding.Range, "override.tf", body, expr)
			unrepaired[issue{finding.Message, finding.Range}] = true
		}
		for _, part := range []string{"range={min=8}", "range={min=9}"} {
			repaired := replaceOnce(t, src, part, "unique=true")
			writeFile(t, path, repaired)
			remaining := lint(t, root, msg, msg)
			if remaining[0].Range == remaining[1].Range {
				t.Fatal("remaining selector must retain both placements")
			}
			for _, finding := range remaining {
				id := issue{finding.Message, finding.Range}
				if !unrepaired[id] {
					t.Fatalf("unexpected identity after repairing %s: %+v", part, finding)
				}
				delete(unrepaired, id)
			}
		}
		writeFile(t, path, replaceOnce(t, replaceOnce(t, src, "range={min=8}", "unique=true"), "range={min=9}", "unique=true"))
		lint(t, root)
	})

	t.Run("optional position", func(t *testing.T) {
		for _, expr := range []string{"(local.kept[*].v)[0]", "local.grouped.s[0]", "flatten(values(local.grouped))[0]"} {
			t.Run(expr, func(t *testing.T) {
				source := replaceOnce(t, base, title, "["+expr+"]")
				writeFile(t, path, source)
				lint(t, root)
				t.Setenv("TF_VAR_pick", "true")
				lint(t, root)
				t.Setenv("TF_VAR_pick", "false")
				lint(t, root, "size.max must be at least min")
			})
		}
	})
	t.Run("groups in lexical order", func(t *testing.T) {
		const expr = "[element(flatten(values(local.grouped)), -1)]"
		source := replaceOnce(t, base, title, expr)
		source = replaceOnce(t, source, `v=local.good, k="s"`, `v=local.good, k="a"`)
		writeFile(t, path, source)
		lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
		writeFile(t, path, replaceOnce(t, source, `v=local.good, k="a"`, `v=local.good, k="z"`))
		lint(t, root)
	})
	t.Run("protection", func(t *testing.T) {
		for _, expr := range []string{"local.kept[*].v", "local.grouped.s", "flatten(values(local.grouped))"} {
			source := replaceOnce(t, base, title, expr)
			writeFile(t, path, replaceOnce(t, source, "v=local.bad", "v=sensitive(local.bad)"))
			lint(t, root)
			writeFile(t, path, replaceOnce(t, source, "v=local.good", "v=sensitive(local.good)"))
			lintSpans(t, root, "main.tf", source, map[string]string{"size.max must be at least min": "2"})
			writeFile(t, path, replaceOnce(t, source, "keep=var.pick", "keep=sensitive(var.pick)"))
			lint(t, root)
		}
		for _, expr := range []string{"local.grouped.s", "flatten(values(local.grouped))"} {
			source := replaceOnce(t, base, title, expr)
			writeFile(t, path, replaceOnce(t, source, "r.k => r.v", "sensitive(r.k) => r.v"))
			lint(t, root)
		}
	})

	t.Run("stored validation strings retain protection", func(t *testing.T) {
		const definitions = `
locals {
  public_rule = jsonencode({size={min=11,max=3},message=var.mark})
  protected_rule = jsonencode({size={min=8,max=2},message=var.secret})
  rows = [{v=local.public_rule,word="visible",noise=var.secret}, {v=local.protected_rule,word="visitor",noise=var.secret}]
  grouped = {for r in local.rows : "s" => r.v... if substr(r.word,0,3)=="vis"}
  lists = [{rules=[local.public_rule,local.protected_rule]}, {rules=[local.protected_rule]}]
  grouped_lists = {for r in local.lists : "s" => r.rules...}
  fields = [{id="other",name="Other",type="Symbol",required=true,localized=false,validations=local.lists[0].rules}]
}
`
		for _, tc := range []struct{ expr, endpoint, minimum string }{
			{"local.grouped.s", "3", "11"},
			{"[local.grouped.s[0]]", "3", "11"},
			{"[local.grouped.s[1]]", "", ""},
			{"local.grouped_lists.s[0]", "3", "11"},
			{"local.grouped_lists.s[1]", "", ""},
			{"[local.grouped_lists.s[1][0]]", "", ""},
			{"[local.protected_rule]", "2", "8"}, // A direct local retains its constructor's public terms.
		} {
			t.Run(tc.expr, func(t *testing.T) {
				src := replaceOnce(t, fixtureSource, title, tc.expr) + definitions
				writeFile(t, path, src)
				if tc.endpoint != "" {
					lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": tc.endpoint})
					src = replaceOnce(t, src, "min="+tc.minimum+",max="+tc.endpoint, "min=1,max="+tc.endpoint)
					writeFile(t, path, src)
				}
				lint(t, root)
			})
		}
		t.Run("whole field object", func(t *testing.T) {
			src := replaceOnce(t, fixtureSource, title, "[]") + definitions
			src = replaceOnce(t, src, "    local.rich_field,", "    [for field in local.fields : field][0],")
			writeFile(t, path, src)
			lintSpans(t, root, "main.tf", src, map[string]string{"size.max must be at least min": "3"})
			writeFile(t, path, replaceOnce(t, src, "min=11,max=3", "min=1,max=3"))
			lint(t, root)
		})
	})

	t.Run("optional row may fail its splat traversal", func(t *testing.T) {
		const expr = "try(local.kept[*].v, [local.good])"
		source := replaceOnce(t, base, title, expr)
		source = replaceOnce(t, source, "v=local.good", "other=local.good")
		writeFile(t, path, source)
		lint(t, root)
		t.Setenv("TF_VAR_mark", "bold")
		t.Setenv("TF_VAR_pick", "true")
		lint(t, root)
		t.Setenv("TF_VAR_pick", "false")
		lint(t, root, "size.max must be at least min")
	})
	t.Run("optional nested mark can protect flattened result", func(t *testing.T) {
		const expr = "flatten(values(local.grouped))"
		source := replaceOnce(t, base, title, expr)
		source = replaceOnce(t, source, "v=local.good", "v=sensitive([local.good])")
		writeFile(t, path, source)
		lint(t, root)
		t.Setenv("TF_VAR_pick", "true")
		lint(t, root)
		t.Setenv("TF_VAR_pick", "false")
		lint(t, root, "size.max must be at least min")
	})

	t.Run("independent sources and repeated local", func(t *testing.T) {
		for _, expr := range []string{"local.kept[*].v", "local.grouped.s", "flatten(values(local.grouped))"} {
			source := replaceOnce(t, base, title, expr)
			source = replaceOnce(t, source, "max=2},message=var.mark})", "max=2},message=var.mark}) # first")
			source = replaceOnce(t, source, `{v=local.bad, k="s", keep=true}]`, `{v=local.bad, k="s", keep=true},{v=local.second, k="s", keep=true},{v=local.bad, k="s", keep=true}]`)
			source += "\nlocals { second = jsonencode({size={min=9,max=3},message=var.mark}) } # second\n"
			writeFile(t, path, source)
			const msg = "size.max must be at least min"
			first, second := useSiteFinding{msg, "2"}, useSiteFinding{msg, "3"}
			checkUseSiteFindings(t, root, "main.tf", source, map[string]useSiteFinding{"first": first, "second": second})
			source = replaceOnce(t, source, "min=8,max=2", "min=1,max=2")
			writeFile(t, path, source)
			checkUseSiteFindings(t, root, "main.tf", source, map[string]useSiteFinding{"second": second})
			writeFile(t, path, replaceOnce(t, source, "min=9,max=3", "min=1,max=3"))
			lint(t, root)
		}
	})
}
