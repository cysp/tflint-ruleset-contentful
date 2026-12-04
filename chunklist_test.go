//go:build integration

package main

import (
	"path/filepath"
	"testing"
)

func testChunklist(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	const old = `[jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]`
	base := readFile(t, path) + `
variable "pick" { type = bool }
locals {
  bad = jsonencode({size={min=9,max=2},message=var.key})
  good = jsonencode({size={min=1,max=9}})
}
`
	const issue = "size.max must be at least min"
	for _, tc := range []struct {
		name, expression string
		want             bool
	}{
		{"singleton", "chunklist([local.bad],1)[0]", true},
		{"short final chunk", "chunklist([local.good,local.good,local.bad],2)[1]", true},
		{"zero size keeps all", "chunklist([local.good,local.bad],0)[0]", true},
		{"protected sibling", "chunklist([sensitive(local.good),local.bad],2)[0]", true},
		{"different chunk", "chunklist([local.good,local.good,local.bad],2)[0]", false},
		{"protected member", "chunklist([sensitive(local.bad)],1)[0]", false},
		{"protected list", "chunklist(sensitive([local.bad]),1)[0]", false},
		{"protected size", "chunklist([local.bad],sensitive(1))[0]", false},
		{"optional first row", "chunklist(concat(var.pick ? [local.bad] : [],[local.good]),1)[0]", false},
		{"failed size", "try(chunklist([local.bad],-1)[0],[])", false},
		{"empty result", "try(chunklist([],1)[0],[])", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := replaceOnce(t, base, old, tc.expression)
			writeFile(t, path, source)
			command(t, root, 0, "terraform", "validate")
			if tc.want {
				lintSpans(t, root, "main.tf", source, map[string]string{issue: "2"})
				writeFile(t, path, replaceOnce(t, source, "min=9,max=2", "min=1,max=2"))
			}
			lint(t, root)
		})
	}
	t.Run("independent bounds in one chunk", func(t *testing.T) {
		source := replaceOnce(t, base, old, "chunklist([local.bad,local.second,local.bad],3)[0]")
		source = replaceOnce(t, source, "message=var.key})", "message=var.key}) # first") +
			"\nlocals { second = jsonencode({size={min=7,max=3},message=var.key}) } # second\n"
		writeFile(t, path, source)
		first, second := useSiteFinding{issue, "2"}, useSiteFinding{issue, "3"}
		checkUseSiteFindings(t, root, "main.tf", source, map[string]useSiteFinding{"first": first, "second": second})
		source = replaceOnce(t, source, "min=9,max=2", "min=1,max=2")
		writeFile(t, path, source)
		checkUseSiteFindings(t, root, "main.tf", source, map[string]useSiteFinding{"second": second})
		writeFile(t, path, replaceOnce(t, source, "min=7,max=3", "min=1,max=3"))
		lint(t, root)
	})
	t.Run("contextual findings at separate uses", func(t *testing.T) {
		const selection = "chunklist(local.group,1)[0]"
		source := replaceOnce(t, base, old, "concat(\n"+selection+", # first\n"+selection+", # second\n)")
		source += "\nlocals { group = [jsonencode({range={min=9},message=var.key})] }\n"
		writeFile(t, path, source)
		want := useSiteFinding{`range does not apply to Symbol (at "/0")`, selection}
		checkUseSiteFindings(t, root, "main.tf", source, map[string]useSiteFinding{"first": want, "second": want})
		source = replaceOnce(t, source, selection+", # first", "[local.good], # first")
		writeFile(t, path, source)
		checkUseSiteFindings(t, root, "main.tf", source, map[string]useSiteFinding{"second": want})
		writeFile(t, path, replaceOnce(t, source, selection+", # second", "[local.good], # second"))
		lint(t, root)
	})
	t.Run("chunk size depends on a conversion", func(t *testing.T) {
		for _, variable := range []string{"secret", "probe"} {
			source := replaceOnce(t, base, old, "chunklist([local.good,local.bad],can(tobool(var."+variable+")) ? 2 : 1)[0]") +
				"\nvariable \"probe\" {type=string}\n"
			writeFile(t, path, source)
			for _, input := range []string{"true", "invalid"} {
				t.Setenv("TF_VAR_"+variable, input)
				if variable == "probe" && input == "true" {
					lint(t, root, issue)
				} else {
					lint(t, root)
				}
			}
		}
	})
	t.Run("nested lists in an encoded rule position", func(t *testing.T) {
		writeFile(t, path, replaceOnce(t, base, old, "chunklist([local.bad],1)"))
		lint(t, root)
	})
	t.Run("converted list member", func(t *testing.T) {
		const marks = "chunklist([false,var.mark],1)[0]"
		source := replaceOnce(t, base, "validations = local.rules", "validations = [jsonencode({enabledMarks="+marks+"})]")
		writeFile(t, path, source)
		lint(t, root, `unknown enabledMarks value "false"`)
		writeFile(t, path, replaceOnce(t, source, "[false,var.mark]", `["bold",var.mark]`))
		lint(t, root)
	})
}
