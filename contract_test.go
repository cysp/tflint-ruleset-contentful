package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"
)

func TestAuthoredContract(t *testing.T) {
	const resourceSource = `{"nodes":{"resource-hyperlink":{"validations":[],"allowedResources":[{"type":"Contentful:Entry","source":"crn:contentful:::content:spaces/%s","contentTypes":["article"]}]}}}`
	cases := []struct{ typ, link, json, want string }{
		{"Symbol", "", `{}`, "exactly one selector"},
		{"Symbol", "", `{"message":null}`, "exactly one selector"},
		{"Symbol", "", `{"unique":true,"size":{"min":1}}`, "exactly one selector"},
		{"Symbol", "", `{"in":[null,1,"futureMark"],"message":"arbitrary"}`, ""},
		{"Symbol", "", `{"in":[{}]}`, "in choice must be string or number or null (got object)"},
		{"Symbol", "", `{"in":[]}`, "nonempty"},
		{"Symbol", "", `{"unique":false,"message":3}`, "message must be"},
		{"Symbol", "", `{"unique":1}`, "unique must be boolean"},
		{"Object", "", `{"size":{"max":0}}`, ""},
		{"Symbol", "", `{"size":{"min":0,"max":-1}}`, "size.max must be a nonnegative integer"},
		{"Array", "", `{"size":{"minm":1}}`, `unknown size member "minm"`},
		{"Array", "", `{"size":{"min":1.1}}`, "nonnegative integer"},
		{"Integer", "", `{"range":{"min":-1.5,"max":2}}`, ""},
		{"Number", "", `{"range":{"min":11,"max":2}}`, "at least min"},
		{"Number", "", `{"range":{"min":null}}`, "non-null min or max"},
		{"Number", "", `{"range":{"min":2,"maximum":4}}`, `unknown range member "maximum"`},
		{"Date", "", `{"dateRange":{"min":"2026-01-02","max":"2026-01-01"}}`, "at least min"},
		{"Date", "", `{"dateRange":{"min":"2026-02-30"}}`, "ISO date"},
		{"Date", "", `{"dateRange":{"min":"2026-01-01T1:03"}}`, "dateRange.min must contain an ISO date or timestamp"},
		{"Date", "", `{"dateRange":{"min":"2026-01-01T14:00+11:00","max":"2026-01-01T04:00Z"}}`, ""},
		{"Date", "", `{"dateRange":{"min":"2026-01-01T03:01","max":"2026-01-01T14:00+11:00"}}`, "dateRange.max must be at least min"},
		{"Date", "", `{"dateRange":{"min":"2026-01-01T03:59+00:59","max":"2026-01-01T03:00"}}`, ""},
		{"Date", "", `{"dateRange":{"min":"2026-01-01T03:00:00.1234567899Z","max":"2026-01-01T03:00:00.1234567891Z"}}`, "dateRange.max must be at least min"},
		{"Date", "", `{"dateRange":{"min":"2026-01-01T03:00:00.1234567891Z","max":"2026-01-01T03:00:00.1234567899Z"}}`, ""},
		{"Date", "", `{"dateRange":{"min":"1600-02-29T23:30:00,00000000000001-01:00","max":"1600-03-01T00:30:00Z"}}`, "dateRange.max must be at least min"},
		{"Date", "", `{"dateRange":{"min":"1600-03-01T01:30:00.1234567891000+01:00","max":"1600-03-01T00:30:00.1234567891"}}`, ""},
		{"Date", "", `{"dateRange":{"min":"1600-03-01T00:30:00.9999999999Z","max":"1600-03-01T00:30:01Z"}}`, ""},
		{"Date", "", `{"dateRange":{"min":"2026-01-01T03:00:00+00:60"}}`, "dateRange.min must contain an ISO date or timestamp"},
		{"Date", "", `{"dateRange":{"max":"2026-01-01T03:00-24:00"}}`, "dateRange.max must contain an ISO date or timestamp"},
		{"Date", "", `{"dateRange":{"min":"2025","max":"2026-01"}}`, ""},
		{"Date", "", `{"dateRange":{"min":"2026-07-01","max":"2026"}}`, ""},
		{"Date", "", `{"dateRange":{"min":"2024-02-29","max":"2024-02"}}`, ""},
		{"Date", "", `{"dateRange":{"min":"2024-03-01","max":"2024-02"}}`, "dateRange.max must be at least min"},
		{"Date", "", `{"dateRange":{"min":"2024-02-29T23:59","max":"2024-02-29"}}`, ""},
		{"Date", "", `{"dateRange":{"min":"2026-02","max":"2026-01-01T03:00"}}`, "dateRange.max must be at least min"},
		{"Date", "", `{"dateRange":{"min":"2026-02","max":"2026-01-01T03:00Z"}}`, ""},
		{"Date", "", `{"dateRange":{"min":"2026-01-01T03:00Z","max":0}}`, ""},
		{"Date", "", `{"dateRange":{"max":1660000000.5,"before":null,"after":null}}`, ""},
		{"Date", "", `{"dateRange":{"min":"2020-01-01","before":"bad","after":123}}`, ""},
		{"Date", "", `{"dateRange":{"min":"2020-01-01","before":{}}}`, "before must be"},
		{"Date", "", `{"dateRange":{"after":"2020"}}`, "non-null min or max"},
		{"Link", "Asset", `{"assetFileSize":{"min":-1,"max":1.5}}`, ""},
		{"Link", "Asset", `{"assetFileSize":{"min":1.5,"max":-1}}`, "assetFileSize.max must be at least min"},
		{"Link", "Asset", `{"assetImageDimensions":{"width":{"min":1},"height":{"min":null}}}`, ""},
		{"Link", "Asset", `{"assetImageDimensions":{"height":{}}}`, "requires a width or height bound"},
		{"Link", "Asset", `{"assetImageDimensions":{"width":null}}`, "width must be object"},
		{"Link", "Asset", `{"linkMimetypeGroup":"message"}`, ""},
		{"", "Entry", `{"linkContentType":"article"}`, ""},
		{"Link", "", `{"linkContentType":"article"}`, ""},
		{"Link", "Entry", `{"linkContentType":"any spelling!"}`, ""},
		{"Link", "Entry", `{"linkContentType":[false]}`, "must be string"},
		{"Link", "Entry", `{"relationshipType":["Other"]}`, "assembly-types header"},
		{"Text", "", `{"prohibitRegexp":{"pattern":"^a","flags":"sumiig"}}`, ""},
		{"Text", "", `{"regexp":{"patern":"x"}}`, `unknown regexp member "patern" (requires "pattern")`},
		{"Text", "", `{"regexp":{"flags":null}}`, "requires \"pattern\""},
		{"Text", "", `{"regexp":{"pattern":""}}`, "nonempty"},
		{"Text", "", `{"prohibitRegexp":{"pattern":"a","flags":"d"}}`, "unsupported prohibitRegexp flag"},
		{"RichText", "", `{"enabledNodeTypes":["quote","blockquote","document","text","table-header-cell","paragraph","list-item","table-row","table-cell"]}`, ""},
		{"RichText", "", `{"enabledMarks":[3]}`, "must be string"},
		// The escaped Kelvin sign decodes to U+212A even though its NFC form is ASCII K.
		{"RichText", "", fmt.Sprintf(resourceSource, `\u212a`), "resource source must be a Contentful space or environment CRN"},
		{"RichText", "", fmt.Sprintf(resourceSource, "K"), ""},
		{"RichText", "", `{"nodes":{"futureNode":[]}}`, `unsupported nodes member "futureNode"`},
		{"RichText", "", `{"nodes":{"asset-hyperlink":[{"linkContentType":["author"]}]}}`, "linkContentType does not apply to the asset-hyperlink node"},
		{"RichText", "", `{"nodes":{"hyperlink":[{"size":{"min":1}}]}}`, ""},
		{"RichText", "", `{"nodes":{"resource-hyperlink":[]}}`, "must be object"},
		{"RichText", "", `{"nodes":{"resource-hyperlink":{"validations":[],"allowedResources":[{"type":"Future:Thing"}]}}}`, ""},
		{"RichText", "", `{"nodes":{"resource-hyperlink":{"allowedResources":[],"validations":[]}}}`, "must be nonempty"},
		{"RichText", "", `{"nodes":{"resource-hyperlink":{"allowedResources":[{"type":"Contentful:Entry","source":"crn:contentful:::content:spaces/foreign"}],"validations":[]}}}`, "requires \"contentTypes\""},
	}
	for _, tc := range cases {
		t.Run(tc.typ+"/"+tc.link+"/"+tc.json, func(t *testing.T) {
			var a diagnostics
			obj := fromValue(cty.StringVal(tc.json), origin{}, encodedRule)
			a.validation(obj, fieldContext{typ: tc.typ, link: tc.link}, "")
			checkIssue(t, a, tc.want)
		})
	}
}

func TestSelectorContexts(t *testing.T) {
	const (
		text   = "in size regexp prohibitRegexp"
		symbol = text + " unique"
		entry  = "linkContentType"
		asset  = "linkMimetypeGroup assetFileSize assetImageDimensions"
		all    = symbol + " range dateRange enabledMarks enabledNodeTypes nodes " + entry + " " + asset
	)

	// The CMA placement trials tested Array fields of Symbol, Entry links and
	// Asset links. All three accepted only size at the field level.
	for _, tc := range []struct {
		typ, link string
		item      bool
		allowed   string
	}{
		{"Symbol", "", false, symbol},
		{"Text", "", false, text},
		{"Number", "", false, "in range unique"},
		{"Integer", "", false, "in range unique"},
		{"Date", "", false, "dateRange"},
		{"RichText", "", false, "size enabledMarks enabledNodeTypes nodes"},
		{"Object", "", false, "size"},
		{"Boolean", "", false, ""},
		{"Location", "", false, ""},
		{"Link", "Entry", false, entry},
		{"Link", "Asset", false, asset},
		{"Array", "", false, "size"},
		{"Symbol", "", true, symbol},
		{"Link", "Entry", true, entry},
		{"Link", "Asset", true, asset},

		{"ResourceLink", "", false, ""},
		{"ResourceLink", "", true, ""},
		{"RichText", "", true, ""},
		{"", "", false, all},
		{"Link", "", false, entry + " " + asset},
		{"", "", true, symbol + " " + entry + " " + asset},
		{"Link", "", true, entry + " " + asset},
	} {
		t.Run(fmt.Sprintf("type=%s/link=%s/item=%t", tc.typ, tc.link, tc.item), func(t *testing.T) {
			ctx := fieldContext{typ: tc.typ, link: tc.link, item: tc.item}
			var accepted []string
			for selector := range contexts {
				// An unknown argument leaves only the selector's placement to check.
				rule := value{kind: "object", members: map[string]value{selector: {}}}
				var issues diagnostics
				issues.validation(rule, ctx, "")
				if len(issues) == 0 {
					accepted = append(accepted, selector)
				} else if len(issues) != 1 || issues[0].issue().message != selector+" does not apply to "+ctx.String() {
					t.Errorf("%s: unexpected findings %v", selector, issues)
				}
			}
			want := strings.Fields(tc.allowed)
			slices.Sort(want)
			slices.Sort(accepted)
			if !slices.Equal(accepted, want) {
				t.Errorf("accepted selectors %v, want %v", accepted, want)
			}
		})
	}
}

func TestRichTextResourceSources(t *testing.T) {
	const space = "crn:contentful:::content:spaces/another-space"
	const env = space + "/environments/editor.preview"
	cases := []struct {
		sources []string
		want    string
	}{
		{[]string{space, env}, ""},
		{[]string{""}, "space or environment CRN"},
		{[]string{"another-space"}, "space or environment CRN"},
		{[]string{space + "/entries/article"}, "space or environment CRN"},
		{[]string{space + "/environments/"}, "space or environment CRN"},
		{[]string{env, env}, "duplicate resource source"},
		{[]string{space, space + "/environments/master"}, "duplicate resource source"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.sources, ","), func(t *testing.T) {
			var descriptors []cty.Value
			for _, source := range tc.sources {
				descriptors = append(descriptors, cty.ObjectVal(map[string]cty.Value{
					"type": cty.StringVal("Contentful:Entry"), "source": cty.StringVal(source),
					"contentTypes": cty.TupleVal([]cty.Value{cty.StringVal("open-ended ID!")}),
				}))
			}
			var a diagnostics
			a.resources(fromValue(cty.TupleVal(descriptors), origin{}, jsonValue))
			checkIssue(t, a, tc.want)
		})
	}
}

func checkIssue(t *testing.T, issues diagnostics, want string) {
	t.Helper()
	if want == "" {
		if len(issues) != 0 {
			t.Fatalf("unexpected issues: %v", issues)
		}
	} else if len(issues) != 1 || !strings.Contains(issues[0].issue().message, want) {
		t.Fatalf("want one issue containing %q, got %v", want, issues)
	}
}
