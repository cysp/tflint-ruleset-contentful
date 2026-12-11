package main

import (
	"errors"
	"maps"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function"
)

// Only the guard over a concrete sampled local gains one. Other speculative
// consumers keep their existing function and public-source policies.
var filteredGuardFunctions = func() map[string]function.Function {
	f := maps.Clone(pureFunctions)
	f["one"] = oneFunc()
	f["core::one"] = f["one"]
	return f
}()

// A guard can have a stable outcome while HCL converts a member of the
// selected arm after binding the input. Trace the source only when its known terms are stable and HCL
// can select between the arms without conversion.
func (a *expressionReader) filteredBranch(e *hclsyntax.ConditionalExpr) hcl.Expression {
	test := a.filteredCondition(e.Condition)
	if test == cty.NilVal {
		return nil
	}
	prior := a.err
	defer func() { a.err = prior }()
	left, right := a.ordinaryValue(e.TrueResult), a.ordinaryValue(e.FalseResult)
	if a.err != nil || !left.Type().Equals(right.Type()) {
		return nil
	}
	stable := func(arm hcl.Expression, observed cty.Value) bool {
		if observed.ContainsMarked() {
			return false
		}
		if observed.Type() == cty.String {
			// A supplied string, or JSON encoding of supplied terms, keeps
			// its type and can contain independently checkable members.
			expr, scope := a.localDefinition(arm)
			if arg := jsonEncodeArgument(expr); arg != nil {
				expr = arg
			}
			if a.suppliedTerm(expr, scope, map[hcl.Expression]bool{}) {
				return true
			}
		}
		return observed.IsWhollyKnown() && a.stableIterationSource(arm, observed.RawEquals)
	}
	if !stable(e.TrueResult, left) || !stable(e.FalseResult, right) {
		return nil
	}
	if test.True() {
		return e.TrueResult
	}
	return e.FalseResult
}

// When the host leaves a guard unknown, replay its single filtered local and
// the consuming expression with the same public Boolean bindings. Leaving other
// inputs to the ordinary evaluator avoids guessing at their values or errors.
func (a *expressionReader) filteredCondition(expr hcl.Expression) cty.Value {
	expr, scope := a.localDefinition(expr)
	name := ""
	for _, ref := range expr.Variables() {
		if len(ref) < 2 || ref.RootName() != "local" {
			return cty.NilVal
		}
		attr, ok := ref[1].(hcl.TraverseAttr)
		if !ok || name != "" && name != attr.Name {
			return cty.NilVal
		}
		name = attr.Name
	}
	if _, shadowed := scope["local"]; shadowed || a.locals[name] == nil || a.err != nil {
		return cty.NilVal
	}
	// A local's free variables always belong to module scope. This speculative
	// read must not introduce an error on a skipped branch.
	outer := a.scope
	a.scope = nil
	defer func() { a.scope, a.err = outer, nil }()
	f, _ := a.forSource(a.locals[name])
	if f == nil || f.CondExpr == nil || f.KeyExpr != nil {
		return cty.NilVal
	}
	budget := maxFilterTerms
	if a.iterationTerms(f.CollExpr, foldRowValues, &budget) == nil || a.err != nil {
		return cty.NilVal
	}
	// HCL can catch an unavailable function as an error in try or can.
	// Reject that guard before evaluating it with the scoped functions.
	if !callsImplemented(expr, filteredGuardFunctions) || !a.publicSources(expr, nil, map[string]bool{}, collectionInput) {
		return cty.NilVal
	}
	sample := a.sampleLocal(a.locals[name], map[hcl.Expression]*sampledLocal{})
	if sample == nil || a.err != nil {
		return cty.NilVal
	}
	result := cty.NilVal
	ctx := &hcl.EvalContext{Variables: map[string]cty.Value{}, Functions: filteredGuardFunctions}
	for _, local := range sample.values {
		ctx.Variables["local"] = cty.ObjectVal(map[string]cty.Value{name: local})
		v, d := expr.Value(ctx)
		if d.HasErrors() || !v.IsWhollyKnown() || v.ContainsMarked() {
			return cty.NilVal
		}
		test, err := convert.Convert(v, cty.Bool)
		if err != nil || test.IsNull() || result != cty.NilVal && !result.RawEquals(test) {
			return cty.NilVal
		}
		result = test
	}
	return result
}

// Terraform's one returns the sole member or a null of the element type.
// An empty tuple has no element type. The type of a longer tuple alone can
// rule it out even when a member is unknown.
func oneFunc() function.Function {
	invalidCollection := errors.New("one requires a list, set or tuple of zero or one elements")
	return function.New(&function.Spec{
		Params: []function.Parameter{{Name: "collection", Type: cty.DynamicPseudoType}},
		Type: func(args []cty.Value) (cty.Type, error) {
			ty := args[0].Type()
			if ty.IsListType() || ty.IsSetType() {
				return ty.ElementType(), nil
			}
			if ty.IsTupleType() {
				switch ty.Length() {
				case 0:
					return cty.DynamicPseudoType, nil
				case 1:
					return ty.TupleElementType(0), nil
				}
			}
			return cty.NilType, invalidCollection
		},
		Impl: func(args []cty.Value, ty cty.Type) (cty.Value, error) {
			v := args[0]
			if !v.Length().IsKnown() {
				return cty.UnknownVal(ty), nil
			}
			switch v.LengthInt() {
			case 0:
				return cty.NullVal(ty), nil
			case 1:
				it := v.ElementIterator()
				it.Next()
				_, member := it.Element()
				return member, nil
			}
			return cty.NilVal, invalidCollection
		},
	})
}
