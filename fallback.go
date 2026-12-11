package main

import (
	"reflect"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

// Both forms select an existing mapping member or their fallback. A public
// unknown key cannot change the result if every member equals the fallback.
func (a *expressionReader) readMapFallback(call *hclsyntax.FunctionCallExpr, p position, bound boundValue) (value, bool) {
	var obj, key, fallback hcl.Expression
	lookup := strings.TrimPrefix(call.Name, "core::") == "lookup"
	if lookup {
		if len(call.Args) != 3 {
			return value{}, false
		}
		obj, key, fallback = call.Args[0], call.Args[1], call.Args[2]
	} else {
		if len(call.Args) != 2 {
			return value{}, false
		}
		idx, ok := unwrapExpression(call.Args[0]).(*hclsyntax.IndexExpr)
		if !ok {
			return value{}, false
		}
		obj, key, fallback = idx.Collection, idx.Key, call.Args[1]
	}
	host := a.effective(call, bound)
	if host.IsWhollyKnown() || host.IsMarked() {
		return value{}, false
	}
	// The fallback in try can be unevaluated. Probing it cannot establish
	// that the original expression fails.
	prior := a.err
	defer func() { a.err = prior }()
	locals := map[string]bool{}
	for _, expr := range []hcl.Expression{key, obj, fallback} {
		if !a.publicSources(expr, a.scope, locals, collectionInput) || !a.repeatableInputs(expr) {
			return value{}, false
		}
	}
	k := a.evaluate(key)
	if k.IsKnown() || k.IsMarked() || k.Type() != cty.String || lookup && !k.Range().DefinitelyNotNull() {
		return value{}, false
	}
	mapping, alternate := a.evaluate(obj), a.evaluate(fallback)
	if !mapping.IsWhollyKnown() || mapping.IsNull() || mapping.ContainsMarked() || !alternate.IsWhollyKnown() || alternate.ContainsMarked() {
		return value{}, false
	}
	ty := mapping.Type()
	if !ty.IsMapType() && !ty.IsObjectType() {
		return value{}, false
	}
	common := alternate
	if lookup && ty.IsMapType() {
		var err error
		common, err = convert.Convert(alternate, ty.ElementType())
		if err != nil {
			return value{}, false
		}
	}
	for it := mapping.ElementIterator(); it.Next(); {
		_, v := it.Element()
		if !v.RawEquals(common) {
			return value{}, false
		}
	}
	// Keep the shared definition only when every route has that source.
	// Equal values from different definitions belong at the call.
	if alternate.RawEquals(common) {
		candidate := a.read(fallback, p).definition()
		members := a.read(obj, uniformMembers{p})
		if members.kind == "object" && !members.unknownKeys && len(members.members) == mapping.LengthInt() {
			same := true
			for _, child := range members.members {
				same = same && reflect.DeepEqual(child.definition(), candidate)
			}
			if same {
				candidate.use = &origin{Range: call.Range()}
				return candidate, true
			}
		}
	}
	return fromValue(common, origin{Range: call.Range()}, p), true
}

// Compare the actual coalescelist outputs of a single conditional argument.
// The winning list and tuple may differ in container type while carrying the
// same elements in the same positions.
func (a *expressionReader) commonCoalescelist(call *hclsyntax.FunctionCallExpr, args []cty.Value, p position) (value, bool) {
	if !a.repeatableInputs(call) {
		return value{}, false
	}
	i := slices.IndexFunc(args, func(v cty.Value) bool { return !v.IsWhollyKnown() })
	if i < 0 || slices.ContainsFunc(args[i+1:], func(v cty.Value) bool { return !v.IsWhollyKnown() }) {
		return value{}, false
	}
	arms, armSources, ok := a.optionalSequences(call.Args[i], p)
	if !ok {
		return value{}, false
	}
	concrete := slices.Clone(args)
	var common cty.Value
	var sources [2]value
	for branch, arm := range arms {
		concrete[i] = arm
		winner, err := stdlib.CoalesceListFunc.Call(concrete)
		if err != nil || !winner.IsWhollyKnown() || winner.ContainsMarked() {
			return value{}, false
		}
		elements := sequenceTuple(winner)
		if common != cty.NilVal && !common.RawEquals(elements) {
			return value{}, false
		}
		common = elements
		first := slices.IndexFunc(concrete, func(v cty.Value) bool { return !v.IsNull() && v.LengthInt() > 0 })
		if first == i {
			sources[branch] = armSources[branch]
		} else {
			sources[branch] = a.read(call.Args[first], p)
		}
	}
	result := fromValue(common, origin{Range: call.Range()}, p)
	left, right := sources[0], sources[1]
	if left.hasFixedPositions() && right.hasFixedPositions() && len(left.elements) == len(result.elements) && len(right.elements) == len(result.elements) {
		for i := range result.elements {
			candidate := left.placedElement(i).definition()
			if reflect.DeepEqual(candidate, right.placedElement(i).definition()) {
				at := result.elements[i].at
				candidate.use = &at
				result.elements[i] = candidate
			}
		}
	}
	return result, true
}

// Different routes can place the same definition at different uses or object
// keys. All origins within the definition must agree: one comprehension body
// can construct equal values from independently authored input rows.
func (v value) definition() value {
	v.keyAt, v.use = origin{}, nil
	return v
}

func (a *expressionReader) optionalSequences(e hcl.Expression, p position) ([2]cty.Value, [2]value, bool) {
	var sources [2]value
	previous := a.scope
	e, a.scope = a.localDefinition(e)
	defer func() { a.scope = previous }()
	cond, ok := e.(*hclsyntax.ConditionalExpr)
	if !ok {
		return [2]cty.Value{}, sources, false
	}
	arms, ok := a.conditionalArms(cond, nil)
	if !ok {
		return arms, sources, false
	}
	for i, expr := range [2]hclsyntax.Expression{cond.TrueResult, cond.FalseResult} {
		original, arm := a.evaluate(expr), arms[i]
		left, right := sequenceTuple(original), sequenceTuple(arm)
		if left != cty.NilVal && right != cty.NilVal && left.RawEquals(right) {
			sources[i] = a.read(expr, p)
		}
	}
	return arms, sources, true
}

// Compare element types and order independently of the winning container type.
func sequenceTuple(v cty.Value) cty.Value {
	if v.IsNull() || !v.Type().IsListType() && !v.Type().IsTupleType() {
		return cty.NilVal
	}
	return cty.TupleVal(v.AsValueSlice())
}
