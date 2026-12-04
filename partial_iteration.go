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
	budget := maxFilterTerms
	result := &forProjection{}
	if !a.visitPartialRows(e, projectRowValues, &budget, func(row iterationScope, v cty.Value, optional bool) bool {
		if v.Type() == cty.DynamicPseudoType {
			return false
		}
		result.append(row, optional)
		return true
	}) {
		return nil
	}
	return result
}

type rowUse uint8

const (
	projectRowValues rowUse = iota
	foldRowValues
)

// Visit every possible row, including optional rows whose evaluation can fail.
func (a *expressionReader) visitPartialRows(e *hclsyntax.ForExpr, use rowUse, budget *int, visit func(iterationScope, cty.Value, bool) bool) bool {
	if e.KeyExpr != nil {
		return false
	}
	outer, prior := a.scope, a.err
	defer func() { a.scope, a.err = outer, prior }()
	a.err = nil
	input := a.iterationTerms(e.CollExpr, use, budget)
	if input == nil || a.err != nil {
		return false
	}
	// Resolve external references once. Only the variables introduced by this
	// comprehension change between rows, even if they shadow "local" or "each".
	public := func(cty.Value, hcl.Traversal) bool { return true }
	scope := make(iterationScope, len(outer)+2)
	maps.Copy(scope, outer)
	// iterationTerms verifies the finite input sources. Nested expressions
	// can keep using each concrete candidate, including after this visit.
	member := binding{val: cty.DynamicVal, publicSource: public, stable: func([]sourceStep, cty.Value) bool { return true }, source: e.CollExpr, outer: outer}
	scope[e.ValVar] = member
	if e.KeyVar != "" {
		key := cty.UnknownVal(cty.Number).RefineNotNull()
		if input.setKeys {
			key = cty.UnknownVal(cty.String)
		}
		member.val = key
		scope[e.KeyVar] = member
	}
	a.scope = scope

	context := func(expr hclsyntax.Expression, requireImplemented bool) *hcl.EvalContext {
		if requireImplemented && !implementedIterationCalls(expr) ||
			!a.publicSources(expr, scope, map[string]bool{}, collectionInput) || !a.repeatableInputs(expr) {
			return nil
		}
		ctx, _ := a.scopedContext(expr, expr.Range().Filename != decodedTemplateFile)
		return ctx
	}
	body := context(e.ValExpr, use == foldRowValues)
	if body == nil {
		return false
	}
	var filter *hcl.EvalContext
	if e.CondExpr != nil {
		filter = context(e.CondExpr, true)
		if filter == nil {
			return false
		}
	}
	var bodyInputs, filterInputs *iterationInputs
	if use == foldRowValues {
		bodyInputs = a.iterationInputs(e.ValExpr, scope)
	}
	if e.CondExpr != nil {
		filterInputs = a.iterationInputs(e.CondExpr, scope)
	}
	conditionInputs := map[hcl.Expression]*iterationInputs{}
	stableDecision := func(expr hcl.Expression, ctx *hcl.EvalContext, observed cty.Value) bool {
		inputs, found := conditionInputs[expr]
		if !found {
			if implementedIterationCalls(expr) {
				inputs = a.iterationInputs(expr, scope)
			}
			conditionInputs[expr] = inputs
		}
		return inputs.agreesBoolean(expr, ctx, observed)
	}
	fixed := input.ordered
	for i, term := range input.terms {
		row := maps.Clone(scope)
		elem := row[e.ValVar]
		elem.val, elem.witness = term.member, term.source
		row[e.ValVar] = elem
		vars := map[string]cty.Value{e.ValVar: elem.val}
		if e.KeyVar != "" {
			index := row[e.KeyVar]
			if input.setKeys {
				index.val = term.member
			} else if fixed {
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
				return false
			}
			if !filterInputs.agreesBoolean(e.CondExpr, ctx, cond) {
				return false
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
		if diags.HasErrors() || v.ContainsMarked() ||
			!v.IsWhollyKnown() && !resolvedIterationResult(e.ValExpr, ctx, v, stableDecision) {
			return false
		}
		if use == foldRowValues && !bodyInputs.agrees(e.ValExpr, ctx, v.RawEquals) {
			return false
		}
		if !visit(row, v, optional) {
			return false
		}
	}
	return a.err == nil
}

// A host-only call returns a placeholder in a scoped context. A surrounding
// operation can discard that unknown, even when the real call would fail.
func implementedIterationCalls(expr hcl.Expression) bool {
	ok := true
	visitFunctionCalls(expr, func(call *hclsyntax.FunctionCallExpr) {
		_, implemented := pureFunctions[call.Name]
		ok = ok && implemented
	})
	return ok
}

// A row may select a partially known value already supplied by its context.
// Check every step that can still fail, including conversion of a selected arm.
func resolvedIterationResult(expr hcl.Expression, ctx *hcl.EvalContext, result cty.Value, stableDecision func(hcl.Expression, *hcl.EvalContext, cty.Value) bool) bool {
	switch e := unwrapExpression(expr).(type) {
	case *hclsyntax.ConditionalExpr:
		test, d := e.Condition.Value(ctx)
		arm := selectedArm(e, test)
		if d.HasErrors() || arm == nil || !stableDecision(e.Condition, ctx, cty.BoolVal(arm == e.TrueResult)) {
			return false
		}
		v, d := arm.Value(ctx)
		if d.HasErrors() || !v.Type().Equals(result.Type()) && convert.GetConversion(v.Type(), result.Type()) == nil {
			return false
		}
		return resolvedIterationResult(arm, ctx, v, stableDecision)
	case *hclsyntax.ScopeTraversalExpr:
		v, d := e.Traversal[:1].TraverseAbs(ctx)
		return !d.HasErrors() && resolvedTraversal(v, e.Traversal[1:])
	case *hclsyntax.RelativeTraversalExpr:
		v, d := e.Source.Value(ctx)
		return !d.HasErrors() && resolvedIterationResult(e.Source, ctx, v, stableDecision) && resolvedTraversal(v, e.Traversal)
	case *hclsyntax.IndexExpr:
		coll, d := e.Collection.Value(ctx)
		if d.HasErrors() || !coll.IsKnown() || coll.IsMarked() || coll.IsNull() {
			return false
		}
		key, d := e.Key.Value(ctx)
		return !d.HasErrors() && key.IsKnown() && !key.IsNull() && !key.IsMarked()
	}
	return false
}

func resolvedTraversal(v cty.Value, steps hcl.Traversal) bool {
	for _, step := range steps {
		if !v.IsKnown() || v.IsMarked() || v.IsNull() {
			return false
		}
		child, d := step.TraversalStep(v)
		if d.HasErrors() {
			return false
		}
		v = child
	}
	return true
}

// Sort converts its members to strings. An unsorted sequence keeps the type
// Terraform produced at each nested concat and conditional.
type iterationInput struct {
	terms   []filterTerm
	ordered bool
	setKeys bool // Terraform binds a set's member as both key and value.
}

func (a *expressionReader) iterationTerms(expr hcl.Expression, use rowUse, budget *int) *iterationInput {
	outer := a.scope
	defer func() { a.scope = outer }()
	expr, a.scope = a.localDefinition(expr)
	if source := a.setSource(expr, budget); source.op != nil {
		if !source.ordered && use == projectRowValues {
			return nil
		}
		members := a.publicSetMembers(source, budget)
		if members == nil {
			return nil
		}
		// Reusing a cached membership proof still visits every candidate row.
		if use == foldRowValues {
			if len(members) > *budget {
				return nil
			}
			*budget -= len(members)
		}
		terms := slices.Collect(maps.Values(members))
		if source.ordered {
			sortIterationTerms(terms)
		} else {
			for i := range terms {
				terms[i].member = terms[i].key.value()
			}
		}
		return &iterationInput{terms: terms, ordered: source.ordered, setKeys: setOperation(expr) != nil || nativeCall(expr, "toset") != nil}
	}
	if a.publicRepeatableValue(expr) == cty.NilVal {
		return nil
	}
	sorted := nativeCall(expr, "sort")
	if sorted != nil {
		if len(sorted.Args) != 1 {
			return nil
		}
		expr = sorted.Args[0]
	}
	input := filterInput{verifyInputs: true, remaining: *budget, allStrings: true, preserveTypes: sorted == nil}
	if _, ok := a.collectFilterInput(expr, jsonValue, &input); !ok || input.nonprimitive {
		return nil
	}
	*budget = input.remaining
	terms := input.terms
	if sorted != nil {
		if slices.ContainsFunc(terms, func(t filterTerm) bool { return t.key.null }) {
			return nil
		}
		sortIterationTerms(terms)
	}
	return &iterationInput{terms: terms, ordered: true}
}

func sortIterationTerms(terms []filterTerm) {
	for i := range terms {
		terms[i].member = terms[i].key.value()
	}
	slices.SortStableFunc(terms, func(a, b filterTerm) int { return cmp.Compare(a.key.str, b.key.str) })
}

// Apply a list conversion at its concat call, before an outer tuple can
// introduce members of another type. An unresolved target has no such proof.
func convertIterationList(target cty.Type, terms []filterTerm, remaining *int) bool {
	if !target.IsListType() || !target.ElementType().IsPrimitiveType() || len(terms) > *remaining {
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
