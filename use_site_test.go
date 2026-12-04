//go:build integration

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testValidationUseSites(t *testing.T) {
	root := fixture(t)
	link := func(id, target, rules, comment string) string {
		return fmt.Sprintf(`{
  id = %q, name = %q, type = "Link", link_type = %q, localized = false, required = false
  validations = %s # %s
}`, id, id, target, rules, comment)
	}
	resource := func(name, fields string) string {
		return fmt.Sprintf(`
resource "contentful_content_type" %q {
  provider = cms.editor
  space_id = "example"
  environment_id = "master"
  content_type_id = %q
  name = %q
  description = "Shared link filters"
  display_field = "shared"
  fields = [%s]
}
`, name, name, name, fields)
	}
	source := `locals {
  entry_restriction = { linkContentType = ["article"] }
  entry_filter = jsonencode(local.entry_restriction)
  filters = [local.entry_filter]
  shared_asset = ` + link("shared", "Asset", "[local.entry_filter]", "shared field") + "\n}\n"
	source += resource("first", strings.Join([]string{
		"local.shared_asset",
		link("image", "Asset", "[local.entry_filter]", "first placement"),
		link("article", "Entry", "[local.entry_filter]", "compatible placement"),
	}, ",\n"))
	source += resource("second", `local.shared_asset, {
  id = "videos", name = "Videos", type = "Array", localized = false, required = false
  items = {
    type = "Link", link_type = "Asset"
    validations = local.filters # second placement
  }
}, {
  id = "rich", name = "Rich", type = "RichText", localized = false, required = false
  validations = [jsonencode({ nodes = {
    entry-hyperlink = [local.entry_restriction]
    asset-hyperlink = [local.entry_restriction] # node placement
  } })]
}`)

	path := filepath.Join(root, "use.tf")
	writeFile(t, path, source)
	command(t, root, 0, "terraform", "validate")
	const mismatch = "linkContentType does not apply to Link to Asset"
	const nodeMismatch = "linkContentType does not apply to the asset-hyperlink node"
	checkUseSiteFindings(t, root, "use.tf", source, map[string]useSiteFinding{
		"first placement":  {mismatch, "local.entry_filter"},
		"shared field":     {mismatch, "local.entry_filter"},
		"second placement": {mismatch + ` (at "/0")`, "local.filters"},
		"node placement":   {nodeMismatch, "local.entry_restriction"},
	})
	corrected := strings.ReplaceAll(source, `link_type = "Asset"`, `link_type = "Entry"`)
	writeFile(t, path, replaceOnce(t, corrected, "asset-hyperlink = [local.entry_restriction]", "asset-hyperlink = [{ size = { max = 1 } }]"))
	lint(t, root)
}

type useSiteFinding struct{ message, span string }

func checkUseSiteFindings(t *testing.T, root, file, source string, want map[string]useSiteFinding) {
	t.Helper()
	lines := strings.Split(source, "\n")
	for _, issue := range domainIssues(t, root, len(want)) {
		r := issue.Range
		if r.Start.Line < 1 || r.Start.Line > len(lines) {
			t.Fatal(issue)
		}
		_, placement, _ := strings.Cut(lines[r.Start.Line-1], "# ")
		expected, ok := want[placement]
		if !ok || issue.Message != expected.message {
			t.Fatalf("unexpected finding at %q: %+v", placement, issue)
		}
		checkSpan(t, r, file, source, expected.span)
		delete(want, placement)
	}
	if len(want) > 0 {
		t.Errorf("missing findings: %v", want)
	}
}

func testBoundAndSourceUseSites(t *testing.T) {
	t.Run("selected instance endpoint", testSelectedInstanceEndpoint)
	root := fixture(t)
	path := filepath.Join(root, "main.tf")
	source := replaceOnce(t, readFile(t, path), "validations = local.rules", `validations = [
   jsonencode({ size = local.bounds }),
   jsonencode({ size = local.bounds }),
   jsonencode({ size = { min = 6, max = local.cap } }), # independent bound
   jsonencode({ size = { min = local.floor, max = 2 } }), # local minimum
   jsonencode({ size = { min = local.floor, max = local.cap } }),
   jsonencode({ nodes = {
     resource-hyperlink = { validations = [], allowedResources = local.sources }
     embedded-resource-inline = { validations = [], allowedResources = local.sources }
   } })
 ]`) + `
locals {
 cap = 5
 floor = 3
 bounds = { min = 10, max = local.cap } # shared bounds
 entry = { type = "Contentful:Entry", source = "crn:contentful:::content:spaces/other", contentTypes = ["story"] }
 sources = [
   local.entry,
   local.entry, # repeated descriptor
   {
     type = "Contentful:Entry", contentTypes = ["story"]
     source = local.entry.source # repeated source
   }
 ]
}
`
	writeFile(t, path, source)
	command(t, root, 0, "terraform", "validate")
	const bounds = "size.max must be at least min"
	const duplicate = "duplicate resource source in allowedResources"
	checkUseSiteFindings(t, root, "main.tf", source, map[string]useSiteFinding{
		"shared bounds":       {bounds, "local.cap"},
		"independent bound":   {bounds, "local.cap"},
		"local minimum":       {bounds, "2"},
		"repeated descriptor": {duplicate + ` (at "/source")`, "local.entry"},
		"repeated source":     {duplicate, "local.entry.source"},
	})
	corrected := replaceOnce(t, source, "min = 10", "min = 4")
	corrected = replaceOnce(t, corrected, "min = 6", "min = 5")
	corrected = replaceOnce(t, corrected, "local.floor, max = 2", "local.floor, max = 3")
	corrected = replaceOnce(t, corrected, "   local.entry, # repeated descriptor\n", "")
	corrected = replaceOnce(t, corrected, "source = local.entry.source", `source = "crn:contentful:::content:spaces/another"`)
	writeFile(t, path, corrected)
	lint(t, root)
}

func testSelectedInstanceEndpoint(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "override.tf")
	const source = `resource "contentful_content_type" "article" {
  for_each = { article = { min = 80, max = 8 } } # shared bounds
  fields = [{
    id="title", name="Title", type="Symbol", required=true, localized=false
    validations = [
      jsonencode({size=each.value}),
      jsonencode({size=each.value}),
      jsonencode(
        var.mark == "bold"
        ? {size={min=9,max=each.value.max}}  # bold
        : {size={min=12,max=each.value.max}} # italic
      )
    ]
  }]
}`
	writeFile(t, path, source)
	command(t, root, 0, "terraform", "validate")
	const issue = "size.max must be at least min"
	shared := useSiteFinding{issue, "8"}
	selected := useSiteFinding{issue + " (source override.tf:2:44)", "each.value.max"}
	for _, tc := range []struct{ mark, minimum string }{{"bold", "min=9"}, {"italic", "min=12"}} {
		t.Run(tc.mark, func(t *testing.T) {
			t.Setenv("TF_VAR_mark", tc.mark)
			writeFile(t, path, source)
			checkUseSiteFindings(t, root, "override.tf", source, map[string]useSiteFinding{
				"shared bounds": shared, tc.mark: selected,
			})
			fixed := replaceOnce(t, source, tc.minimum, "min=1")
			writeFile(t, path, fixed)
			checkUseSiteFindings(t, root, "override.tf", fixed, map[string]useSiteFinding{"shared bounds": shared})
			// Preserve the column of the producer while repairing the shared bounds.
			fixedShared := replaceOnce(t, source, "min = 80", "min =  8")
			writeFile(t, path, fixedShared)
			checkUseSiteFindings(t, root, "override.tf", fixedShared, map[string]useSiteFinding{tc.mark: selected})
			writeFile(t, path, replaceOnce(t, fixed, "min = 80", "min = 8"))
			lint(t, root)
		})
	}
}

func testModuleValidationLists(t *testing.T) {
	root := fixture(t)
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(child, "main.tf"), `
terraform {
  required_providers { cms = { source = "cysp/contentful" } }
}
variable "base" { type = list(string) }
variable "extra" { type = list(string) }
resource "contentful_content_type" "article" {
  provider = cms
  content_type_id = "article"
  space_id = "example"
  environment_id = "master"
  name = "Article"
  description = "Model"
  display_field = "body"
  fields = [{
    id = "body", name = "Body", type = "RichText", localized = false, required = false
    validations = concat(var.base, var.extra)
  }]
}
`)
	const base = `[jsonencode({ enabledMarks = ["itlaic"] })]`
	caller := `variable "unknown" { type = string }
module "model" {
  source = "./child"
  providers = { cms = cms.editor }
  base = ` + base + `
  extra = []
}
`
	path := filepath.Join(root, "main.tf")
	writeFile(t, path, caller)
	config := filepath.Join(root, ".tflint.hcl")
	writeFile(t, config, readFile(t, config)+`config { call_module_type = "local" }`)
	command(t, root, 0, "terraform", "get")
	command(t, root, 0, "terraform", "validate")
	issues := lint(t, root, `unknown enabledMarks value "itlaic"`)
	checkSpan(t, issues[0].Range, "main.tf", caller, base)

	const extra = `[var.unknown, sensitive(jsonencode({ enabledMarks = ["redacted-control"] })), jsonencode({ enabledMarks = ["futureMark"] })]`
	caller = replaceOnce(t, caller, "itlaic", "italic")
	caller = replaceOnce(t, caller, "extra = []", "extra = "+extra)
	writeFile(t, path, caller)
	issues = lint(t, root, `unknown enabledMarks value "futureMark" (at "/2/enabledMarks/0")`)
	checkSpan(t, issues[0].Range, "main.tf", caller, extra)
	// An unknown-length base changes output indexes, but the error is
	// still the third member of the caller's extra argument.
	optionalBase := replaceOnce(t, caller, strings.Replace(base, "itlaic", "italic", 1), `var.unknown == "on" ? [] : [jsonencode({unique=true})]`)
	writeFile(t, path, optionalBase)
	issues = lint(t, root, `unknown enabledMarks value "futureMark" (at "/2/enabledMarks/0")`)
	checkSpan(t, issues[0].Range, "main.tf", optionalBase, extra)
	writeFile(t, path, replaceOnce(t, caller, "futureMark", "italic"))
	lint(t, root)

	// concat propagates a whole-list mark to its result, even for an empty list.
	writeFile(t, path, replaceOnce(t, caller, strings.Replace(base, "itlaic", "italic", 1), "sensitive([])"))
	lint(t, root)
}
