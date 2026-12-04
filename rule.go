package main

import (
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/hashicorp/hcl/v2"
	tfaddr "github.com/hashicorp/terraform-registry-address"
	"github.com/terraform-linters/tflint-plugin-sdk/hclext"
	"github.com/terraform-linters/tflint-plugin-sdk/tflint"
	"github.com/zclconf/go-cty/cty"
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
		{Type: "variable", LabelNames: []string{"name"}, Body: &hclext.BodySchema{Attributes: []hclext.AttributeSchema{{Name: "sensitive"}, {Name: "ephemeral"}, {Name: "nullable"}}}},
	}}, opts)
	if err != nil {
		return err
	}
	path, err := runner.GetModulePath()
	if err != nil {
		return err
	}
	reader := expressionReader{runner: runner, files: sources.files, childModule: !path.IsRoot(), locals: map[string]hcl.Expression{}, rootVars: map[string]rootVariable{}}
	for _, block := range module.Blocks {
		if block.Type == "variable" {
			if path.IsRoot() {
				reader.rootVars[block.Labels[0]] = declaredRootVariable(block.Body.Attributes)
			}
			continue
		}
		for name, attr := range block.Body.Attributes {
			reader.locals[name] = attr.Expr
		}
	}
	bindings := expandedAttributes{reader: &reader}
	var findings []issue
	seen := map[issue]bool{}
	for _, block := range resources.Blocks {
		resource := sources.resources[block.Labels[1]]
		name := resourceProvider(resource.effective["provider"])
		fields := resource.effective["fields"]
		if fields == nil || !reader.usesContentful(sources.requirements[name]) {
			continue
		}
		space := resource.effective["space_id"]
		for instance := range reader.instances(resource.effective, fields, space) {
			reader.scope = instance.scope
			list := reader.readBound(fields.Expr, fieldList, bindings.attribute(resource, fields, instance.index))
			spaceID := sync.OnceValue(func() string {
				if space == nil {
					return ""
				}
				return reader.readBound(space.Expr, spaceIDAttribute, bindings.attribute(resource, space, instance.index)).str
			})
			var instanceFindings diagnostics
			instanceFindings.checkFields(list, spaceID)
			for _, diagnostic := range instanceFindings {
				finding := diagnostic.issue()
				if !seen[finding] {
					seen[finding] = true
					findings = append(findings, finding)
				}
			}
		}
		reader.scope = nil
	}
	if reader.err != nil {
		return reader.err
	}
	for _, issue := range findings {
		if err := runner.EmitIssue(r, issue.message, issue.at); err != nil {
			return err
		}
	}
	return nil
}

// Root inputs come from literals. Only their declarations can protect them.
type inputProtection int

const (
	opaqueInput inputProtection = iota
	sensitiveInput
	publicInput
)

type rootVariable struct {
	protection inputProtection
	nonNull    bool // TFLint can omit this refinement from an unknown root input.
}

func declaredRootVariable(attrs hclext.Attributes) rootVariable {
	decl := rootVariable{protection: publicInput}
	if nullable := attrs["nullable"]; nullable != nil {
		v, d := nullable.Expr.Value(nil)
		decl.nonNull = !d.HasErrors() && v.RawEquals(cty.False)
	}
	for _, name := range []string{"sensitive", "ephemeral"} {
		flag := attrs[name]
		if flag == nil {
			continue
		}
		v, d := flag.Expr.Value(nil)
		if d.HasErrors() {
			return rootVariable{}
		}
		if v.RawEquals(cty.False) {
			continue
		}
		if name != "sensitive" || !v.RawEquals(cty.True) {
			return rootVariable{}
		}
		decl.protection = sensitiveInput
	}
	return decl
}

type resourceSource struct {
	primary   hclext.Attributes
	effective hclext.Attributes
}

type moduleSources struct {
	files        map[string]*hcl.File
	requirements hclext.Attributes
	resources    map[string]resourceSource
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
	sources := moduleSources{requirements: hclext.Attributes{}, resources: map[string]resourceSource{}}
	files, err := runner.GetFiles()
	if err != nil {
		return sources, err
	}
	sources.files = files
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
						maps.Copy(r.effective, body.Attributes)
					}
				} else {
					sources.resources[name] = resourceSource{primary: body.Attributes, effective: maps.Clone(body.Attributes)}
				}
			}
		}
	}
	return sources, nil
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
