//go:build integration

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func testConditionalSelectorContexts(t *testing.T) {
	root := fixture(t)
	writeFile(t, filepath.Join(root, "inputs.tf"), `
variable "pick" {
  type = bool
  nullable = false
}
`)
	path := filepath.Join(root, "override.tf")
	const field = `{id="rating",name="Rating",required=true,localized=false,type=TYPE,validations=RULES}`
	const rules = `[jsonencode({regexp={pattern="abc"}})]`
	const expr = `var.pick ? "Integer" : "Number"`
	const combined = "regexp does not apply to any possible field context"
	const items = "regexp does not apply to any possible Array item context"
	makeField := func(typ, vals string) string {
		return strings.NewReplacer("TYPE", typ, "RULES", vals).Replace(field)
	}
	model := func(fields string) string {
		return "resource \"contentful_content_type\" \"article\" {\n fields=[" + fields + "]\n}\n"
	}
	for _, tc := range []struct{ name, fields, message, span string }{
		{"field", makeField(expr, rules), combined, "regexp"},
		{"date", makeField(expr, `[jsonencode({dateRange={min="2020"}})]`), "dateRange does not apply to any possible field context", "dateRange"},
		{"link target", strings.Replace(makeField(`"Link"`, rules), "validations=", `link_type=var.pick ? "Entry" : "Asset",validations=`, 1), combined, "regexp"},
		{"item", `{id="rating",name="Rating",required=true,localized=false,type="Array",items={type=var.pick ? "Link" : "ResourceLink",validations=` + rules + "}}", items, "regexp"},
		{"one valid", makeField(`var.pick ? "Integer" : "Symbol"`, rules), "", ""},
		{"matching argument error", makeField(expr, `[jsonencode({range={min=5,max=2}})]`), "range.max must be at least min", "2"},
		{"marked guard", makeField(`sensitive(var.pick) ? "Integer" : "Number"`, rules), "", ""},
		{"marked possible type", makeField(`var.pick ? sensitive("Integer") : "Number"`, rules), "", ""},
		{"unconstrained type", makeField("var.mark", rules), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := model(tc.fields)
			writeFile(t, path, source)
			if tc.message == "" {
				lint(t, root)
				return
			}
			lintSpans(t, root, "override.tf", source, map[string]string{tc.message: tc.span})
		})
	}
	t.Run("whole field keeps selector and type correlated", func(t *testing.T) {
		integer := makeField(`"Integer"`, rules)
		number := makeField(`"Number"`, rules)
		choice := "var.pick ? " + integer + " : " + number
		source := model(choice)
		writeFile(t, path, source)
		lintSpans(t, root, "override.tf", source, map[string]string{combined + ` (at "/validations/0/regexp")`: choice})
		for _, other := range []string{makeField(`"Symbol"`, rules), makeField(`"Number"`, `[jsonencode({dateRange={min="2020"}})]`), makeField(`"Number"`, "[]"), makeField(`"Number"`, `[jsonencode({range={min=1}}),jsonencode({regexp={pattern="abc"}})]`)} {
			writeFile(t, path, model("var.pick ? "+integer+" : "+other))
			lint(t, root)
		}
	})
	t.Run("whole items keep link targets", func(t *testing.T) {
		item := func(typ, link, rule string) string {
			return `{type="` + typ + `",link_type="` + link + `",validations=[jsonencode({` + rule + `})]}`
		}
		for _, tc := range []struct {
			left, right, rule, selector string
			both                        bool
		}{
			{"Symbol", "Asset", `linkContentType=["story"]`, "linkContentType", true},
			{"Asset", "Entry", `regexp={pattern="abc"}`, "regexp", true},
			{"Asset", "Entry", "unique=true", "unique", true},
			{"Symbol", "Entry", `linkContentType=["story"]`, "linkContentType", false},
			{"Symbol", "Asset", `regexp={pattern="abc"}`, "regexp", false},
			{"Asset", "Entry", `assetFileSize={min=1}`, "assetFileSize", false},
		} {
			makeItem := func(name string) string {
				if name == "Symbol" {
					return item("Symbol", "", tc.rule)
				}
				return item("Link", name, tc.rule)
			}
			choice := "var.pick ? " + makeItem(tc.left) + " : " + makeItem(tc.right)
			source := model(`{id="tags",name="Tags",required=false,localized=false,type="Array",items=` + choice + "}")
			writeFile(t, path, source)
			if tc.both {
				lintSpans(t, root, "override.tf", source, map[string]string{tc.selector + ` does not apply to any possible Array item context (at "/validations/0/` + tc.selector + `")`: choice})
			} else {
				lint(t, root)
			}
		}
	})
	t.Run("independent placements and repairs", func(t *testing.T) {
		source := model(makeField(expr, "[\nlocal.probe, # first\nlocal.probe, # second\n]")) +
			"\nlocals { probe=jsonencode({regexp={pattern=\"abc\"}}) }\n"
		writeFile(t, path, source)
		want := useSiteFinding{combined, "local.probe"}
		checkUseSiteFindings(t, root, "override.tf", source, map[string]useSiteFinding{"first": want, "second": want})
		first := sarifIdentities(t, root, 2)
		source = replaceOnce(t, source, "local.probe, # first", "jsonencode({range={min=1}}), # first")
		writeFile(t, path, source)
		checkUseSiteFindings(t, root, "override.tf", source, map[string]useSiteFinding{"second": want})
		for id := range sarifIdentities(t, root, 1) {
			if !first[id] {
				t.Fatal("remaining SARIF result moved")
			}
		}
		writeFile(t, path, replaceOnce(t, source, "local.probe, # second", "jsonencode({range={min=1}}), # second"))
		lint(t, root)
	})
}
