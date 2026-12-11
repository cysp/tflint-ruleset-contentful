//go:build integration

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/apparentlymart/go-textseg/v17/textseg"
	"github.com/hashicorp/hcl/v2"
)

const domainRule = "contentful_content_type_field_validation"

type cliIssue struct {
	Message string
	Rule    struct{ Name, Severity string }
	Range   hcl.Range
}

func command(t *testing.T, dir string, status int, program string, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), program, args...)
	cmd.Dir = dir
	data, err := cmd.Output()
	if err == nil && status == 0 {
		return data
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		if exit.ExitCode() == status {
			return data
		}
		t.Fatalf("%s: %v\n%s\n%s", cmd, err, data, exit.Stderr)
	}
	t.Fatalf("%s: expected exit %d, got %v\n%s", cmd, status, err, data)
	return nil
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func replaceOnce(t *testing.T, src, from, to string) string {
	t.Helper()
	if strings.Count(src, from) != 1 {
		t.Fatalf("expected one occurrence of %q", from)
	}
	return strings.Replace(src, from, to, 1)
}

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"main.tf", "versions.tf", ".terraform.lock.hcl", ".tflint.hcl"} {
		writeFile(t, filepath.Join(root, name), readFile(t, filepath.Join("testdata", "module", name)))
	}
	return root
}

// Run from outside the initialized directory to exercise --chdir resolution.
func lintIssues(t *testing.T, root string, status int) []cliIssue {
	t.Helper()
	data := command(t, ".", status, "tflint", "--chdir="+root, "--format=json")
	var report struct {
		Issues []cliIssue
		Errors []json.RawMessage
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Errors) > 0 || strings.Contains(string(data), "redacted-control") {
		t.Fatalf("unexpected TFLint response: %s", data)
	}
	return report.Issues
}

func domainIssues(t *testing.T, root string, count int) []cliIssue {
	t.Helper()
	status := 0
	if count > 0 {
		status = 2
	}
	issues := lintIssues(t, root, status)
	for _, i := range issues {
		if i.Rule.Name != domainRule || i.Rule.Severity != "error" {
			t.Fatalf("unexpected rule or severity: %+v", i)
		}
	}
	if len(issues) != count {
		t.Fatalf("got %d findings, want %d: %+v", len(issues), count, issues)
	}
	return issues
}

func lint(t *testing.T, root string, want ...string) []cliIssue {
	t.Helper()
	issues := domainIssues(t, root, len(want))
	remaining := slices.Clone(issues)
	for _, detail := range want {
		index := slices.IndexFunc(remaining, func(i cliIssue) bool { return strings.Contains(i.Message, detail) })
		if index < 0 {
			t.Fatalf("missing finding containing %q in %+v", detail, issues)
		}
		remaining = slices.Delete(remaining, index, index+1)
	}
	return issues
}

func lintSpans(t *testing.T, root, filename, source string, want map[string]string) {
	t.Helper()
	remaining := maps.Clone(want)
	for _, i := range domainIssues(t, root, len(want)) {
		span, ok := remaining[i.Message]
		if !ok {
			t.Fatalf("unexpected diagnostic wording: %q", i.Message)
		}
		checkSpan(t, i.Range, filename, source, span)
		delete(remaining, i.Message)
	}
}

func checkSpan(t *testing.T, r hcl.Range, filename, source, want string) {
	t.Helper()
	lines := strings.Split(source, "\n")
	if filepath.Base(r.Filename) != filename || r.Start.Line != r.End.Line || r.Start.Line < 1 || r.Start.Line > len(lines) {
		t.Fatalf("unexpected range %s, want %q in %s", r, want, filename)
	}
	line := lines[r.Start.Line-1]
	var graphemes []string
	scanner := bufio.NewScanner(strings.NewReader(line))
	scanner.Split(textseg.ScanGraphemeClusters)
	for scanner.Scan() {
		graphemes = append(graphemes, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	start, end := r.Start.Column-1, r.End.Column-1
	if start < 0 || end < start || end > len(graphemes) || strings.Join(graphemes[start:end], "") != want {
		t.Errorf("range %s in %q must select %q", r, line, want)
	}
}

func sarifIdentities(t *testing.T, root string, n int) map[string]bool {
	t.Helper()
	status := 0
	if n != 0 {
		status = 2
	}
	data := command(t, ".", status, "tflint", "--chdir="+root, "--format=sarif")
	var report struct {
		Runs []struct {
			Results []struct {
				Message   struct{ Text string }
				Locations json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	got := report.Runs[0].Results
	unique := map[string]bool{}
	for _, r := range got {
		unique[r.Message.Text+string(r.Locations)] = true
	}
	if len(got) != n || len(unique) != n {
		t.Fatalf("SARIF has %d results and %d distinct messages/locations, want %d: %s", len(got), len(unique), n, data)
	}
	return unique
}

func TestTFLint(t *testing.T) {
	plugins := t.TempDir()
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	command(t, ".", 0, "go", "build", "-o", filepath.Join(plugins, "tflint-ruleset-contentful"+suffix), ".")
	t.Setenv("TFLINT_PLUGIN_DIR", plugins)
	t.Setenv("TF_DATA_DIR", t.TempDir())
	t.Setenv("TF_REATTACH_PROVIDERS", "")
	control := fixture(t)
	command(t, control, 0, "terraform", "init", "-backend=false", "-input=false", "-lockfile=readonly")
	// Honor installation mirrors during init, then run the locked provider.
	config := filepath.Join(t.TempDir(), "terraform.tfrc")
	writeFile(t, config, "")
	t.Setenv("TF_CLI_CONFIG_FILE", config)
	checkReleasedSchema(t, control)
	command(t, control, 0, "terraform", "validate")
	lint(t, control)
	t.Run("provider versions", testProviderVersions)
	t.Run("language server roots", testLanguageServerRoots)

	t.Run("authored ranges", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		original := replaceOnce(t, readFile(t, main), "^abc$", "^cafe\u0301$")
		changes := []struct{ from, to, span, message string }{
			{`"italic"`, `"itlaic"`, `"itlaic"`, `unknown enabledMarks value "itlaic"; did you mean "italic"?`},
			{`"bold"`, `"futureMark"`, `"futureMark"`, `unknown enabledMarks value "futureMark"`},
			{`"table"`, `"futureNode"`, `"futureNode"`, `unknown enabledNodeTypes value "futureNode"`},
			{`"sumi"`, `"squ"`, `"squ"`, `unsupported regexp flag 'q' (supported: i, m, s, u, g)`},
			{`\"message\"`, `\"image/png\"`, `"{\"linkMimetypeGroup\":[\"image/png\"]}"`, `unknown linkMimetypeGroup value "image/png" (at "/linkMimetypeGroup/0")`},
		}
		source := original
		spans := map[string]string{}
		for _, c := range changes {
			source = replaceOnce(t, source, c.from, c.to)
			spans[c.message] = c.span
		}
		writeFile(t, main, source)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "main.tf", source, spans)
		writeFile(t, main, original)
		lint(t, root)
	})

	t.Run("converted validation elements", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		control := readFile(t, main)
		source := replaceOnce(t, control, "validations = local.rules", "validations = [true]")
		source = replaceOnce(t, source, `["{\"linkMimetypeGroup\":[\"message\"]}"]`, "[42]")
		writeFile(t, main, source)
		validation := command(t, root, 1, "terraform", "validate", "-json")
		if strings.Count(string(validation), "Invalid Content Type JSON object") != 2 {
			t.Fatalf("expected the provider to reject both JSON scalars: %s", validation)
		}
		lintSpans(t, root, "main.tf", source, map[string]string{
			"validation must be object (got boolean)": "true",
			"validation must be object (got number)":  "42",
		})
		writeFile(t, main, control)
		lint(t, root)
	})

	t.Run("module validation lists", testModuleValidationLists)
	t.Run("sensitivity round trip", testSensitivityRoundTrip)
	t.Run("partial sequences", testPartialSequences)
	t.Run("filtered row selections", testFilteredRowSelections)
	t.Run("mapped mandatory members", testMappedMembers)
	t.Run("compact partial strings", testCompactPartialStrings)
	t.Run("string set operations", testStringSetOperations)
	t.Run("finite set predicates", testFiniteSetPredicates)
	t.Run("intermediate group", testIntermediateGroup)
	t.Run("coalescelist", testCoalescelist)
	t.Run("shared fallback", testFallback)
	t.Run("zipmap", testZipmap)
	t.Run("scoped validation placements", testScopedValidationPlacements)
	t.Run("chunklist", testChunklist)
	t.Run("singleton set", testSingletonSet)
	t.Run("sequence operations", testSequenceOperations)
	t.Run("partial JSON sequences", testPartialJSONSequences)
	t.Run("conditional agreement", testConditionalAgreement)
	t.Run("conditional selector contexts", testConditionalSelectorContexts)
	t.Run("validation use sites", testValidationUseSites)
	t.Run("bound and source use sites", testBoundAndSourceUseSites)
	t.Run("shared local", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		src := readFile(t, main) + `
resource "contentful_content_type" "other" {
  provider        = cms.editor
  content_type_id = "other"
  space_id        = "example"
  environment_id  = "master"
  name            = "Other article"
  description     = "A second consumer of the same field definition"
  display_field   = "body"
  fields          = [local.rich_field]
}
`
		writeFile(t, main, replaceOnce(t, src, `"bold"`, `"futureMark"`))
		command(t, root, 0, "terraform", "validate")
		lint(t, root, `"futureMark"`)
		writeFile(t, main, replaceOnce(t, src, "jsonencode(local.formatting)", `"{\"enabledMarks\":[\"futureMark\",\"futureMark\"]}"`))
		lint(t, root, `"/enabledMarks/0"`, `"/enabledMarks/1"`)
		writeFile(t, main, src)
		lint(t, root)
	})
	t.Run("item context and bounds", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		src := replaceOnce(t, readFile(t, main), "size = { min = 1 }", "size = { min = 5, max = 1 }")
		writeFile(t, main, replaceOnce(t, src, `\"linkMimetypeGroup\":[\"message\"]`, `\"linkContentType\":[\"author\"]`))
		lint(t, root, "size.max must be at least min", `linkContentType does not apply to Link to Asset (at "/linkContentType")`)
		writeFile(t, main, replaceOnce(t, readFile(t, main), `type        = "Link"`, "type        = var.mark"))
		lint(t, root, "size.max must be at least min", `linkContentType does not apply to link_type Asset (at "/linkContentType")`)
		corrected := replaceOnce(t, src, "size = { min = 5, max = 1 }", "size = { min = 1, max = 5 }")
		writeFile(t, main, replaceOnce(t, corrected, `type        = "Link"`, "type        = var.mark"))
		lint(t, root)
	})
	t.Run("field-only selectors on Array items", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		const original = `["{\"linkMimetypeGroup\":[\"message\"]}"]`
		const fieldRules = `[
          jsonencode({ enabledMarks = ["italic"] }),
          jsonencode({ enabledNodeTypes = ["embedded-resource-block"] }),
          jsonencode({ range = { min = 1 } }),
          jsonencode({ dateRange = { min = "2020" } }),
          jsonencode({ nodes = {} }),
        ]`
		base := replaceOnce(t, readFile(t, main), "        link_type   = \"Asset\"\n", "")
		for _, tc := range []struct{ typ, context string }{
			{"var.mark", "Array items"},
			{`"RichText"`, "RichText Array items"},
		} {
			source := replaceOnce(t, base, `type        = "Link"`, "type        = "+tc.typ)
			source = replaceOnce(t, source, original, fieldRules)
			writeFile(t, main, source)
			command(t, root, 0, "terraform", "validate")
			want := map[string]string{}
			for _, selector := range []string{"enabledMarks", "enabledNodeTypes", "range", "dateRange", "nodes"} {
				want[selector+" does not apply to "+tc.context] = selector
			}
			lintSpans(t, root, "main.tf", source, want)
		}
		symbolRules := `[jsonencode({ in = ["blue"] }), jsonencode({ size = { min = 1 } })]`
		for _, typ := range []string{"var.mark", `"Symbol"`} {
			source := replaceOnce(t, base, `type        = "Link"`, "type        = "+typ)
			writeFile(t, main, replaceOnce(t, source, original, symbolRules))
			command(t, root, 0, "terraform", "validate")
			lint(t, root)
		}
	})

	t.Run("provider binding", testProviderBinding)

	t.Run("serialized values", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		writeFile(t, main, replaceOnce(t, readFile(t, main), "var.serialized,", `"[", "null", "[]",`))
		lint(t, root, "valid JSON", "got null", "got array")
	})

	t.Run("raw and Terraform numeric precision", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		control := readFile(t, main)
		aboveOne := "1." + strings.Repeat("0", 199) + "1"
		raw := strconv.Quote(`{"size":{"min":` + aboveOne + `,"max":1}}`)
		// Terraform rounds the numeric HCL literal to 1 before jsonencode.
		native := "jsonencode({size={min=" + aboveOne + ",max=1}})"
		source := replaceOnce(t, control, "var.serialized,", raw+", "+native+",")
		writeFile(t, main, source)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "main.tf", source, map[string]string{
			`size.min must be a nonnegative integer (at "/size/min")`: raw,
		})
		writeFile(t, main, replaceOnce(t, source, raw, strconv.Quote(`{"size":{"min":1,"max":1}}`)))
		lint(t, root)
	})

	t.Run("duplicate members", testDuplicateMembers)
	t.Run("distinct JSON names", testDistinctJSONNames)

	t.Run("sensitive object keys", testSensitiveObjectKeys)
	t.Run("protected decisions", testProtectedDecisions)

	t.Run("static local selection", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		control := readFile(t, main)
		source := control + `
locals {
  object_rules = {
    "0" = jsonencode({ enabledMarks = [var.mark, "objectString"] })
    "1" = jsonencode({ enabledMarks = [var.mark, "objectNumber"] })
    "2" = jsonencode({ enabledMarks = [var.mark, "objectAlias"] })
  }
  object_alias = local.object_rules
  tuple_rules = [
    jsonencode({ enabledMarks = [var.mark, "tupleNumber"] }),
    jsonencode({ enabledMarks = [var.mark, "tupleString"] }),
  ]
  grouped_map = ({
    direct = jsonencode({ enabledMarks = [var.mark, "groupedMap"] })
    alias  = jsonencode({ enabledMarks = [var.mark, "groupedAlias"] })
    parens = jsonencode({ enabledMarks = [var.mark, "relativeTraversal"] })
  })
  grouped_alias = (local.grouped_map)
  grouped_list  = ([{ body = jsonencode({ enabledMarks = [var.mark, "groupedList"] }) }])
  partial_rule  = { enabledMarks = [var.mark, "coreRule"] }
  core_rule     = core::jsonencode(local.partial_rule)
}
`
		selections := []struct{ expr, mark string }{
			{`local.object_rules["0"]`, "objectString"},
			{"local.object_rules[1]", "objectNumber"},
			{"local.tuple_rules[0]", "tupleNumber"},
			{`local.tuple_rules["1"]`, "tupleString"},
			{"local.object_alias[2]", "objectAlias"},
			{"local.core_rule", "coreRule"},
			{"local.grouped_map.direct", "groupedMap"},
			{"local.grouped_list[0].body", "groupedList"},
			{"local.grouped_alias.alias", "groupedAlias"},
			{"(local.grouped_map).parens", "relativeTraversal"},
		}
		var exprs []string
		want := map[string]string{}
		for _, selection := range selections {
			exprs = append(exprs, selection.expr)
			span := strconv.Quote(selection.mark)
			want["unknown enabledMarks value "+span] = span
		}
		source = replaceOnce(t, source, "validations = local.rules", "validations = ["+strings.Join(exprs, ", ")+"]")
		writeFile(t, main, source)
		command(t, root, 0, "terraform", "validate")
		lintSpans(t, root, "main.tf", source, want)
		for _, span := range want {
			source = replaceOnce(t, source, span, `"italic"`)
		}
		writeFile(t, main, source)
		lint(t, root)
		t.Run("JSON local members", func(t *testing.T) {
			path := filepath.Join(root, "locals.tf.json")
			jsonLocals := `{"locals": {
  "active": "italic",
  "marks": {"literal": "local.active", "interpolated": "${local.active}"}
}}`
			writeFile(t, path, jsonLocals)
			source := replaceOnce(t, control, "validations = local.rules",
				`validations = [jsonencode({ enabledMarks = [(local.marks).literal, (local.marks).interpolated] })]`)
			writeFile(t, main, source)
			command(t, root, 0, "terraform", "validate")
			lintSpans(t, root, "locals.tf.json", jsonLocals, map[string]string{
				`unknown enabledMarks value "local.active"`: `"local.active"`,
			})
			writeFile(t, path, replaceOnce(t, jsonLocals, `"local.active"`, `"italic"`))
			lint(t, root)
		})
	})

	t.Run("numeric object key", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		src := readFile(t, main)
		writeFile(t, main, replaceOnce(t, src, "var.serialized,", "jsonencode({ (17) = true }),"))
		command(t, root, 0, "terraform", "validate")
		lint(t, root, `selector "17"`)
		writeFile(t, main, src)
		lint(t, root)
	})

	t.Run("Compose ordinary writes", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		src := replaceOnce(t, readFile(t, main), `link_type   = "Asset"`, `link_type   = "Entry"`)
		src = replaceOnce(t, src, `\"linkMimetypeGroup\":[\"message\"]`, `\"relationshipType\":[\"Composition\"]`)
		writeFile(t, main, src)
		command(t, root, 0, "terraform", "validate")
		lint(t, root, `relationshipType requires the Compose assembly-types header (at "/relationshipType")`)
		writeFile(t, main, replaceOnce(t, src, "relationshipType", "linkContentType"))
		lint(t, root)
	})

	t.Run("resource node dependencies", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		src := readFile(t, main)
		const names = `["embedded-resource-block", "embedded-resource-inline", "resource-hyperlink", "resource-hyperlink"]`
		first := "jsonencode({ enabledNodeTypes = " + names + " })"
		use := func(rules string) {
			writeFile(t, main, replaceOnce(t, src, "validations = local.rules", "validations = ["+rules+"]"))
		}
		use(first)
		var missing []string
		for _, name := range []string{"embedded-resource-block", "embedded-resource-inline", "resource-hyperlink"} {
			missing = append(missing, "nodes."+name+".allowedResources")
		}
		lint(t, root, missing...)
		use(first + ", var.serialized")
		lint(t, root)
		use(first + ", jsonencode({ nodes = { for name in toset(" + names + `) : name => {
  validations = [{ linkContentType = ["user-defined!"] }]
  allowedResources = [{ type = "Contentful:Entry", source = "crn:contentful:::content:spaces/foreign", contentTypes = ["user-defined!"] }]
} } })`)
		lint(t, root)
	})

	t.Run("resource instances", func(t *testing.T) {
		root := fixture(t)
		main := filepath.Join(root, "main.tf")
		control := readFile(t, main) + `
variable "space_ids" {
  type    = list(string)
  default = []
}

variable "instances" {
  type = number
}

resource "contentful_content_type" "optional" {
  provider        = cms.editor
  count           = length(var.space_ids)
  space_id        = var.space_ids[0]
  environment_id  = "master"
  content_type_id = "optional"
  name            = "Optional"
  description     = "Created if a space is supplied"
  display_field   = "title"
  fields = [{
    id = "title", name = "Title", type = "Symbol", localized = false, required = true
    validations = [jsonencode({ unique = "optional rule" })]
  }]
}
`
		for _, tc := range []struct {
			meta    string
			inspect bool
		}{
			{"count = length(var.space_ids)", false},
			{"count = sensitive(length(var.space_ids))", false},
			{"for_each = {}", false},
			{"for_each = tomap({})", false},
			{"for_each = toset(var.space_ids)", false},
			{"count = var.instances", true},
		} {
			t.Run(tc.meta, func(t *testing.T) {
				config := replaceOnce(t, control, "count           = length(var.space_ids)", tc.meta)
				if !tc.inspect {
					config = replaceOnce(t, config, `"optional rule"`, `var.space_ids[0] == "required"`)
				}
				source := replaceOnce(t, config, `"italic"`, `"itlaic"`)
				writeFile(t, main, source)
				command(t, root, 0, "terraform", "validate")
				want := map[string]string{`unknown enabledMarks value "itlaic"; did you mean "italic"?`: `"itlaic"`}
				if tc.inspect {
					want["unique must be boolean (got string)"] = `"optional rule"`
					config = replaceOnce(t, config, `"optional rule"`, "true")
				}
				lintSpans(t, root, "main.tf", source, want)
				writeFile(t, main, config)
				lint(t, root)
			})
		}
	})

	t.Run("instance expressions", testInstanceExpressions)
	t.Run("escaped arguments", testEscapedArguments)
	t.Run("resource node sources", testResourceNodeSources)
	t.Run("portal and Terraform JSON", testPortal)
	t.Run("companion plugin", func(t *testing.T) {
		generic := os.Getenv("PROVIDER_SCHEMA_PLUGIN")
		if generic == "" {
			t.Skip("set PROVIDER_SCHEMA_PLUGIN to run both plugins")
		}
		exe, err := os.ReadFile(generic)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(plugins, "tflint-ruleset-provider-schema"+suffix), exe, 0o700); err != nil {
			t.Fatal(err)
		}
		root := fixture(t)
		config := filepath.Join(root, ".tflint.hcl")
		writeFile(t, config, readFile(t, config)+"\n"+`plugin "provider-schema" { enabled = true }`)
		main := filepath.Join(root, "main.tf")
		control := readFile(t, main)
		src := replaceOnce(t, control, `"bold"`, `"futureMark"`)
		src = replaceOnce(t, src, `id          = "title"`, "misspelled = true\n      "+`id          = "title"`)
		writeFile(t, main, src)
		spans := map[string]string{domainRule: `"futureMark"`, "provider_schema_discarded_object_attribute": "misspelled"}
		for _, i := range lintIssues(t, root, 2) {
			span, ok := spans[i.Rule.Name]
			if !ok || i.Rule.Severity != "error" {
				t.Fatalf("unexpected finding: %+v", i)
			}
			checkSpan(t, i.Range, "main.tf", src, span)
			delete(spans, i.Rule.Name)
		}
		if len(spans) > 0 {
			t.Fatalf("missing findings: %v", spans)
		}
		writeFile(t, main, control)
		lint(t, root)
	})
}

type portalField struct {
	Type             string
	Required         bool
	LinkType         string
	Validations      []json.RawMessage
	Items            *portalField
	AllowedResources []struct {
		Source       string
		ContentTypes []string
	}
}

// Project the recorded CMA fields onto v0.3.1's wire format without rewriting
// any validation object through the lint contract being tested.
func (field portalField) terraform() map[string]any {
	rules := make([]string, 0, len(field.Validations))
	for _, raw := range field.Validations {
		rules = append(rules, string(raw))
	}
	result := map[string]any{"type": field.Type, "validations": rules}
	if field.LinkType != "" {
		result["link_type"] = field.LinkType
	}
	if field.Items != nil {
		result["items"] = field.Items.terraform()
	}
	if len(field.AllowedResources) > 0 {
		var allowed []map[string]any
		for _, r := range field.AllowedResources {
			allowed = append(allowed, map[string]any{"contentful_entry": map[string]any{"source": r.Source, "content_types": r.ContentTypes}})
		}
		result["allowed_resources"] = allowed
	}
	return result
}

func testPortal(t *testing.T) {
	root := fixture(t)
	writeFile(t, filepath.Join(root, "marks.tf"), `locals { optional_marks = var.mark == "on" ? ["bold"] : [] }`)
	var sample map[string]portalField
	if err := json.Unmarshal([]byte(readFile(t, "testdata/portal.json")), &sample); err != nil {
		t.Fatal(err)
	}
	if len(sample) != 14 {
		t.Fatalf("got %d portal projections, want 14", len(sample))
	}
	var fields []map[string]any
	for _, name := range slices.Sorted(maps.Keys(sample)) {
		field := sample[name].terraform()
		field["id"], field["name"], field["required"], field["localized"] = name, name, sample[name].Required, false
		fields = append(fields, field)
	}
	rich := map[string]any{"id": "probe", "name": "Probe", "type": "RichText", "required": false, "localized": false}
	fields = append(fields, rich)
	body := map[string]any{"provider": "cms.editor", "space_id": "example", "environment_id": "master", "content_type_id": "portal", "name": "Portal", "description": "Fixtures", "display_field": "title", "fields": fields}
	doc := map[string]any{"resource": map[string]any{"contentful_content_type": map[string]any{"portal": body}}}
	for _, tc := range []struct{ value, message string }{
		{`${var.serialized}`, ""},
		{`{"enabledMarks":["futureMark"]}`, `"/enabledMarks/0"`},
		{`${jsonencode({enabledMarks = [var.mark, "itlaic"]})}`, `unknown enabledMarks value "itlaic"; did you mean "italic"? (at "/enabledMarks/1")`},
		{`${jsonencode({enabledMarks = concat(local.optional_marks, ["jsonTypo"])})}`, `unknown enabledMarks value "jsonTypo" (at "/enabledMarks")`},
		{`jsonencode({enabledMarks = ["italic"]})`, "valid JSON"},
	} {
		rich["validations"] = []string{tc.value}
		data, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(root, "portal.tf.json"), string(data))
		if tc.message == "" {
			command(t, root, 0, "terraform", "validate")
			lint(t, root)
			continue
		}
		quoted, err := json.Marshal(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range lint(t, root, tc.message) {
			checkSpan(t, i.Range, "portal.tf.json", string(data), string(quoted))
		}
	}
}
