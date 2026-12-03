package main

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/hashicorp/hcl/v2"
	tfaddr "github.com/hashicorp/terraform-registry-address"
	"github.com/terraform-linters/tflint-plugin-sdk/hclext"
	tfmarks "github.com/terraform-linters/tflint-plugin-sdk/terraform/lang/marks"
	"github.com/terraform-linters/tflint-plugin-sdk/tflint"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

const (
	providerAddress = "registry.terraform.io/cysp/contentful"
	resourceName    = "contentful_content_type"
)

type validationRule struct{ tflint.DefaultRule }

func (*validationRule) Name() string { return "contentful_content_type_field_validation" }
func (*validationRule) Link() string {
	return "https://github.com/cysp/tflint-ruleset-contentful/blob/main/docs/validations.md"
}
func (*validationRule) Enabled() bool             { return true }
func (*validationRule) Severity() tflint.Severity { return tflint.ERROR }

func (r *validationRule) Check(runner tflint.Runner) error {
	opts := &tflint.GetModuleContentOption{ExpandMode: tflint.ExpandModeNone}
	resources, err := runner.GetResourceContent(resourceName, &hclext.BodySchema{}, opts)
	if err != nil || len(resources.Blocks) == 0 {
		return err
	}
	sources, err := readModuleSources(runner)
	if err != nil {
		return err
	}
	module, err := runner.GetModuleContent(&hclext.BodySchema{Blocks: []hclext.BlockSchema{
		{Type: "locals", Body: &hclext.BodySchema{Mode: hclext.SchemaJustAttributesMode}},
	}}, opts)
	if err != nil {
		return err
	}
	reader := expressionReader{runner: runner, locals: map[string]hcl.Expression{}}
	for _, block := range module.Blocks {
		for name, attr := range block.Body.Attributes {
			reader.locals[name] = attr.Expr
		}
	}
	var findings diagnostics
	for _, block := range resources.Blocks {
		resource := sources.resources[block.Labels[1]]
		name := resourceProvider(resource["provider"])
		fields := resource["fields"]
		if fields == nil || !reader.usesContentful(sources.requirements[name]) {
			continue
		}
		if hasNoInstances(runner, resource) {
			continue
		}
		list := reader.read(fields.Expr, fieldList)
		spaceID := sync.OnceValue(func() string {
			if attr := resource["space_id"]; attr != nil {
				return reader.read(attr.Expr, jsonValue).str
			}
			return ""
		})
		for i := range list.elements {
			findings.checkField(list.placedElement(i), spaceID)
		}
	}
	if reader.err != nil {
		return reader.err
	}
	// Multiple fields can reference the same local. Emit a given finding once
	// at its authored location, retaining distinct context errors there.
	emitted := map[issue]bool{}
	for _, issue := range findings {
		if emitted[issue] {
			continue
		}
		emitted[issue] = true
		if err := runner.EmitIssue(r, issue.description(), issue.at.Range); err != nil {
			return err
		}
	}
	return nil
}

// Inspect authored expressions for an unknown instance count. Only a known
// zero or a known empty for_each collection makes the whole body unreachable.
func hasNoInstances(runner tflint.Runner, attrs hclext.Attributes) bool {
	if count := attrs["count"]; count != nil {
		var v cty.Value
		if err := runner.EvaluateExpr(count.Expr, &v, nil); err != nil {
			return false
		}
		// Terraform accepts sensitive counts and converts numeric strings. An
		// ephemeral count cannot determine persistent resource instances.
		n, err := convert.Convert(v, cty.Number)
		return err == nil && (n.RawEquals(cty.Zero) || n.RawEquals(cty.Zero.Mark(tfmarks.Sensitive)))
	}
	if each := attrs["for_each"]; each != nil {
		var v cty.Value
		if err := runner.EvaluateExpr(each.Expr, &v, nil); err != nil || v.IsMarked() || !v.IsKnown() || v.IsNull() {
			return false
		}
		ty := v.Type()
		return (ty.IsMapType() || ty.IsObjectType() || ty.IsSetType()) && v.LengthInt() == 0
	}
	return false
}

type moduleSources struct {
	requirements hclext.Attributes
	resources    map[string]hclext.Attributes
}

func providerArgumentSchema(attrs []hclext.AttributeSchema) *hclext.BodySchema {
	return &hclext.BodySchema{
		Attributes: attrs,
		Blocks:     []hclext.BlockSchema{{Type: "_", Body: &hclext.BodySchema{Attributes: attrs}}},
	}
}

// Terraform merges provider requirements and provider arguments individually.
// It unwraps each resource's _ block before merging override files, whereas
// TFLint replaces nested blocks of the same type during its merge.
func readModuleSources(runner tflint.Runner) (moduleSources, error) {
	sources := moduleSources{requirements: hclext.Attributes{}, resources: map[string]hclext.Attributes{}}
	files, err := runner.GetFiles()
	if err != nil {
		return sources, err
	}
	var primary, overrides []string
	for _, path := range slices.Sorted(maps.Keys(files)) {
		if isOverrideFile(path) {
			overrides = append(overrides, path)
		} else {
			primary = append(primary, path)
		}
	}
	headers := &hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{
		{Type: "terraform"}, {Type: "resource", LabelNames: []string{"type", "name"}},
	}}
	requirements := &hclext.BodySchema{Blocks: []hclext.BlockSchema{
		{Type: "required_providers", Body: &hclext.BodySchema{Mode: hclext.SchemaJustAttributesMode}},
	}}
	args := providerArgumentSchema([]hclext.AttributeSchema{{Name: "space_id"}, {Name: "fields"}})
	args.Attributes = slices.Concat(args.Attributes, []hclext.AttributeSchema{{Name: "provider"}, {Name: "count"}, {Name: "for_each"}})
	for _, path := range append(primary, overrides...) {
		content, _, diags := files[path].Body.PartialContent(headers)
		if diags.HasErrors() {
			return sources, diags
		}
		for _, block := range content.Blocks {
			switch block.Type {
			case "terraform":
				required, diags := hclext.PartialContent(block.Body, requirements)
				if diags.HasErrors() {
					return sources, diags
				}
				for _, r := range required.Blocks {
					maps.Copy(sources.requirements, r.Body.Attributes)
				}
			case "resource":
				if block.Labels[0] != resourceName {
					continue
				}
				body, diags := hclext.PartialContent(block.Body, args)
				if diags.HasErrors() {
					return sources, diags
				}
				for _, escaped := range body.Blocks {
					maps.Copy(body.Attributes, escaped.Body.Attributes)
				}
				name := block.Labels[1]
				if isOverrideFile(path) {
					if r, ok := sources.resources[name]; ok {
						maps.Copy(r, body.Attributes)
					}
				} else {
					sources.resources[name] = body.Attributes
				}
			}
		}
	}
	return sources, nil
}

func isOverrideFile(path string) bool {
	base := strings.TrimSuffix(filepath.Base(path), ".json")
	return base == "override.tf" || strings.HasSuffix(base, "_override.tf")
}

func (a *expressionReader) usesContentful(requirement *hclext.Attribute) bool {
	if requirement == nil {
		return false
	}
	pairs, _ := hcl.ExprMap(requirement.Expr)
	for _, pair := range pairs {
		if literalString(pair.Key) == "source" {
			addr, err := tfaddr.ParseProviderSource(a.read(pair.Value, jsonValue).str)
			return err == nil && addr.String() == providerAddress
		}
	}
	return false
}

func resourceProvider(attr *hclext.Attribute) string {
	if attr == nil {
		return "contentful"
	}
	if tr, diags := hcl.AbsTraversalForExpr(attr.Expr); !diags.HasErrors() {
		return tr.RootName()
	}
	// Terraform accepts a quoted legacy provider reference.
	name, _, _ := strings.Cut(literalString(attr.Expr), ".")
	return name
}

func literalString(e hcl.Expression) string {
	v, d := e.Value(nil)
	if d.HasErrors() || !v.IsKnown() || v.IsNull() || v.Type() != cty.String {
		return ""
	}
	return v.AsString()
}
