package main

import (
	"cmp"
	"maps"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// A public sequence may have an unknown length while every possible member is
// known. Map those members in their own scopes, including optional rows when
// checking whether an invalid lookup could prevent the comprehension returning.
func (a *expressionReader) projectPartialFor(e *hclsyntax.ForExpr) *forProjection {
	if e.KeyExpr != nil {
		return nil
	}
	outer, prior := a.scope, a.err
	defer func() { a.scope, a.err = outer, prior }()
	a.err = nil
	terms, ok := a.iterationTerms(e.CollExpr)
	if !ok || a.err != nil {
		return nil
	}
	// Resolve external references once. Only the variables introduced by this
	// comprehension change between rows, even if they shadow "local" or "each".
	public := func(cty.Value, hcl.Traversal) bool { return true }
	scope := make(iterationScope, len(outer)+2)
	maps.Copy(scope, outer)
	scope[e.ValVar] = binding{val: cty.DynamicVal, publicSource: public, source: e.CollExpr, outer: outer}
	if e.KeyVar != "" {
		scope[e.KeyVar] = binding{val: cty.UnknownVal(cty.Number).RefineNotNull(), publicSource: public, source: e.CollExpr, outer: outer}
	}
	a.scope = scope
	context := func(expr hclsyntax.Expression) *hcl.EvalContext {
		if !a.publicSources(expr, scope, map[string]bool{}, collectionInput) || !a.repeatableInputs(expr) {
			return nil
		}
		ctx, _ := a.scopedContext(expr, expr.Range().Filename != decodedTemplateFile)
		return ctx
	}
	body := context(e.ValExpr)
	if body == nil {
		return nil
	}
	var filter *hcl.EvalContext
	if e.CondExpr != nil {
		filter = context(e.CondExpr)
		if filter == nil {
			return nil
		}
	}
	result := &forProjection{}
	fixed := true
	for i, term := range terms {
		row := maps.Clone(scope)
		elem := row[e.ValVar]
		elem.val, elem.witness = term.member, term.source
		row[e.ValVar] = elem
		vars := map[string]cty.Value{e.ValVar: elem.val}
		if e.KeyVar != "" {
			index := row[e.KeyVar]
			if fixed {
				index.val = cty.NumberIntVal(int64(i))
			}
			vars[e.KeyVar], row[e.KeyVar] = index.val, index
		}
		optional := term.source == nil
		fixed = fixed && !optional
		if filter != nil {
			ctx := filter.NewChild()
			ctx.Variables = vars
			raw, diags := e.CondExpr.Value(ctx)
			cond, err := convert.Convert(raw, cty.Bool)
			if diags.HasErrors() || err != nil || cond.IsMarked() || cond.Range().CouldBeNull() {
				return nil
			}
			if !cond.IsKnown() {
				optional = true
			} else if !cond.True() {
				continue
			}
		}
		ctx := body.NewChild()
		ctx.Variables = vars
		v, diags := e.ValExpr.Value(ctx)
		if diags.HasErrors() || v.Type() == cty.DynamicPseudoType || v.ContainsMarked() ||
			!v.IsWhollyKnown() && !resolvedIterationIndex(e.ValExpr, ctx) {
			return nil
		}
		result.append(row, optional)
	}
	return result
}

// A known key into a known collection can select a partially known validation.
// An unresolved key or another unevaluated computation can still fail.
func resolvedIterationIndex(expr hcl.Expression, ctx *hcl.EvalContext) bool {
	if traversal, ok := unwrapExpression(expr).(*hclsyntax.RelativeTraversalExpr); ok {
		if !resolvedIterationIndex(traversal.Source, ctx) {
			return false
		}
		v, diags := traversal.Source.Value(ctx)
		for _, step := range traversal.Traversal {
			if diags.HasErrors() || !v.IsKnown() || v.IsMarked() || v.IsNull() {
				return false
			}
			v, diags = step.TraversalStep(v)
		}
		return !diags.HasErrors()
	}
	index, ok := unwrapExpression(expr).(*hclsyntax.IndexExpr)
	if !ok {
		return false
	}
	coll, d := index.Collection.Value(ctx)
	if d.HasErrors() || !coll.IsKnown() || coll.IsMarked() || coll.IsNull() {
		return false
	}
	key, d := index.Key.Value(ctx)
	return !d.HasErrors() && key.IsKnown() && !key.IsNull() && !key.IsMarked()
}

// Sort converts its members to strings. An unsorted sequence keeps the type
// Terraform produced at each nested concat and conditional.
func (a *expressionReader) iterationTerms(expr hcl.Expression) ([]filterTerm, bool) {
	outer := a.scope
	defer func() { a.scope = outer }()
	expr, a.scope = a.localDefinition(expr)
	budget := maxFilterTerms
	if source := a.setSource(expr, &budget); source.op != nil {
		if !source.ordered {
			return nil, false
		}
		members := a.publicSetMembers(source, &budget)
		if members == nil {
			return nil, false
		}
		terms := slices.Collect(maps.Values(members))
		sortIterationTerms(terms)
		return terms, true
	}
	if a.publicRepeatableValue(expr) == cty.NilVal {
		return nil, false
	}
	sorted := nativeCall(expr, "sort")
	if sorted != nil {
		if len(sorted.Args) != 1 {
			return nil, false
		}
		expr = sorted.Args[0]
	}
	input := filterInput{remaining: maxFilterTerms, allStrings: true, preserveTypes: sorted == nil}
	if !a.collectFilterInput(expr, jsonValue, &input) || input.nonprimitive {
		return nil, false
	}
	terms := input.terms
	if sorted != nil {
		if slices.ContainsFunc(terms, func(t filterTerm) bool { return t.key.null }) {
			return nil, false
		}
		sortIterationTerms(terms)
	}
	return terms, true
}

func sortIterationTerms(terms []filterTerm) {
	for i := range terms {
		terms[i].member = terms[i].key.value()
	}
	slices.SortStableFunc(terms, func(a, b filterTerm) int { return cmp.Compare(a.key.str, b.key.str) })
}

// A tuple operand prevents concat from converting other operands. When every
// operand may become a list, an unresolved return type cannot establish the
// types reaching the iterator. For a typed list, apply Terraform's conversion
// at this call, before an outer concat can introduce a different member type.
func (a *expressionReader) convertIterationConcat(call *hclsyntax.FunctionCallExpr, target cty.Type, terms []filterTerm, remaining *int) bool {
	switch {
	case target.IsTupleType():
		return true
	case target == cty.DynamicPseudoType:
		return slices.ContainsFunc(call.Args, func(arg hclsyntax.Expression) bool { return a.evaluate(arg).Type().IsTupleType() })
	case !target.IsListType() || !target.ElementType().IsPrimitiveType() || len(terms) > *remaining:
		return false
	}
	*remaining -= len(terms)
	for i := range terms {
		v, err := convert.Convert(terms[i].member, target.ElementType())
		if err != nil {
			return false
		}
		terms[i].member = v
	}
	return true
}
