//go:build integration

package main

import (
	"path/filepath"
	"testing"
)

func testEscapedArguments(t *testing.T) {
	const model = `resource "contentful_content_type" "article" {
  provider = cms.editor
  for_each = {a = "italic", b = "itlaic"}
  content_type_id = each.key
  name = "Article"
  description = ""
  display_field = "body"
  environment_id = "master"
  _ {
    space_id = "foreign"
    fields = [{
      id = "body", name = "Body", type = "RichText", localized = false, required = false
      validations = [
        jsonencode({enabledMarks = [each.value]}),
        jsonencode({enabledNodeTypes = ["resource-hyperlink"]}),
        jsonencode({nodes = {resource-hyperlink = {validations = [], allowedResources = [
          {type = "Contentful:Entry", contentTypes = ["article"], source = "crn:contentful:::content:spaces/home"}
        ]}}}),
      ]
    }]
  }
}
`
	t.Run("native and partial override", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		writeFile(t, main, model)
		command(t, root, 0, "terraform", "validate")
		const typo = `unknown enabledMarks value "itlaic"; did you mean "italic"?`
		lintSpans(t, root, "main.tf", model, map[string]string{typo: `"itlaic"`})
		fixed := replaceOnce(t, model, `"itlaic"`, `"bold"`)
		writeFile(t, main, fixed)
		lint(t, root)

		override := filepath.Join(root, "override.tf")
		const selectHome = `resource "contentful_content_type" "article" {
  _ { space_id = "home" }
}`
		writeFile(t, override, selectHome)
		command(t, root, 0, "terraform", "validate")
		const sameSpace = "resource source for enabled resource-hyperlink must refer to a different space"
		for _, finding := range lint(t, root, sameSpace) {
			checkSpan(t, finding.Range, "main.tf", fixed, `"crn:contentful:::content:spaces/home"`)
		}
		writeFile(t, override, replaceOnce(t, selectHome, `"home"`, `"other"`))
		lint(t, root)
	})

	t.Run("overrides in either spelling", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		writeFile(t, main, model)
		const first = `resource "contentful_content_type" "article" {
  fields = [{id="body",name="Body",type="RichText",localized=false,required=false,
    validations=[jsonencode({enabledMarks=["firstReplacement"]})]}]
}`
		writeFile(t, filepath.Join(root, "a_override.tf"), first)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "a_override.tf", first, map[string]string{
			`unknown enabledMarks value "firstReplacement"`: `"firstReplacement"`,
		})
		const second = `{"resource":{"contentful_content_type":{"article":{"_":{
  "fields":[{"id":"body","name":"Body","type":"RichText","localized":false,"required":false,
    "validations":["{\"enabledMarks\":[\"secondReplacement\"]}"]}]
}}}}}`
		path := filepath.Join(root, "z_override.tf.json")
		writeFile(t, path, second)
		command(t, root, 0, "terraform", "validate")
		for _, finding := range lint(t, root, `unknown enabledMarks value "secondReplacement"`) {
			checkSpan(t, finding.Range, "z_override.tf.json", second, `"{\"enabledMarks\":[\"secondReplacement\"]}"`)
		}
		writeFile(t, path, replaceOnce(t, second, "secondReplacement", "bold"))
		lint(t, root)
	})
	t.Run("count retains priority across repetition overrides", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		initial := replaceOnce(t, model, `for_each = {a = "italic", b = "itlaic"}`, `count = 1`)
		initial = replaceOnce(t, initial, "content_type_id = each.key", `content_type_id = "article"`)
		const mark = `base64decode(count.index == 0 ? "aXRsYWlj" : "Ym9sZA==")`
		initial = replaceOnce(t, initial, "enabledMarks = [each.value]", "enabledMarks = ["+mark+"]")
		writeFile(t, main, initial)
		const each = `{"resource":{"contentful_content_type":{"article":{"for_each":{}}}}}`
		path := filepath.Join(root, "override.tf.json")
		writeFile(t, path, each)
		command(t, root, 0, "terraform", "validate")
		for _, finding := range lint(t, root, `unknown enabledMarks value "itlaic"`) {
			checkSpan(t, finding.Range, "main.tf", initial, mark)
		}
		writeFile(t, main, replaceOnce(t, initial, `count = 1`, `count = 0`))
		lint(t, root)

		initial = replaceOnce(t, initial, `count = 1`, `for_each = {}`)
		initial = replaceOnce(t, initial, mark, `"primaryTypo"`)
		writeFile(t, main, initial)
		const counted = `{"resource":{"contentful_content_type":{"article":{
  "count":1, "_":{"fields":[{"id":"body","name":"Body","type":"RichText","localized":false,"required":false,
  "validations":["{\"enabledMarks\":[\"countTypo\"]}"]}]}
}}}}`
		writeFile(t, path, counted)
		command(t, root, 0, "terraform", "validate")
		for _, finding := range lint(t, root, `unknown enabledMarks value "countTypo"`) {
			checkSpan(t, finding.Range, "override.tf.json", counted, `"{\"enabledMarks\":[\"countTypo\"]}"`)
		}
		writeFile(t, path, replaceOnce(t, counted, `"count":1`, `"count":0`))
		lint(t, root)
	})
	t.Run("partial override keeps later host binding on its instance", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		const source = `"crn:contentful:::content:spaces/${base64decode(each.value)}"`
		config := replaceOnce(t, model, `{a = "italic", b = "itlaic"}`, `{a = "Zm9yZWlnbg==", b = "aG9tZQ=="}`)
		config = replaceOnce(t, config, "enabledMarks = [each.value]", `enabledMarks = ["bold"]`)
		config = replaceOnce(t, config, `"crn:contentful:::content:spaces/home"`, source)
		writeFile(t, main, config)
		writeFile(t, filepath.Join(root, "override.tf"), `resource "contentful_content_type" "article" {
  _ { space_id = each.key == "b" ? "home" : "other" }
}`)
		command(t, root, 0, "terraform", "validate")
		for _, finding := range lint(t, root, "resource source for enabled resource-hyperlink must refer to a different space") {
			checkSpan(t, finding.Range, "main.tf", config, source)
		}
		writeFile(t, main, replaceOnce(t, config, `b = "aG9tZQ=="`, `b = "Zm9yZWlnbg=="`))
		lint(t, root)
	})
	t.Run("JSON host-bound repeated fields", func(t *testing.T) {
		root := fixture(t)
		const model = `{"resource":{"contentful_content_type":{"host":{
  "provider":"cms.editor", "for_each":{"a":"aXRhbGlj","b":"aXRsYWlj"}, "content_type_id":"${each.key}",
  "name":"Host", "description":"", "display_field":"body", "environment_id":"master",
  "_":{"space_id":"home", "fields":[{"id":"body","name":"Body","type":"RichText","localized":false,"required":false,
    "validations":["${jsonencode({enabledMarks=[base64decode(each.value)]})}"]}]}
}}}}`
		path := filepath.Join(root, "host.tf.json")
		writeFile(t, path, model)
		command(t, root, 0, "terraform", "validate")
		for _, finding := range lint(t, root, `unknown enabledMarks value "itlaic"`) {
			checkSpan(t, finding.Range, "host.tf.json", model, `"${jsonencode({enabledMarks=[base64decode(each.value)]})}"`)
		}
		writeFile(t, path, replaceOnce(t, model, "aXRsYWlj", "Ym9sZA=="))
		lint(t, root)
	})
}
