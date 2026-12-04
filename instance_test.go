//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testManagedResourceInputs(t *testing.T) {
	root := fixture(t)
	main := filepath.Join(root, "main.tf")
	article := replaceOnce(t, readFile(t, main), "size = { min = 1 }", "size = terraform_data.settings.input.bounds")
	const preview = `locals {
  settings = { enabled = false, bounds = { min = 500, max = 100 } }
}
resource "terraform_data" "settings" {
  input = local.settings
  lifecycle { ignore_changes = [input] }
}
resource "contentful_content_type" "preview" {
  provider        = cms.editor
  count           = terraform_data.settings.input.enabled ? 1 : 0
  space_id        = "example"
  environment_id  = "master"
  content_type_id = "preview"
  name            = "Preview"
  description     = ""
  display_field   = "body"
  fields = [merge(local.rich_field, {
    validations = [jsonencode({enabledMarks = ["previewMark"]})]
  })]
}
`
	check := func(articleSource, previewSource string, want map[string]string) {
		t.Helper()
		writeFile(t, main, articleSource)
		writeFile(t, filepath.Join(root, "preview.tf"), previewSource)
		lintSpans(t, root, "preview.tf", previewSource, want)
	}

	const boundsError = "size.max must be at least min"
	const markError = `unknown enabledMarks value "previewMark"`
	localBounds := replaceOnce(t, article, "terraform_data.settings.input.bounds", "local.settings.bounds")
	localCount := replaceOnce(t, preview, "terraform_data.settings.input.enabled", "local.settings.enabled")

	check(article, preview, map[string]string{markError: `"previewMark"`})
	command(t, root, 0, "terraform", "validate")
	check(localBounds, preview, map[string]string{boundsError: "100", markError: `"previewMark"`})
	check(article, localCount, nil)
	check(localBounds, localCount, map[string]string{boundsError: "100"})
	check(localBounds, replaceOnce(t, localCount, "max = 100", "max = 500"), nil)
}

func testScopedFileDecisions(t *testing.T) {
	const base = `variable "file_note" { type = string }
locals {
  bad_file_rule = jsonencode({size={min=18,max=7}, message=var.file_note})
  good_file_rule = jsonencode({size={min=1,max=7}})
}
resource "contentful_content_type" "guard" {
  provider = cms.editor
  for_each = { article = "guard.txt" }
  space_id = "example"
  environment_id = "master"
  content_type_id = "probe"
  name = "Probe"
  description = ""
  display_field = "title"
  fields = [{ id="title", name="Title", type="Symbol", required=false, localized=false, validations=CHOICES }]
}`
	const guard = "try(length([file(each.value)]) == 1, false)"
	const boundsError = "size.max must be at least min"
	for _, tc := range []struct{ name, expression string }{
		{"scalar", "[" + guard + " ? local.bad_file_rule : local.good_file_rule]"},
		{"list", guard + " ? tolist([local.bad_file_rule]) : tolist([])"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			source := replaceOnce(t, base, "CHOICES", tc.expression)
			path := filepath.Join(root, "guard.tf")
			writeFile(t, path, source)
			command(t, root, 0, "terraform", "validate")
			lint(t, root)
			file := filepath.Join(root, "guard.txt")
			writeFile(t, file, "public")
			lintSpans(t, root, "guard.tf", source, map[string]string{boundsError: "7"})
			writeFile(t, file, string([]byte{0xff}))
			lint(t, root)
			writeFile(t, file, "public")
			writeFile(t, path, replaceOnce(t, source, "min=18", "min=1"))
			lint(t, root)
		})
	}
	t.Run("preserve shared and protected sources", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "guard.tf")
		file := filepath.Join(root, "guard.txt")
		// A scoped member can be unknown to the local reader while the host
		// knows it. The two uses still have a single authored repair site.
		writeFile(t, file, "public")
		source := replaceOnce(t, base, "CHOICES", guard+
			" ? tolist([local.bad_file_rule, local.bad_file_rule, jsonencode({size={min=1,max=7},message=file(each.value)})]) : tolist([])")
		source = replaceOnce(t, source, "message=var.file_note", `message="fixed"`)
		writeFile(t, path, source)
		lintSpans(t, root, "guard.tf", source, map[string]string{boundsError: "7"})
		writeFile(t, path, replaceOnce(t, source, "min=18", "min=1"))
		lint(t, root)

		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		source = replaceOnce(t, base, "CHOICES", "["+guard+` ? file("unreachable.txt") : sensitive(local.good_file_rule)]`)
		writeFile(t, path, source)
		lint(t, root)
	})
}

func testInstanceExpressions(t *testing.T) {
	t.Run("scoped file decisions", testScopedFileDecisions)
	t.Run("managed resource inputs", testManagedResourceInputs)
	t.Run("module input supplies repeated fields", testRepeatedModuleInput)
	resource := func(meta, fields string) string {
		return `
resource "contentful_content_type" "models" {
  provider        = cms.editor
  ` + meta + `
  space_id        = "example"
  environment_id  = "master"
  content_type_id = "article"
  name            = "Article"
  description     = "Model"
  display_field   = "body"
  fields          = ` + fields + `
}
`
	}
	t.Run("length of a collection containing a sensitive member", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "models.tf"), resource(`for_each = {article = true}`, "[]"))
		path := filepath.Join(root, "override.tf")
		source := `resource "contentful_content_type" "models" {
  fields = [{id="body", name="Body", type="Symbol", localized=false, required=false, validations=[
    jsonencode({regexp = {pattern = "x", flags = length([sensitive(each.value)]) == 1 ? "ix" : "i"}}),
    jsonencode({regexp = {pattern = "x", flags = length(sensitive([each.value])) == 1 ? "iz" : "i"}}),
  ]}]
}`
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "override.tf", source, map[string]string{
			"unsupported regexp flag 'x' (supported: i, m, s, u, g)": `"ix"`,
		})
		writeFile(t, path, replaceOnce(t, source, `"ix"`, `"im"`))
		lint(t, root)
	})

	t.Run("collection conversions preserve protection of individual members", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "models.tf"), resource(`for_each = {article = "redacted-control"}`, "[]"))
		path := filepath.Join(root, "override.tf")
		const source = `resource "contentful_content_type" "models" {
  fields = [merge(local.rich_field, {validations = [jsonencode({enabledMarks = [
    tolist([sensitive(each.value), "listTypo"])[1],
    tomap({secret = sensitive(each.value), public = "mapTypo"}).public,
    tolist([sensitive(each.value), "bold"])[0],
    tomap({secret = sensitive(each.value), public = "bold"}).secret,
    tolist(toset([sensitive(each.value), "setTypo"]))[0],
  ]})]})]
}`
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "override.tf", source, map[string]string{
			`unknown enabledMarks value "listTypo"`: `"listTypo"`,
			`unknown enabledMarks value "mapTypo"`:  `"mapTypo"`,
		})
		fixed := replaceOnce(t, source, "listTypo", "italic")
		writeFile(t, path, replaceOnce(t, fixed, "mapTypo", "bold"))
		lint(t, root)
	})

	t.Run("expanded constructor arguments", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		source := resource(`for_each = {article = "bold"}`, `[merge([local.rich_field, {
    validations = concat([
      [jsonencode([{enabledMarks=[each.value, var.mark, "expandedMark"]}]...)],
      [],
    ]...)
  }]...)]`)
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "models.tf", source, map[string]string{
			`unknown enabledMarks value "expandedMark"`: `"expandedMark"`,
		})
		writeFile(t, path, replaceOnce(t, source, "expandedMark", "bold"))
		lint(t, root)
	})

	t.Run("authored collection sources", func(t *testing.T) { testCollectionSources(t, resource) })
	t.Run("host values in module comprehensions", func(t *testing.T) {
		const lookup = `lookup({body = "lookupTypo"}, key, "bold")`
		const field = `{
    id = key, name = "Body", type = "RichText", localized = false, required = false,
    validations = [
      jsonencode({enabledMarks = [` + lookup + `]}),
      jsonencode({enabledMarks = [lookup({body = var.secret}, key, "bold")]}),
      var.serialized,
    ]
  }`
		const localModels = `locals { models = {for key in ["body"] : key => [` + field + `]} }`
		for _, tc := range []struct{ name, locals, repetition, fields string }{
			{"singleton", "", "", `[for key in ["body"] : ` + field + `]`},
			{"selected local", localModels, "", "local.models.body"},
			{"selected local in repeated resource", localModels, `for_each = toset(["body"])`, "local.models[each.key]"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				root := fixture(t)
				path := filepath.Join(root, "models.tf")
				source := tc.locals + resource(tc.repetition, tc.fields)
				writeFile(t, path, source)
				command(t, root, 0, "terraform", "validate")
				lintSpans(t, root, "models.tf", source, map[string]string{
					`unknown enabledMarks value "lookupTypo"`: lookup,
				})
				writeFile(t, path, replaceOnce(t, source, "lookupTypo", "bold"))
				lint(t, root)
			})
		}
	})
	t.Run("caller supplies a computed comprehension value", func(t *testing.T) {
		root := fixture(t)
		child := filepath.Join(root, "child")
		if err := os.Mkdir(child, 0o700); err != nil {
			t.Fatal(err)
		}
		const inputs = `terraform {
  required_providers { cms = {source = "cysp/contentful"} }
}
variable "marks" { type = map(string) }
variable "other" { type = map(string) }
variable "title" { type = string }
locals {
  mark_input = var.marks
  labels = local.mark_input
}
`
		const fields = `[for key in ["body"] : {
    id = key, name = var.title, type = "RichText", required = false, localized = false,
    validations = [jsonencode({enabledMarks = [
      key == "body" ? lookup(local.labels, key, "bold") : lookup(var.other, key, "bold")
    ]})]
  }]`
		childPath := filepath.Join(child, "main.tf")
		childSource := inputs + replaceOnce(t, resource("", fields), "cms.editor", "cms")
		writeFile(t, childPath, childSource)
		const marks = `{body = "callerTypo"}`
		const caller = `module "model" {
  source = "./child"
  providers = {cms = cms.editor}
  marks = ` + marks + `
  other = {body = "unselectedTypo"}
  title = "Body"
}`
		path := filepath.Join(root, "main.tf")
		writeFile(t, path, caller)
		config := filepath.Join(root, ".tflint.hcl")
		writeFile(t, config, readFile(t, config)+"\n"+`config { call_module_type = "local" }`)
		command(t, root, 0, "terraform", "get")
		command(t, root, 0, "terraform", "validate")
		t.Run("selected alias", func(t *testing.T) {
			issues := lint(t, root, `unknown enabledMarks value "callerTypo"`)
			checkSpan(t, issues[0].Range, "main.tf", caller, marks)
			writeFile(t, path, replaceOnce(t, caller, "callerTypo", "italic"))
			lint(t, root)
		})
		t.Run("two contributing inputs", func(t *testing.T) {
			const choice = `key == "body" ? lookup(local.labels, key, "bold") : lookup(var.other, key, "bold")`
			writeFile(t, childPath, replaceOnce(t, childSource, choice, `format("%s%s", var.marks[key], var.other[key])`))
			const prefix = `{body = "ital"}`
			const suffix = `{body = "yc"}`
			source := replaceOnce(t, replaceOnce(t, caller, marks, prefix), `{body = "unselectedTypo"}`, suffix)
			writeFile(t, path, source)
			command(t, root, 0, "terraform", "validate")
			const mistake = `unknown enabledMarks value "italyc"`
			issues := lint(t, root, mistake, mistake)
			checkSpan(t, issues[0].Range, "main.tf", source, prefix)
			checkSpan(t, issues[1].Range, "main.tf", source, suffix)
			writeFile(t, path, replaceOnce(t, source, suffix, `{body = "ic"}`))
			lint(t, root)
		})
	})
	t.Run("invalid index in effective instance", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		const pick = "local.lists[each.value]"
		source := `locals { lists = [[local.rich_field]] }` + resource(`for_each = {article = 1}`, pick)
		for _, tc := range []struct{ key, detail string }{
			{"1", "greater than or equal to the length of the collection"},
			{"null", "null value as an indexing key"},
		} {
			writeFile(t, path, replaceOnce(t, source, "article = 1", "article = "+tc.key))
			result := command(t, root, 1, "tflint", "--format=json")
			var report struct {
				Issues []cliIssue
				Errors []struct{ Message string }
			}
			if err := json.Unmarshal(result, &report); err != nil {
				t.Fatal(err)
			}
			// TFLint embeds the range of [each.value] in the rule error message.
			const at = "models.tf:11,32-44: Invalid index"
			if len(report.Issues) != 0 || len(report.Errors) != 1 ||
				!strings.Contains(report.Errors[0].Message, at) || !strings.Contains(report.Errors[0].Message, tc.detail) {
				t.Fatalf("expected one %q error at %s: %s", tc.detail, at, result)
			}
		}
		writeFile(t, path, replaceOnce(t, source, pick, "try("+pick+", [local.rich_field])"))
		lint(t, root)
		writeFile(t, path, replaceOnce(t, source, "article = 1", "article = 0"))
		lint(t, root)
	})

	t.Run("file template requires all referenced variables", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "models.tf"), resource(`for_each = {article = "ix"}`, "[]"))
		writeFile(t, filepath.Join(root, "flags.tftpl"), "${try(optional, fallback)}")
		path := filepath.Join(root, "override.tf")
		const call = `templatefile("${path.module}/flags.tftpl", {fallback=each.value})`
		source := `resource "contentful_content_type" "models" {
  fields = [{id="body", name="Body", type="Symbol", localized=false, required=false, validations=[
    jsonencode({regexp={pattern="x", flags=try(` + call + `, "i")}}),
    jsonencode({regexp={pattern="x", flags=can(` + call + `) ? "iy" : "i"}}),
  ]}]
}`
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lint(t, root)
		writeFile(t, path, strings.ReplaceAll(source, "{fallback=each.value}", "{fallback=each.value, optional=each.value}"))
		lint(t, root, "unsupported regexp flag 'x'", "unsupported regexp flag 'y'")
	})

	t.Run("invalid template results are caught by try", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "models.tf"), resource(`for_each = {article = "i"}`, "[]"))
		tmpl := filepath.Join(root, "flags.tftpl")
		source := `resource "contentful_content_type" "models" {
  fields = [{id="body", name="Body", type="Symbol", localized=false, required=false, validations=[
    jsonencode({regexp={pattern="x", flags=try(templatefile("${path.module}/flags.tftpl", {flag=each.value}), "ix")}})
  ]}]
}`
		writeFile(t, filepath.Join(root, "override.tf"), source)
		for _, template := range []string{`${null}`, `${templatefile("nested.tftpl", {})}`} {
			writeFile(t, tmpl, template)
			lint(t, root, "unsupported regexp flag 'x'")
		}
		writeFile(t, tmpl, `${flag}`)
		lint(t, root)
	})

	t.Run("merged models", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		source := `locals {
  first = { fields = [merge(local.rich_field, {
    validations = [jsonencode({ enabledMarks = [var.mark, "futureMark"] })] # first definition
  })] }
  second = { fields = [merge(local.rich_field, {
    validations = [jsonencode({ enabledMarks = ["futureMark"] })] # second definition
  })] }
  private = { fields = sensitive([merge(local.rich_field, {
    validations = [jsonencode({ enabledMarks = ["redacted-control-private"] })]
  })]) }
  superseded = { fields = [merge(local.rich_field, {
    validations = [jsonencode({ enabledMarks = ["overwrittenMark"] })]
  })] }
  models = merge(
    { draft = local.superseded, first = local.first },
    { draft = local.second, shared = local.first, private = local.private },
  )
}
` + resource("for_each = local.models", "each.value.fields")
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		const message = `unknown enabledMarks value "futureMark"`
		checkUseSiteFindings(t, root, "models.tf", source, map[string]useSiteFinding{
			"first definition":  {message, `"futureMark"`},
			"second definition": {message, `"futureMark"`},
		})
		source = replaceOnce(t, source, `var.mark, "futureMark"`, `var.mark, "italic"`)
		writeFile(t, path, source)
		checkUseSiteFindings(t, root, "models.tf", source, map[string]useSiteFinding{
			"second definition": {message, `"futureMark"`},
		})
		writeFile(t, path, replaceOnce(t, source, `"futureMark"`, `"bold"`))
		lint(t, root)
	})
	t.Run("item link target", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		source := resource(`for_each = { author = "Entry", photo = "Asset" }`, `[{
    id = "body", name = "Body", type = "Array", localized = false, required = false
    items = {
      type        = "Link"
      link_type   = each.value
      validations = [jsonencode({ linkContentType = ["article"] })]
    }
  }]`)
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "models.tf", source, map[string]string{
			"linkContentType does not apply to Link to Asset": "linkContentType",
		})
		writeFile(t, path, replaceOnce(t, source, `photo = "Asset"`, `photo = "Entry"`))
		lint(t, root)
	})
	t.Run("count index", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		source := `locals {
  marks = ["italic", "countedMark", "unusedMark"]
}
` + resource("count = 2", `[{
    id = "body", name = "Body", type = "RichText", localized = false, required = false
    validations = [jsonencode({ enabledMarks = [local.marks[count.index]] })]
  }]`)
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "models.tf", source, map[string]string{
			`unknown enabledMarks value "countedMark"`: `"countedMark"`,
		})
		writeFile(t, path, replaceOnce(t, source, `"countedMark"`, `"bold"`))
		lint(t, root)
	})
	t.Run("effective for_each override", func(t *testing.T) {
		root := fixture(t)
		source := `locals {
  marks = { original = "primaryMark", replacement = "overrideMark" }
}
` + resource(`for_each = toset(["original"])`, `[{
    id = "body", name = "Body", type = "RichText", localized = false, required = false
    validations = [jsonencode({ enabledMarks = [local.marks[each.key]] })]
  }]`)
		writeFile(t, filepath.Join(root, "models.tf"), source)
		overridePath := filepath.Join(root, "override.tf")
		override := `resource "contentful_content_type" "models" { for_each = toset(["replacement"]) }`
		writeFile(t, overridePath, override)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "models.tf", source, map[string]string{
			`unknown enabledMarks value "overrideMark"`: `"overrideMark"`,
		})
		writeFile(t, overridePath, replaceOnce(t, override, `["replacement"]`, `[]`))
		lint(t, root)
	})
	t.Run("projected for_each and partial validation strings", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		source := `locals {
  marks = {
    article = "comprehensionMark" # article value
    author  = "comprehensionMark" # author value
  }
  models = { for id, mark in local.marks : id => [
    merge(local.rich_field, { validations = concat([jsonencode({ enabledMarks = [var.mark, mark] })], []) })
  ] }
}
` + resource("for_each = local.models", "each.value")
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		const message = `unknown enabledMarks value "comprehensionMark"`
		checkUseSiteFindings(t, root, "models.tf", source, map[string]useSiteFinding{
			"article value": {message, `"comprehensionMark"`}, "author value": {message, `"comprehensionMark"`},
		})
		writeFile(t, path, strings.ReplaceAll(source, "comprehensionMark", "italic"))
		lint(t, root)
	})

	t.Run("host values in concatenated validations", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		source := resource(`for_each = toset(["article", "author"])`, `[merge(local.rich_field, {
    validations = concat(
      [jsonencode({enabledMarks = ["bold"]})],
      [jsonencode({enabledMarks = [strcontains(each.key, "art") ? "concatMark" : "italic"]})],
    )
  })]`)
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "models.tf", source, map[string]string{
			`unknown enabledMarks value "concatMark"`: `strcontains(each.key, "art") ? "concatMark" : "italic"`,
		})
		writeFile(t, path, replaceOnce(t, source, "concatMark", "italic"))
		lint(t, root)
	})

	t.Run("host values in projected instance members", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		source := resource(`for_each = {for id in ["article", "author"] : id => strcontains(id, "art") ? "projectedMark" : "italic"}`, `[merge(local.rich_field, {
    validations = [jsonencode({enabledMarks = [var.mark, each.value]})]
  })]`)
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "models.tf", source, map[string]string{
			`unknown enabledMarks value "projectedMark"`: `strcontains(id, "art") ? "projectedMark" : "italic"`,
		})
		writeFile(t, path, replaceOnce(t, source, "projectedMark", "italic"))
		lint(t, root)
	})

	t.Run("protected keys and iterator shadowing", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		const selected = `[for local in [{selected = "italic"}] : local.selected]`
		source := `locals { selected = "unusedMark" }
` + resource(`for_each = { article = "example" }`, `[merge(local.rich_field,{validations = [
      jsonencode({(sensitive(each.key)) = true, enabledMarks = ["redacted-control"]}),
      jsonencode({enabledMarks = `+selected+`}),
    ]})]`)
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lint(t, root)
		source = replaceOnce(t, source, selected, strings.ReplaceAll(selected, "italic", "shadowMark"))
		writeFile(t, path, source)
		lintSpans(t, root, "models.tf", source, map[string]string{`unknown enabledMarks value "shadowMark"`: `"shadowMark"`})
	})

	t.Run("resource node source belongs to this instance", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf")
		source := resource(`for_each = { article = "example", author = "elsewhere" }`, `[merge(local.rich_field,{validations=[
      jsonencode({enabledNodeTypes = ["resource-hyperlink"]}),
      jsonencode({nodes = {resource-hyperlink = {
        validations = [], allowedResources = [{type = "Contentful:Entry", contentTypes=["article"], source="crn:contentful:::content:spaces/example"}]
      }}})
    ]})]`)
		source = replaceOnce(t, source, `space_id        = "example"`, "space_id        = each.value")
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lint(t, root, "resource source for enabled resource-hyperlink must refer to a different space")
		writeFile(t, path, replaceOnce(t, source, `article = "example"`, `article = "foreign"`))
		lint(t, root)
	})

	t.Run("JSON comprehension with unknown sibling", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf.json")
		const source = `{"resource":{"contentful_content_type":{"model":{
  "provider":"cms.editor", "for_each":{"test":"jsonMark"},
  "space_id":"example","environment_id":"master","content_type_id":"model","name":"Model","description":"","display_field":"body",
  "fields":"${[for mark in [each.value] : merge(local.rich_field, {validations=[jsonencode({enabledMarks=[var.mark,mark]})]})]}"
}}}}`
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lint(t, root, `unknown enabledMarks value "jsonMark"`)
		writeFile(t, path, replaceOnce(t, source, "jsonMark", "italic"))
		lint(t, root)
	})
	t.Run("JSON key with caller-controlled sensitivity", func(t *testing.T) {
		root := fixture(t)
		path := filepath.Join(root, "models.tf.json")
		source := `{"resource":{"contentful_content_type":{"model":{
  "provider":"cms.editor","for_each":{"article":"redacted-control"},
  "space_id":"example","environment_id":"master","content_type_id":"model","name":"Model","description":"","display_field":"body",
  "fields":[{"id":"body","name":"Body","type":"RichText","localized":false,"required":true,
             "validations":["${jsonencode({(var.secret)=true,enabledMarks=[each.value]})}"]}]
}}}}`
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lint(t, root)
		writeFile(t, filepath.Join(root, "override.tf"), `resource "contentful_content_type" "model" {for_each={article="redacted-control-override"}}`)
		lint(t, root)
	})

	t.Run("equivalent repetition preserves host inputs", func(t *testing.T) {
		root := fixture(t)
		source := `{"variable":{"guard":{"default":"italic"}},"resource":{"contentful_content_type":{"model":{
  "provider":"cms.editor","for_each":{"article":"italic"},
  "space_id":"example","environment_id":"master","content_type_id":"model","name":"Model","description":"","display_field":"body",
  "fields":[{"id":"body","name":"Body","type":"RichText","localized":false,"required":true,
  "validations":["${jsonencode({enabledMarks=[each.value == var.guard ? \"jsonMark\" : \"italic\"]})}"]}]
}}}}`
		writeFile(t, filepath.Join(root, "models.tf.json"), source)
		writeFile(t, filepath.Join(root, "override.tf"), `resource "contentful_content_type" "model" {for_each={article="italic"}}`)
		command(t, root, 0, "terraform", "validate")
		lint(t, root, `unknown enabledMarks value "jsonMark"`)
		t.Setenv("TF_VAR_guard", "bold")
		lint(t, root)
	})

	t.Run("file template in overridden instances", func(t *testing.T) {
		root := fixture(t)
		writeFile(t, filepath.Join(root, "models.tf"), resource(`for_each = {article="templateMark", author="italic"}`, `[local.rich_field]`))
		writeFile(t, filepath.Join(root, "mark.tftpl"), "${mark}\n")
		path := filepath.Join(root, "override.tf")
		const call = `trimspace(templatefile("${path.module}/mark.tftpl",{mark=each.value}))`
		source := `resource "contentful_content_type" "models" {
  fields = [merge(local.rich_field, {validations=[jsonencode({enabledMarks=[
    try(` + call + `, "unreachableMark"),
    can(` + call + `) ? "italic" : "unreachableMark",
  ]})]})]
}`
		writeFile(t, path, source)
		command(t, root, 0, "terraform", "validate")
		lint(t, root, `unknown enabledMarks value "templateMark"`)
		writeFile(t, filepath.Join(root, "mark.tftpl"), "italic")
		lint(t, root)
	})
}

func testRepeatedModuleInput(t *testing.T) {
	root := fixture(t)
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(child, "main.tf"), `
terraform {
  required_providers { cms = { source = "cysp/contentful" } }
}
variable "models" {}
locals { selection = var.models }
resource "contentful_content_type" "article" {
  provider = cms
  for_each = local.selection
  content_type_id = each.key
  space_id = "example"
  environment_id = "master"
  name = "Article"
  description = ""
  display_field = "body"
  fields = each.value
}
`)
	const fields = `{article = [{id="body", name="Body", type="RichText", localized=false, required=false, validations=[jsonencode({enabledMarks=["callerTypo"]})]}]}`
	caller := `module "model" {
  source = "./child"
  providers = { cms = cms.editor }
  models = ` + fields + `
}`
	path := filepath.Join(root, "main.tf")
	writeFile(t, path, caller)
	config := filepath.Join(root, ".tflint.hcl")
	writeFile(t, config, readFile(t, config)+"\n"+`config { call_module_type = "local" }`)
	command(t, root, 0, "terraform", "get")
	command(t, root, 0, "terraform", "validate")
	issues := lint(t, root, `unknown enabledMarks value "callerTypo"`)
	checkSpan(t, issues[0].Range, "main.tf", caller, fields)
	writeFile(t, path, replaceOnce(t, caller, "callerTypo", "bold"))
	lint(t, root)
}
