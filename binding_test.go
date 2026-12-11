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
		lintSpans(t, root, "main.tf", broken, map[string]string{mistake: `"futureMark"`})
		writeFile(t, main, source)
		lint(t, root)
	}
	for _, source := range []string{`var.provider_source`, `format("%s/%s", "cysp", "contentful")`} {
		t.Run("evaluated source/"+source, func(t *testing.T) {
			root := fixture(t)
			// Keep TFLint's default bundled Terraform rules enabled for these sources.
			writeFile(t, filepath.Join(root, ".tflint.hcl"), `plugin "contentful" { enabled = true }`)
			versions := filepath.Join(root, "versions.tf")
			config := replaceOnce(t, readFile(t, versions), `"cysp/contentful"`, source)
			if source == `var.provider_source` {
				config += `
variable "provider_source" {
  type    = string
  const   = true
  default = "cysp/contentful"
}
`
			}
			writeFile(t, versions, config+`terraform { required_version = ">= 1.17" }`)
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
	t.Run("quoted provider traversal", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "main.tf")
		control := replaceOnce(t, readFile(t, path), "provider        = cms.editor", `provider        = " cms . editor "`)
		src := replaceOnce(t, control, `"bold"`, `"futureMark"`)
		src = replaceOnce(t, src, `\"message\"`, `\"image/png\"`)
		writeFile(t, path, src)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "main.tf", src, map[string]string{
			mistake: `"futureMark"`,
			`unknown linkMimetypeGroup value "image/png" (at "/linkMimetypeGroup/0")`: `"{\"linkMimetypeGroup\":[\"image/png\"]}"`,
		})
		writeFile(t, path, control)
		lint(t, root)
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
	t.Run("invalid fields expression", func(t *testing.T) {
		root := fixture(t)
		override := filepath.Join(root, "override.tf")
		source := `resource "contentful_content_type" "article" { fields = tolist([])[0] }`
		writeFile(t, override, source)
		data := command(t, root, 1, "tflint", "--format=json")
		if !strings.Contains(string(data), "Invalid index") {
			t.Fatalf("expected the fields expression error: %s", data)
		}
		writeFile(t, override, replaceOnce(t, source, "tolist([])[0]", "[]"))
		lint(t, root)
	})
}

func testProviderVersions(t *testing.T) {
	t.Setenv("TF_DATA_DIR", t.TempDir())
	for _, tc := range []struct{ name, version string }{
		{"older release", "0.3.0"},
		{"future release", "9.0.0"},
		{"no version constraint or lock file", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			versions := filepath.Join(root, "versions.tf")
			lock := filepath.Join(root, ".terraform.lock.hcl")
			if tc.version == "" {
				writeFile(t, versions, replaceOnce(t, readFile(t, versions), "      version = \"= 0.3.1\"\n", ""))
				if err := os.Remove(lock); err != nil {
					t.Fatal(err)
				}
			} else {
				writeFile(t, versions, replaceOnce(t, readFile(t, versions), "= 0.3.1", "= "+tc.version))
				writeFile(t, lock, `provider "registry.terraform.io/cysp/contentful" { version = "`+tc.version+`" }`)
			}

			main := filepath.Join(root, "main.tf")
			original := readFile(t, main)
			source := replaceOnce(t, original, `"bold"`, `"futureMark"`)
			source = replaceOnce(t, source, `\"message\"`, `\"image/png\"`)
			writeFile(t, main, source)
			lint(t, root, `unknown enabledMarks value "futureMark"`, `unknown linkMimetypeGroup value "image/png"`)
			writeFile(t, main, original)
			lint(t, root)
		})
	}
}
