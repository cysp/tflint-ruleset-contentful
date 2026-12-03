//go:build integration

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testCollectionSources(t *testing.T, resource func(string, string) string) {
	for _, tc := range []struct{ name, selector string }{
		{"object selector key", `{(each.value) = ["image"]}`},
		{"comprehension selector key", `{for k in [each.value] : k => ["image"]}`},
		{"grouped selector key", `{for k in [each.value] : k => "image"...}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			path := filepath.Join(root, "models.tf")
			const typo = `"linkMimetypGroup"`
			const message = `unknown validation selector "linkMimetypGroup"`
			source := `locals { selectors = {
  a = "linkMimetypGroup" # first
  b = "linkMimetypGroup" # second
} }
` + resource("for_each = local.selectors", `[{
  id="images", name="Images", type="Array", localized=false, required=false
  items={type="Link", link_type="Asset", validations=[jsonencode(`+tc.selector+`)]}
}]`)
			writeFile(t, path, source)
			command(t, root, 0, "terraform", "validate")
			checkUseSiteFindings(t, root, "models.tf", source, map[string]useSiteFinding{
				"first": {message, typo}, "second": {message, typo},
			})
			source = replaceOnce(t, source, typo+" # first", `"linkMimetypeGroup" # first`)
			writeFile(t, path, source)
			checkUseSiteFindings(t, root, "models.tf", source, map[string]useSiteFinding{"second": {message, typo}})
			writeFile(t, path, replaceOnce(t, source, typo, `"linkMimetypeGroup"`))
			lint(t, root)
		})
	}

	const flags = `[{id="title", name="Title", type="Symbol", localized=false, required=false,
		validations=[jsonencode({regexp={pattern="x", flags=each.key}})]}]`
	const flagMessage = "unsupported regexp flag 'x' (supported: i, m, s, u, g)"
	for _, tc := range []struct{ name, keys, meta, fields, first, second string }{
		{"map keys", "{\n ix = true # first\n mx = true # second\n}", "local.keys", flags, "ix", "mx"},
		{"comprehension keys", "{\n ix = true # first\n mx = true # second\n}", "{for k, v in local.keys : k => v}", flags, "ix", "mx"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			path := filepath.Join(root, "models.tf")
			source := "locals { keys = " + tc.keys + " }\n" + resource("for_each = "+tc.meta, tc.fields)
			writeFile(t, path, source)
			command(t, root, 0, "terraform", "validate")
			checkUseSiteFindings(t, root, "models.tf", source, map[string]useSiteFinding{
				"first": {flagMessage, tc.first}, "second": {flagMessage, tc.second},
			})
			source = replaceOnce(t, source, "ix", "i")
			writeFile(t, path, source)
			checkUseSiteFindings(t, root, "models.tf", source, map[string]useSiteFinding{"second": {flagMessage, tc.second}})
			writeFile(t, path, replaceOnce(t, source, "mx", "m"))
			lint(t, root)
		})
	}

	t.Run("unknown merge argument with a declared object type", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		const first = `{enabledMarks=["mergeTypo"]}`
		const forward = "merge(" + first + ", var.extra)"
		source := `variable "extra" { type = object({message=string}) }` +
			resource("", `[merge(local.rich_field, {validations=[jsonencode(`+forward+`)]})]`)
		const message = `unknown enabledMarks value "mergeTypo"`
		checkTypo := func(src string) {
			writeFile(t, path, src)
			lintSpans(t, root, "models.tf", src, map[string]string{message: `"mergeTypo"`})
		}
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		checkTypo(source)
		checkTypo(replaceOnce(t, source, forward, "merge(var.extra, "+first+")"))
		writeFile(t, path, replaceOnce(t, source, "mergeTypo", "bold"))
		lint(t, root)
		writeFile(t, path, replaceOnce(t, source, "var.extra", "sensitive(var.extra)"))
		lint(t, root)
		overlap := replaceOnce(t, source, "message=string", "enabledMarks=list(string)")
		writeFile(t, path, overlap)
		lint(t, root)
		t.Setenv("TF_VAR_extra", "null")
		checkTypo(overlap)
		t.Setenv("TF_VAR_extra", `{enabledMarks=["italic"]}`)
		lint(t, root)
	})

	t.Run("module input supplies an incompatible validation", func(t *testing.T) {
		root := fixture(t)
		child := filepath.Join(root, "child")
		if err := os.Mkdir(child, 0o700); err != nil {
			t.Fatal(err)
		}
		source := `terraform {
  required_providers { cms = { source = "cysp/contentful" } }
}
variable "models" {}
variable "defaults" {}
` + strings.ReplaceAll(resource("for_each = merge(var.defaults, var.models)", `[{id="link",name="Link",type="Link",link_type="Asset",localized=false,required=false,validations=[each.value]}]`), "cms.editor", "cms")
		writeFile(t, filepath.Join(child, "main.tf"), source)
		const models = `{a=jsonencode({linkContentType=["article"]})}`
		caller := `module "model" {
  source = "./child"
  providers = {cms=cms.editor}
  defaults = { a = jsonencode({enabledMarks=["overwrittenMark"]}) }
  models = ` + models + `
}`
		path := filepath.Join(root, "main.tf")
		writeFile(t, path, caller)
		config := filepath.Join(root, ".tflint.hcl")
		writeFile(t, config, readFile(t, config)+"\n"+`config { call_module_type = "local" }`)
		command(t, root, 0, "terraform", "get")
		command(t, root, 0, "terraform", "validate")
		issues := lint(t, root, "linkContentType does not apply to Link to Asset")
		checkSpan(t, issues[0].Range, "main.tf", caller, models)
		writeFile(t, path, replaceOnce(t, caller, `linkContentType=["article"]`, `linkMimetypeGroup=["image"]`))
		lint(t, root)
	})

	t.Run("host computed member of an opaque collection", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		source := resource(`for_each = {for id in ["article"] : id => compact([startswith(id, "art") ? "opaqueTypo" : "italic"])}`, `[merge(local.rich_field, {
			validations=[jsonencode({enabledMarks=[var.mark,each.value[0]]})]
		})]`)
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lint(t, root, `unknown enabledMarks value "opaqueTypo"`)
		writeFile(t, path, replaceOnce(t, source, "opaqueTypo", "italic"))
		lint(t, root)
	})

	t.Run("separate same-space sources", func(t *testing.T) {
		const crn = `"crn:contentful:::content:spaces/example"`
		const message = "resource source for enabled resource-hyperlink must refer to a different space than the content type"
		const model = `[merge(local.rich_field, { validations = [
			jsonencode({enabledNodeTypes=["resource-hyperlink"]}),
			jsonencode({nodes={resource-hyperlink={validations=[],allowedResources=[{
				type="Contentful:Entry", contentTypes=["article"]
				source=SOURCE
			}]}}}),
		]})]`
		def := func(label string) string { return strings.ReplaceAll(model, "SOURCE", crn+" # "+label) }
		source := "locals { models = {\n a=" + def("first") + "\n b=" + def("second") + "\n} }\n" + resource("for_each = local.models", "each.value")
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		checkUseSiteFindings(t, root, "models.tf", source, map[string]useSiteFinding{
			"first": {message, crn}, "second": {message, crn},
		})
		source = replaceOnce(t, source, crn+" # first", `"crn:contentful:::content:spaces/other" # first`)
		writeFile(t, path, source)
		checkUseSiteFindings(t, root, "models.tf", source, map[string]useSiteFinding{"second": {message, crn}})
		writeFile(t, path, replaceOnce(t, source, crn, `"crn:contentful:::content:spaces/other"`))
		lint(t, root)
	})
}
