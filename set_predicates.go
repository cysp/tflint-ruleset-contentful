package main

import (
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// HCL evaluates operators, including conversions and short-circuiting. Only
// replace an operand when a finite set adds evidence the host could not see.
func (a *expressionReader) setScalar(e hcl.Expression, budget *int) cty.Value {
	if *budget <= 0 {
		return cty.NilVal
	}
	*budget--
	outer := a.scope
	defer func() { a.scope = outer }()
	e, a.scope = a.localDefinition(e)
	var replay hclsyntax.Expression
	switch expr := e.(type) {
	case *hclsyntax.UnaryOpExpr:
		v := a.setScalar(expr.Val, budget)
		if v == cty.NilVal {
			return cty.NilVal
		}
		op := *expr
		op.Val = &hclsyntax.LiteralValueExpr{Val: v}
		replay = &op
	case *hclsyntax.BinaryOpExpr:
		left := a.setScalar(expr.LHS, budget)
		if v := a.decisiveBoolean(expr.Op, left, expr.RHS); v != cty.NilVal {
			return v
		}
		right := a.setScalar(expr.RHS, budget)
		if left == cty.NilVal && right == cty.NilVal {
			return cty.NilVal
		}
		if left == cty.NilVal {
			left = a.publicRepeatableValue(expr.LHS)
		}
		if right == cty.NilVal {
			right = a.publicRepeatableValue(expr.RHS)
		}
		if left == cty.NilVal || right == cty.NilVal {
			return cty.NilVal
		}
		if comparison := rangeComparison(expr.Op, left, right); comparison != cty.NilVal {
			return comparison
		}
		op := *expr
		op.LHS = &hclsyntax.LiteralValueExpr{Val: left}
		op.RHS = &hclsyntax.LiteralValueExpr{Val: right}
		replay = &op
	case *hclsyntax.FunctionCallExpr:
		if call := nativeCall(expr, "anytrue"); call != nil && len(call.Args) == 1 {
			return a.booleanFold(call.Args[0], true, budget)
		}
		if call := nativeCall(expr, "alltrue"); call != nil && len(call.Args) == 1 {
			return a.booleanFold(call.Args[0], false, budget)
		}
		return a.setPredicate(expr, budget)
	default:
		return cty.NilVal
	}
	v, d := replay.Value(nil)
	if d.HasErrors() {
		return cty.NilVal
	}
	return v
}

// HCL checks operand conversions before short-circuiting and propagates marks
// from both operands. A public Boolean expression needs no conversion, so its
// value and any evaluation failure can be omitted when the other side decides.
func (a *expressionReader) decisiveBoolean(op *hclsyntax.Operation, v cty.Value, other hcl.Expression) cty.Value {
	if op.ShortCircuit == nil || v == cty.NilVal || v.Type() != cty.Bool || !v.IsKnown() || v.IsMarked() || v.IsNull() {
		return cty.NilVal
	}
	result, _ := op.ShortCircuit(v, cty.UnknownVal(cty.Bool), nil, nil)
	if result == cty.NilVal || !result.IsKnown() {
		return cty.NilVal
	}
	other, scope := a.localDefinition(other)
	if !booleanResult(other) || !a.publicSources(other, scope, map[string]bool{}, collectionInput) {
		return cty.NilVal
	}
	return result
}

// Use the result contract without evaluating a potentially failing operand.
// For a fixed-arity function its parameter types describe all admitted inputs.
func booleanResult(e hcl.Expression) bool {
	switch e := e.(type) {
	case *hclsyntax.BinaryOpExpr:
		return e.Op.Type == cty.Bool
	case *hclsyntax.UnaryOpExpr:
		return e.Op.Type == cty.Bool
	case *hclsyntax.FunctionCallExpr:
		f, ok := pureFunctions[e.Name]
		if !ok || e.ExpandFinal || f.VarParam() != nil {
			return false
		}
		params := f.Params()
		if len(params) != len(e.Args) {
			return false
		}
		types := make([]cty.Type, len(params))
		for i, param := range params {
			types[i] = param.Type
		}
		ty, err := f.ReturnType(types)
		return err == nil && ty == cty.Bool
	}
	return false
}

// cty's ordering functions conservatively leave touching bounds unknown.
// Each ordering operator is monotone in either operand. Agreement at the
// two opposite endpoints covers the interval, including its boundaries.
func rangeComparison(op *hclsyntax.Operation, left, right cty.Value) cty.Value {
	switch op {
	case hclsyntax.OpGreaterThan, hclsyntax.OpGreaterThanOrEqual,
		hclsyntax.OpLessThan, hclsyntax.OpLessThanOrEqual:
	default:
		return cty.NilVal
	}
	ranges := [2]cty.ValueRange{}
	for i, v := range [2]cty.Value{left, right} {
		if !v.IsKnown() && !v.Type().Equals(cty.Number) {
			return cty.NilVal
		}
		n, err := convert.Convert(v, cty.Number)
		if err != nil || !n.Range().DefinitelyNotNull() {
			return cty.NilVal
		}
		ranges[i] = n.Range()
	}
	leftMin, _ := ranges[0].NumberLowerBound()
	leftMax, _ := ranges[0].NumberUpperBound()
	rightMin, _ := ranges[1].NumberLowerBound()
	rightMax, _ := ranges[1].NumberUpperBound()
	low, err := op.Impl.Call([]cty.Value{leftMin, rightMax})
	high, otherErr := op.Impl.Call([]cty.Value{leftMax, rightMin})
	if err == nil && otherErr == nil && low.IsKnown() && low.RawEquals(high) {
		return low
	}
	return cty.NilVal
}

func (a *expressionReader) publicRepeatableValue(e hcl.Expression) cty.Value {
	if !a.publicSources(e, a.scope, map[string]bool{}, collectionInput) || !a.repeatableInputs(e) {
		return cty.NilVal
	}
	v := a.ordinaryValue(e)
	if v.ContainsMarked() {
		return cty.NilVal
	}
	return v
}

func (a *expressionReader) setPredicate(expr *hclsyntax.FunctionCallExpr, budget *int) cty.Value {
	call := nativeCall(expr, "length")
	if call == nil || len(call.Args) != 1 {
		call = nativeCall(expr, "contains")
		if call == nil || len(call.Args) != 2 {
			return cty.NilVal
		}
	}
	source := a.setSource(call.Args[0], budget)
	if source.op == nil {
		return cty.NilVal
	}
	var key cty.Value
	if len(call.Args) == 2 {
		key = a.publicRepeatableValue(call.Args[1])
		// Supported host versions differ on whether contains accepts a null search value.
		if key == cty.NilVal || !key.IsWhollyKnown() || key.IsNull() {
			return cty.NilVal
		}
	}
	members := a.publicSetMembers(source, budget)
	if members == nil {
		return cty.NilVal
	}
	if key == cty.NilVal {
		return members.length()
	}
	// contains compares elements as stored, without converting the search value.
	if key.Type() != cty.String {
		return cty.False
	}
	term, possible := members[filterKey{str: key.AsString()}]
	if !possible {
		return cty.False
	}
	if term.source != nil {
		return cty.True
	}
	return cty.NilVal
}

func (a *expressionReader) publicSetMembers(source setSource, budget *int) stringMembers {
	// Predicates and iteration can reuse the same proof for a module set.
	// Only module-scoped proofs are independent of the current iterator.
	if source.scope == nil {
		if m := a.moduleSetMembers[source.op]; m != nil {
			return m.afterSort(source.requiresNonNull)
		}
	}
	outer := a.scope
	a.scope = source.scope
	defer func() { a.scope = outer }()
	if a.publicRepeatableValue(source.op) == cty.NilVal {
		return nil
	}
	members := a.setOperationMembers(source.op, jsonValue, budget)
	if source.scope == nil && members != nil && a.err == nil {
		if a.moduleSetMembers == nil {
			a.moduleSetMembers = map[*hclsyntax.FunctionCallExpr]stringMembers{}
		}
		a.moduleSetMembers[source.op] = members
	}
	return members.afterSort(source.requiresNonNull)
}

func (m stringMembers) length() cty.Value {
	required := int64(0)
	for _, term := range m {
		if term.source != nil {
			required++
		}
	}
	return cty.UnknownVal(cty.Number).Refine().NotNull().
		NumberRangeInclusive(cty.NumberIntVal(required), cty.NumberIntVal(int64(len(m)))).NewValue()
}

// Terraform accepts list(bool). Nulls do not witness anytrue, and do witness
// failure for alltrue. Every possible row must still evaluate and convert,
// even after a required row has already determined the Boolean result.
func (a *expressionReader) booleanFold(e hcl.Expression, anyTrue bool, budget *int) cty.Value {
	outer := a.scope
	defer func() { a.scope = outer }()
	e, a.scope = a.localDefinition(e)
	required, possible := false, false
	visit := func(_ iterationScope, v cty.Value, optional bool) bool {
		b, err := convert.Convert(v, cty.Bool)
		if err != nil || !b.IsKnown() || b.IsMarked() {
			return false
		}
		// True proves anytrue. False (including null) disproves alltrue.
		if (!b.IsNull() && b.True()) == anyTrue {
			possible = true
			required = required || !optional
		}
		return true
	}
	if f, ok := e.(*hclsyntax.ForExpr); ok {
		if !a.visitPartialRows(f, foldRowValues, budget, visit) {
			return cty.NilVal
		}
	} else {
		input := a.iterationTerms(e, foldRowValues, budget)
		if input == nil {
			return cty.NilVal
		}
		for _, t := range input.terms {
			if !visit(nil, t.member, t.source == nil) {
				return cty.NilVal
			}
		}
	}
	if required != possible {
		return cty.NilVal
	}
	return cty.BoolVal(required == anyTrue)
}
