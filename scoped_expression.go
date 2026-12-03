package main

import (
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	hcljson "github.com/hashicorp/hcl/v2/json"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// unobservedInput distinguishes a missing SDK binding from an explicitly
// protected result. Its value or selection cannot establish a diagnostic.
type unobservedInput struct{}

// An unexpanded expression belongs to the host's module scope. Only expressions
// that actually reference a bound iterator need a local HCL evaluation context.
func (a *expressionReader) scopedContext(e hcl.Expression, nativeRefs bool) (*hcl.EvalContext, bool) {
	variables := map[string]cty.Value{}
	members := map[string]map[string]cty.Value{}
	for _, ref := range e.Variables() {
		root := ref.RootName()
		if b, ok := a.scope[root]; ok {
			variables[root] = b
			continue
		}
		if len(ref) < 2 {
			return nil, false
		}
		attr, ok := ref[1].(hcl.TraverseAttr)
		if !ok {
			return nil, false
		}
		if members[root] == nil {
			members[root] = map[string]cty.Value{}
		}
		if _, found := members[root][attr.Name]; found {
			continue
		}
		v := cty.DynamicVal
		if !nativeRefs {
			// An embedded reference has no addressable SDK source. The caller
			// may have marked it even when the module declaration did not.
			v = v.Mark(unobservedInput{})
		}
		switch {
		case root == "local" && a.locals[attr.Name] != nil:
			v = a.moduleValue(a.locals[attr.Name])
		case nativeRefs && root != "data" && root != "ephemeral":
			// Native traversal ranges are original source accepted by the SDK.
			tr := ref[:2]
			v = a.moduleValue(&hclsyntax.ScopeTraversalExpr{Traversal: tr, SrcRange: tr.SourceRange()})
		}
		members[root][attr.Name] = v
	}
	for root, attrs := range members {
		variables[root] = cty.ObjectVal(attrs)
	}
	public := true
	for name, v := range variables {
		if !v.ContainsMarked() {
			continue
		}
		_, marks := v.UnmarkDeep()
		delete(marks, unobservedInput{})
		if len(marks) > 0 {
			public = false
		}
		// An operation such as can or an object index can discard a mark.
		// Keep public siblings, but withhold the underlying protected input.
		masked, err := cty.Transform(v, func(_ cty.Path, elem cty.Value) (cty.Value, error) {
			if elem.IsMarked() {
				return cty.UnknownVal(elem.Type()).WithMarks(elem.Marks()), nil
			}
			return elem, nil
		})
		if err != nil {
			return nil, false
		}
		variables[name] = masked
	}
	return &hcl.EvalContext{Variables: variables, Functions: a.functions(e)}, public
}

func (a *expressionReader) inScope(e hcl.Expression, bound boundValue) (cty.Value, hcl.Diagnostics) {
	ctx, public := a.scopedContext(e, !hcljson.IsJSONExpression(e))
	if ctx == nil {
		return cty.DynamicVal, nil
	}
	var host cty.Value
	if public && bound != nil {
		host = bound()
		if host != cty.NilVal && (host.IsWhollyKnown() || host.IsMarked()) {
			return host, nil
		}
	}
	v, d := e.Value(ctx)
	if host != cty.NilVal && host.IsKnown() && (d.HasErrors() || !v.IsKnown() && !v.IsMarked()) {
		return host, nil
	}
	if d.HasErrors() {
		return cty.DynamicVal, d
	}
	return v, nil
}

func (a *expressionReader) effective(e hcl.Expression, bound boundValue) cty.Value {
	if a.scope.dependsOn(e) {
		v, diags := a.inScope(e, bound)
		if diags.HasErrors() && a.err == nil {
			a.err = diags
		}
		return v
	}
	return a.evaluate(e)
}

func (a *expressionReader) selectedBranch(e *hclsyntax.ConditionalExpr, bound boundValue) hcl.Expression {
	test, err := convert.Convert(a.evaluate(e.Condition), cty.Bool)
	if err != nil || test.IsMarked() || !test.IsKnown() || test.IsNull() {
		return nil
	}
	branch := e.FalseResult
	if test.True() {
		branch = e.TrueResult
	}
	// HCL may convert the selected value when unifying the arms.
	result := a.effective(e, bound)
	if !result.IsMarked() && result.Type().Equals(a.evaluate(branch).Type()) {
		return branch
	}
	return nil
}
