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

}
