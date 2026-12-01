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

type validationRule struct {
	tflint.DefaultRule
	selectionOnce sync.Once
	compatible    bool
	selectionErr  error
}

func (*validationRule) Name() string { return "contentful_content_type_field_validation" }
func (*validationRule) Link() string {
	return "https://github.com/cysp/tflint-ruleset-contentful/blob/main/docs/validations.md"
}
func (*validationRule) Enabled() bool             { return true }
func (*validationRule) Severity() tflint.Severity { return tflint.ERROR }

func (r *validationRule) Check(runner tflint.Runner) error {
	opts := &tflint.GetModuleContentOption{ExpandMode: tflint.ExpandModeNone}
	resources, err := runner.GetResourceContent(resourceName, &hclext.BodySchema{Attributes: []hclext.AttributeSchema{
		{Name: "provider"}, {Name: "count"}, {Name: "for_each"}, {Name: "space_id"}, {Name: "fields"},
	}}, opts)
	if err != nil || len(resources.Blocks) == 0 {
		return err
	}
	requirements, err := providerRequirements(runner)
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
		name := resourceProvider(block.Body.Attributes["provider"])
		fields := block.Body.Attributes["fields"]
		if fields == nil || !reader.usesContentful(requirements[name]) {
			continue
		}
		if hasNoInstances(runner, block.Body.Attributes) {
			continue
		}
		list := reader.read(fields.Expr, fieldList)
		if reader.err == nil && !slices.ContainsFunc(list.elements, hasValidation) {
			continue
		}
		r.selectionOnce.Do(func() { r.compatible, r.selectionErr = selectedRelease(runner) })
		if !r.compatible {
			return r.selectionErr
		}
		spaceID := sync.OnceValue(func() string {
			if attr := block.Body.Attributes["space_id"]; attr != nil {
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

func hasValidation(field value) bool {
	known := func(rule value) bool { return rule.kind != "" }
	if slices.ContainsFunc(field.get("validations").elements, known) {
		return true
	}
	typ := field.get("type").str
	return (typ == "" || typ == "Array") && slices.ContainsFunc(field.get("items").get("validations").elements, known)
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

// Terraform replaces each local provider declaration independently, processing
// overrides last in lexical order. TFLint's merged module content misses a
// required_providers block introduced in an override with no primary block.
func providerRequirements(runner tflint.Runner) (hclext.Attributes, error) {
	files, err := runner.GetFiles()
	if err != nil {
		return nil, err
	}
	schema := &hclext.BodySchema{Blocks: []hclext.BlockSchema{
		{Type: "terraform", Body: &hclext.BodySchema{Blocks: []hclext.BlockSchema{
			{Type: "required_providers", Body: &hclext.BodySchema{Mode: hclext.SchemaJustAttributesMode}},
		}}},
	}}
	primary, overrides := hclext.Attributes{}, hclext.Attributes{}
	for _, path := range slices.Sorted(maps.Keys(files)) {
		content, diags := hclext.PartialContent(files[path].Body, schema)
		if diags.HasErrors() {
			return nil, diags
		}
		dest := primary
		base := strings.TrimSuffix(filepath.Base(path), ".json")
		if base == "override.tf" || strings.HasSuffix(base, "_override.tf") {
			dest = overrides
		}
		for _, block := range content.Blocks {
			for _, required := range block.Body.Blocks {
				maps.Copy(dest, required.Body.Attributes)
			}
		}
	}
	maps.Copy(primary, overrides)
	return primary, nil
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
