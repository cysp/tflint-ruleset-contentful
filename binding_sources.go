package main

import (
	"sync"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// Sample the enclosing collection once. Different iterations can keep different
// keys and values across the same outcomes.
func (a *expressionReader) bindingSelections(expr hcl.Expression, scope iterationScope) func([]sourceStep, cty.Value) bool {
	alternatives := sync.OnceValue(func() *sampledLocal {
		outer := a.scope
		a.scope = scope
		defer func() { a.scope = outer }()
		if sample := a.sampleInScope(expr, scope, map[hcl.Expression]*sampledLocal{}); sample != nil {
			if len(sample.values) == 0 {
				// An expression independent of lexical bindings can use the host,
				// including Terraform functions unavailable in the scoped context.
				v := a.ordinaryValue(expr)
				if !v.IsKnown() || v.IsNull() || v.IsMarked() || a.err != nil {
					return nil
				}
				sample.values = []cty.Value{v}
			}
			return sample
		}
		return a.partialBindingArms(expr, scope)
	})
	return func(steps []sourceStep, observed cty.Value) bool {
		if len(steps) == 0 {
			return false
		}
		sample := alternatives()
		if sample == nil {
			return false
		}
		for _, outcome := range sample.values {
			v := outcome
			for _, step := range steps {
				if !v.IsKnown() || v.IsMarked() || v.IsNull() {
					return false
				}
				if v.Type().IsSetType() {
					if !step.index.Type().Equals(v.Type().ElementType()) || !v.HasElement(step.index).RawEquals(cty.True) {
						return false
					}
					v = step.index
				} else {
					next, d := hcl.Index(v, step.index, nil)
					if d.HasErrors() {
						return false
					}
					v = next
					if step.selectKey {
						v = step.index
					}
				}
			}
			if !v.RawEquals(observed) {
				return false
			}
		}
		return true
	}
}

// A supplied public attribute can be unknown without changing its object's
// shape. Keep both conditional arms when no conditional type conversion can
// introduce a failure and constructing each arm is independently safe.
func (a *expressionReader) partialBindingArms(expr hcl.Expression, scope iterationScope) *sampledLocal {
	outer := a.scope
	a.scope = scope
	defer func() { a.scope = outer }()
	expr, a.scope = a.localDefinition(expr)
	e, ok := expr.(*hclsyntax.ConditionalExpr)
	if !ok || !a.publicSources(e.Condition, a.scope, map[string]bool{}, collectionInput) || !a.repeatableInputs(e.Condition) {
		return nil
	}
	validCondition := func(v cty.Value) bool {
		b, err := convert.Convert(v, cty.Bool)
		return err == nil && b.IsKnown() && !b.IsNull() && !b.IsMarked()
	}
	guards := a.sampleInScope(e.Condition, a.scope, map[hcl.Expression]*sampledLocal{})
	if guards == nil {
		return nil
	}
	if len(guards.values) == 0 && !validCondition(a.ordinaryValue(e.Condition)) {
		return nil
	}
	for _, v := range guards.values {
		if !validCondition(v) {
			return nil
		}
	}
	checked := map[hcl.Expression]bool{}
	values := make([]cty.Value, 0, 2)
	for _, arm := range []hcl.Expression{e.TrueResult, e.FalseResult} {
		if !a.suppliedTerm(arm, a.scope, checked) {
			return nil
		}
		v := a.ordinaryValue(arm)
		if !v.IsKnown() || v.IsNull() || v.IsMarked() || v.Type().HasDynamicTypes() {
			return nil
		}
		values = append(values, v)
	}
	if !values[0].Type().Equals(values[1].Type()) {
		return nil
	}
	return &sampledLocal{values: values}
}

// A supplied term is made from constants, public root inputs, or literal
// constructors with closed keys. Reading it cannot introduce an evaluation error.
func (a *expressionReader) suppliedTerm(expr hcl.Expression, scope iterationScope, locals map[hcl.Expression]bool) (safe bool) {
	if scope == nil {
		if known, seen := locals[expr]; seen {
			return known
		}
		locals[expr] = false
		defer func() { locals[expr] = safe }()
	}
	switch e := unwrapExpression(expr).(type) {
	case *hclsyntax.TupleConsExpr:
		for _, item := range e.Exprs {
			if !a.suppliedTerm(item, scope, locals) {
				return false
			}
		}
		return true
	case *hclsyntax.ObjectConsExpr:
		for _, item := range e.Items {
			if !closedWithoutCalls(item.KeyExpr) {
				return false
			}
			k, d := item.KeyExpr.Value(nil)
			if d.HasErrors() {
				return false
			}
			key, err := convert.Convert(k, cty.String)
			if err != nil || !key.IsKnown() || key.IsNull() || key.IsMarked() || !a.suppliedTerm(item.ValueExpr, scope, locals) {
				return false
			}
		}
		return true
	case *hclsyntax.ScopeTraversalExpr:
		ref := e.Traversal
		if _, shadowed := scope[ref.RootName()]; shadowed || len(ref) != 2 {
			return false
		}
		attr, ok := ref[1].(hcl.TraverseAttr)
		if !ok {
			return false
		}
		switch ref.RootName() {
		case "var":
			return a.rootVars[attr.Name].protection == publicInput
		case "local":
			source := a.locals[attr.Name]
			return source != nil && a.suppliedTerm(source, nil, locals)
		}
	default:
		if !closedWithoutCalls(expr) {
			return false
		}
		v, d := expr.Value(nil)
		return !d.HasErrors() && v.IsWhollyKnown() && !v.ContainsMarked()
	}
	return false
}

func closedWithoutCalls(expr hcl.Expression) bool {
	if len(expr.Variables()) != 0 {
		return false
	}
	closed := true
	visitFunctionCalls(expr, func(*hclsyntax.FunctionCallExpr) { closed = false })
	return closed
}
