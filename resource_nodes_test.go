//go:build integration

package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func testResourceNodeSources(t *testing.T) {
	t.Run("set members", testResourceSourceSet)
	const local = "crn:contentful:::content:spaces/example"
	const enabled = `["embedded-resource-block", "embedded-resource-inline", "resource-hyperlink"]`
	nodes := []struct{ name, source string }{
		{"embedded-resource-block", local},
		{"embedded-resource-inline", local + "/environments/master"},
		{"resource-hyperlink", local + "/environments/preview"},
	}
	var configs []string
	var want []string
	for _, node := range nodes {
		configs = append(configs, fmt.Sprintf(`%s = {
		  allowedResources = [{ type = "Contentful:Entry", source = %q, contentTypes = ["article"] }]
		  validations = []
		}`, node.name, node.source))
		want = append(want, fmt.Sprintf("resource source for enabled %s must refer to a different space than the content type (at %q)",
			node.name, "/validations/2/nodes/"+node.name+"/allowedResources/0/source"))
	}
	root := fixture(t)
	main := filepath.Join(root, "main.tf")
	config := replaceOnce(t, readFile(t, main), "validations = local.rules", `validations = [
		var.serialized,
		jsonencode({ enabledNodeTypes = `+enabled+` }),
		jsonencode({ nodes = {`+strings.Join(configs, "\n")+`} })
	]`)
	t.Run("same space", func(t *testing.T) {
		writeFile(t, main, config)
		command(t, root, 0, "terraform", "validate")
		lint(t, root, want...)
		writeFile(t, main, strings.ReplaceAll(config, local, local+"2"))
		lint(t, root)
	})
	t.Run("provider converts the owning space ID to string", func(t *testing.T) {
		for _, tc := range []struct{ expr, id string }{
			{"123", "123"},
			{"true", "true"},
			{`[for i, id in [123, 456] : id if i == 0 || var.key == "include"][0]`, "123"},
		} {
			t.Run(tc.expr, func(t *testing.T) {
				source := replaceOnce(t, config, `space_id        = "example"`, "space_id        = "+tc.expr)
				same := strings.ReplaceAll(source, local, "crn:contentful:::content:spaces/"+tc.id)
				writeFile(t, main, same)
				command(t, root, 0, "terraform", "validate")
				for _, finding := range lint(t, root, want...) {
					checkSpan(t, finding.Range, "main.tf", same, "local.rich_field")
				}
				writeFile(t, main, source)
				lint(t, root)
			})
		}
	})
	t.Run("unknown and disabled", func(t *testing.T) {
		for _, control := range []string{
			replaceOnce(t, config, enabled, "[]"),
			replaceOnce(t, config, enabled, "[var.mark]"),
			replaceOnce(t, config, `space_id        = "example"`, "space_id        = var.mark"),
			replaceOnce(t, config, `space_id        = "example"`, `space_id        = sensitive("example")`),
		} {
			writeFile(t, main, control)
			lint(t, root)
		}
	})
	t.Run("shared field in different spaces", func(t *testing.T) {
		src := replaceOnce(t, config, `space_id        = "example"`, `space_id        = "foreign"`) + `
resource "contentful_content_type" "other" {
  provider        = cms.editor
  content_type_id = "other"
  space_id        = "example"
  environment_id  = "master"
  name            = "Other"
  description     = "Consumer of the same shared field in a different space"
  display_field   = "body"
  fields          = [local.rich_field]
}
`
		writeFile(t, main, src)
		command(t, root, 0, "terraform", "validate")
		prefix, _, _ := strings.CutLast(src, "local.rich_field")
		line := 1 + strings.Count(prefix, "\n")
		for _, issue := range lint(t, root, want...) {
			checkSpan(t, issue.Range, "main.tf", src, "local.rich_field")
			if issue.Range.Start.Line != line {
				t.Errorf("expected the second resource at line %d, got %s", line, issue.Range)
			}
		}
	})
	t.Run("unknown resource type", func(t *testing.T) {
		control := replaceOnce(t, config, enabled, "[]")
		control = strings.ReplaceAll(control, `type = "Contentful:Entry"`, "type = var.mark")
		writeFile(t, main, replaceOnce(t, control, strconv.Quote(local), `"invalid"`))
		lint(t, root, "resource source must be a Contentful space or environment CRN")
		writeFile(t, main, control)
		lint(t, root)
		writeFile(t, main, strings.ReplaceAll(config, `type = "Contentful:Entry"`, "type = var.mark"))
		lint(t, root, want...)
	})
}

func testResourceSourceSet(t *testing.T) {
	root := fixture(t)
	main := filepath.Join(root, "main.tf")
	template := readFile(t, main)
	withResources := func(resources string) string {
		return replaceOnce(t, template, "validations = local.rules", `validations = [jsonencode({ nodes = {
      resource-hyperlink = { validations = [], allowedResources = `+resources+` }
    } })]`)
	}
	const second = `{ type = "Contentful:Entry", source = "crn:contentful:::content:spaces/foreign", contentTypes = ["story"] }`
	src := withResources(`toset([
        { type = "Contentful:Entry", source = "crn:contentful:::content:spaces/foreign", contentTypes = [var.mark] },
        ` + second + `,
      ])`)
	writeFile(t, main, src)
	command(t, root, 0, "terraform", "validate")
	const duplicate = "duplicate resource source in allowedResources"
	lint(t, root)
	writeFile(t, main, replaceOnce(t, src, second, strings.ReplaceAll(second, "spaces/foreign", "spaces/foreign/environments/master")))
	lint(t, root, duplicate)
	wider := replaceOnce(t, src, "contentTypes = [var.mark]", `contentTypes = [var.mark, "page"]`)
	writeFile(t, main, wider)
	lint(t, root, duplicate)
	writeFile(t, main, replaceOnce(t, wider, second, strings.ReplaceAll(second, `["story"]`, `["story", "story"]`)))
	lint(t, root, duplicate)
	// A partially known set still has definite members and individual source errors.
	withThird := replaceOnce(t, src, second, second+", "+strings.ReplaceAll(second, `"story"`, `"image"`))
	writeFile(t, main, strings.Replace(withThird, "crn:contentful:::content:spaces/foreign", "invalid", 1))
	lint(t, root, duplicate, "resource source must be a Contentful space or environment CRN")
	t.Run("three distinct partial members", func(t *testing.T) {
		const source = "crn:contentful:::content:spaces/models"
		config := withResources(`toset([for choice in ["page", "story", "image"] : {
			type = "Contentful:Entry", source = "` + source + `", contentTypes = [choice, var.mark]
		}])`)
		writeFile(t, main, config)
		lint(t, root, duplicate+` (at "/1/source")`, duplicate+` (at "/2/source")`)
		writeFile(t, main, replaceOnce(t, config, `"image"`, "var.mark"))
		lint(t, root, duplicate)
		writeFile(t, main, replaceOnce(t, config, source, source+"-${choice}"))
		lint(t, root)
	})
	writeFile(t, main, src)
	t.Setenv("TF_VAR_mark", "story")
	lint(t, root)
	t.Setenv("TF_VAR_mark", "page")
	lint(t, root, duplicate)
}
