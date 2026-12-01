//go:build integration

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testProviderBinding(t *testing.T) {
	const mistake = "unknown enabledMarks value \"futureMark\""
	checkBound := func(t *testing.T, root, source string) {
		t.Helper()
		main := filepath.Join(root, "main.tf")
		broken := replaceOnce(t, source, `"bold"`, `"futureMark"`)
		writeFile(t, main, broken)
		command(t, root, 0, "terraform", "validate")
		lint(t, root, mistake)
		writeFile(t, main, source)
		lint(t, root)
	}
	for _, source := range []string{`var.provider_source`, `format("%s/%s", "cysp", "contentful")`} {
		t.Run("evaluated source/"+source, func(t *testing.T) {
			root := fixture(t)
			versions := filepath.Join(root, "versions.tf")
			config := replaceOnce(t, readFile(t, versions), `"cysp/contentful"`, source)
			writeFile(t, versions, config+`
variable "provider_source" {
  type    = string
  const   = true
  default = "cysp/contentful"
}
`)
			checkBound(t, root, readFile(t, filepath.Join(root, "main.tf")))
		})
	}
	t.Run("default local name", func(t *testing.T) {
		root := fixture(t)
		versions := filepath.Join(root, "versions.tf")
		writeFile(t, versions, strings.ReplaceAll(readFile(t, versions), "cms", "contentful"))
		source := readFile(t, filepath.Join(root, "main.tf"))
		checkBound(t, root, replaceOnce(t, source, "  provider        = cms.editor\n", ""))
	})
	t.Run("requirements introduced in overrides", func(t *testing.T) {
		root := fixture(t)
		versions := filepath.Join(root, "versions.tf")
		required, provider, ok := strings.Cut(readFile(t, versions), "\n\n")
		if !ok {
			t.Fatal("missing provider configuration in fixture")
		}
		writeFile(t, versions, provider)
		writeFile(t, filepath.Join(root, "a_override.tf"), replaceOnce(t, required, "cysp/contentful", "example/superseded"))
		writeFile(t, filepath.Join(root, "b_override.tf.json"), `{
  "terraform": { "required_providers": { "cms": { "source": "cysp/contentful", "version": "= 0.3.1" } } }
}`)
		writeFile(t, filepath.Join(root, "z_override.tf"), `terraform {
  required_providers {
    terraform = { source = "terraform.io/builtin/terraform" }
  }
}`)
		checkBound(t, root, readFile(t, filepath.Join(root, "main.tf")))
	})
	t.Run("resource bound to another provider", func(t *testing.T) {
		t.Setenv("TF_DATA_DIR", t.TempDir())
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		broken := replaceOnce(t, readFile(t, main), `"bold"`, `"futureMark"`)
		versions := filepath.Join(root, "versions.tf")
		config := replaceOnce(t, readFile(t, versions), "    cms = {", `    contentful = { source = "cysp/contentful" }
    cms = {`)
		writeFile(t, versions, replaceOnce(t, config, `source  = "cysp/contentful"`, `source  = "example/other"`))
		writeFile(t, main, broken)
		lint(t, root)
		writeFile(t, main, replaceOnce(t, broken, "cms.editor", "contentful"))
		writeFile(t, filepath.Join(root, "override.tf"), `resource "contentful_content_type" "article" { provider = cms.editor }`)
		lint(t, root)
	})
}

func testProviderSelection(t *testing.T) {
	t.Setenv("TF_DATA_DIR", t.TempDir())
	root := fixture(t)
	lock := filepath.Join(root, ".terraform.lock.hcl")
	selected := readFile(t, lock)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(root, "main.tf")
	original := readFile(t, main)
	prefix, _, ok := strings.Cut(original, "  fields = [")
	if !ok {
		t.Fatal("missing fields in fixture")
	}
	const array = `{ id = "tags", name = "Tags", localized = false, required = false, type = "Array", items = { type = "Symbol", validations = `
	for _, tc := range []struct {
		name, meta, fields string
		needsSelection     bool
	}{
		{"zero count", "count = 0", "[local.rich_field]", false},
		{"empty for_each", "for_each = {}", "[local.rich_field]", false},
		{"empty fields", "", "[]", false},
		{"unavailable rules", "", `[
			{ id = "title", name = "Title", type = "Symbol", localized = false, required = false },
			merge(local.rich_field, { id = "empty", validations = [] }),
			merge(local.rich_field, { validations = [var.serialized, sensitive("{}")] }),
			` + array + `[var.serialized] } }
		]`, false},
		{"valid field rule", "", `[merge(local.rich_field, { validations = [jsonencode({enabledMarks = ["italic"]})] })]`, true},
		{"malformed item rule", "", "[" + array + `[var.serialized, "{"] } }]`, true},
		{"JSON null", "", `[merge(local.rich_field, { validations = ["null"] })]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(t, main, prefix+tc.meta+"\n  fields = "+tc.fields+"\n}\n")
			if !tc.needsSelection {
				lint(t, root)
				return
			}
			data := command(t, root, 1, "tflint", "--format=json")
			if !strings.Contains(string(data), "missing cysp/contentful provider selection") {
				t.Fatalf("expected a provider setup error: %s", data)
			}
		})
	}

	broken := replaceOnce(t, original, `"italic"`, `"itlaic"`)
	writeFile(t, main, broken)
	versions := filepath.Join(root, "versions.tf")
	writeFile(t, versions, replaceOnce(t, readFile(t, versions), "= 0.3.1", "~> 0.3.0"))
	writeFile(t, lock, `provider "registry.terraform.io/cysp/contentful" { version = "0.3.0" }`)
	lint(t, root)
	invalidFields := prefix + "  fields = tolist([])[0]\n}\n"
	writeFile(t, main, invalidFields)
	lint(t, root)
	writeFile(t, lock, selected)
	writeFile(t, main, broken)
	lint(t, root, `unknown enabledMarks value "itlaic"; did you mean "italic"?`)
	writeFile(t, main, original)
	lint(t, root)
	writeFile(t, main, invalidFields)
	data := command(t, root, 1, "tflint", "--format=json")
	if !strings.Contains(string(data), "Invalid index") {
		t.Fatalf("expected the fields expression error: %s", data)
	}
}
