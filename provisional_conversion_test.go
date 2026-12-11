//go:build integration

package main

import (
	"path/filepath"
	"testing"
)

func testProvisionalCollectionTypes(t *testing.T) {
	const declarations = `
variable "note" { type = string }
locals { pattern = tolist([1, jsondecode(var.note)])[0] }
`
	for _, tc := range []struct{ name, rule, binding, kind string }{
		{"list", `jsonencode({regexp={pattern=local.pattern}})`, "2", "number"},
		{"map", `jsonencode({regexp={pattern=tomap({selected=true,other=jsondecode(var.note)}).selected}})`, "false", "boolean"},
		{"nested object", `jsonencode({regexp={pattern=tolist([{p=1},{p=jsondecode(var.note)}])[0].p}})`, "2", "number"},
		{"nested tuple", `jsonencode({regexp={pattern=tolist([[1],[jsondecode(var.note)]])[0][0]}})`, "2", "number"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			main := filepath.Join(root, "main.tf")
			original := readFile(t, main) + declarations
			const originalRule = `jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })`
			writeFile(t, main, replaceOnce(t, original, originalRule, tc.rule))
			lint(t, root)
			vars := filepath.Join(root, "terraform.tfvars")
			writeFile(t, vars, `note = "`+tc.binding+`"`)
			lint(t, root, "regexp.pattern must be string (got "+tc.kind+")")
			writeFile(t, vars, `note = "\"abc\""`)
			lint(t, root)
		})
	}
	for _, pattern := range []string{
		`length(tolist([1,jsondecode(var.note)]))`,
		`try(length(tolist([1,jsondecode(var.note)])),2)`,
		`tolist([{p=1,q=2},{p=jsondecode(var.note),q=3}])[0].q`,
		`jsondecode(base64decode(base64encode(jsonencode({p=2, other=local.pattern})))).p`,
	} {
		t.Run(pattern, func(t *testing.T) {
			root := fixture(t)
			main := filepath.Join(root, "main.tf")
			src := readFile(t, main) + declarations
			writeFile(t, main, replaceOnce(t, src, `"^abc$"`, pattern))
			lint(t, root, "regexp.pattern must be string (got number)")
			writeFile(t, main, src)
			lint(t, root)
		})
	}
	t.Run("bound JSON null", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		source := replaceOnce(t, readFile(t, main)+declarations, `"^abc$"`, "local.pattern")
		writeFile(t, main, source)
		writeFile(t, filepath.Join(root, "terraform.tfvars"), `note = "null"`)
		lint(t, root, "regexp.pattern must be string (got number)")
		writeFile(t, main, replaceOnce(t, source, "pattern = local.pattern", "pattern = tostring(local.pattern)"))
		lint(t, root)
	})
	t.Run("independent sibling", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		source := replaceOnce(t, readFile(t, main)+declarations, `pattern = "^abc$", flags = "sumi"`, `pattern = local.pattern, flags = "q"`)
		writeFile(t, main, source)
		lintSpans(t, root, "main.tf", source, map[string]string{"unsupported regexp flag 'q' (supported: i, m, s, u, g)": `"q"`})
		writeFile(t, main, replaceOnce(t, source, `flags = "q"`, `flags = "i"`))
		lint(t, root)
	})
}
