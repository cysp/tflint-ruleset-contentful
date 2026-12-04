package main

import (
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

func (a *expressionReader) readSequenceOperation(call *hclsyntax.FunctionCallExpr, p position, bound boundValue) (value, bool) {
	name := strings.TrimPrefix(call.Name, "core::")
	if len(call.Args) != 1 {
		return value{}, false
	}
	host := a.effective(call, bound)
	if host.IsMarked() {
		return fromValue(host, origin{Range: call.Range()}, p), true
	}
	if name == "toset" || name == "tolist" {
		return a.readSetConversion(call, host, p)
	}
	if host.IsKnown() && (host.IsWhollyKnown() || name != "reverse" && name != "flatten" && name != "sort") {
		return value{}, false
	}
	arg := call.Args[0]
	result := value{kind: "array", at: origin{Range: call.Range()}}
	// compact, distinct and sort promote marks from any member to the whole list.
	// An optional member can carry a mark that the unknown host value has lost.
	if name == "compact" || name == "distinct" || name == "sort" {
		if projected, ok := a.readFilteredSequence(call, name, p); ok {
			// The host can materialize sort's known length as a list of
			// unknown slots. Those slots cannot locate a mandatory string.
			if name == "sort" && host.IsKnown() && slices.ContainsFunc(host.AsValueSlice(), func(v cty.Value) bool { return v.IsKnown() || v.IsMarked() }) {
				return supplementSequence(host, projected, p), true
			}
			return projected, true
		}
		return value{at: result.at, marked: true}, true
	}
	if name == "flatten" {
		result.tuple = true
		if a.appendGroupedValues(&result, arg, p) {
			return supplementGroupedRows(host, result, p), true
		}
		if !a.appendFlattened(&result, arg, p) {
			if host.IsKnown() {
				return fromValue(host, result.at, p), true
			}
			return value{at: result.at, marked: true}, true
		}
		return supplementSequence(host, result, p), true
	}

	input := a.read(arg, p)
	if input.marked {
		if host.IsKnown() {
			return fromValue(host, result.at, p), true
		}
		return input, true
	}
	if name != "reverse" || input.kind != "array" || input.set {
		return value{}, false
	}
	n := len(input.elements)
	result.tuple = host.Type().IsTupleType() || host.Type() == cty.DynamicPseudoType && input.tuple
	for i := n - 1; i >= 0; i-- {
		result.elements = append(result.elements, input.placedElement(i))
	}
	if input.firstGap != nil {
		result.addGap(n - input.lastGap)
		result.lastGap = n - *input.firstGap
	}
	return supplementSequence(host, result, p), true
}

// A set with exactly one element cannot reorder or coalesce its member.
// Trace the unchanged element at the consumer's schema position. The set
// itself still rejects indexing until Terraform converts it to a list.
func (a *expressionReader) readSetConversion(call *hclsyntax.FunctionCallExpr, host cty.Value, p position) (value, bool) {
	arg := call.Args[0]
	raw := a.evaluate(arg)
	at := origin{Range: call.Range()}
	if strings.TrimPrefix(call.Name, "core::") == "toset" && !raw.IsWhollyKnown() {
		// A conditional sequence can lose its nested marks until a binding
		// selects an arm. Terraform promotes those marks to the entire set.
		var source hcl.Expression = arg
		if c, ok := unwrapExpression(arg).(*hclsyntax.ConditionalExpr); ok {
			if branch := a.selectedBranch(c, nil); branch != nil {
				source = branch
			}
		}
		if !a.publicSources(source, a.scope, map[string]bool{}, collectionInput) {
			return value{at: at, marked: true}, true
		}
	}
	if host.IsWhollyKnown() {
		return value{}, false
	}
	input := a.read(arg, p)
	if input.marked {
		return input, true
	}
	if !raw.IsKnown() || raw.IsMarked() || raw.IsNull() || !host.IsKnown() || host.IsNull() {
		return value{}, false
	}
	source, target := raw.Type(), host.Type()
	if !target.IsSetType() && (!target.IsListType() || !source.IsSetType()) {
		return value{}, false
	}
	if !source.IsSetType() && !source.IsListType() && !source.IsTupleType() {
		return value{}, false
	}
	if raw.LengthInt() != 1 || host.LengthInt() != 1 || !raw.AsValueSlice()[0].Type().Equals(target.ElementType()) {
		return value{}, false
	}
	if input.kind != "array" || input.firstGap != nil || len(input.elements) != 1 {
		return value{}, false
	}
	child := input.placedElement(0)
	child.partialSetMember = false
	return value{kind: "array", at: at, set: target.IsSetType(), elements: []value{child}}, true
}

// Reverse and flatten preserve their leaves' types. The host can know a field
// object and its validation list while an encoded rule inside is still unknown.
func supplementSequence(host cty.Value, projected value, p position) value {
	return supplementValue(host, fromValue(host, projected.at, p), projected)
}

func supplementValue(host cty.Value, observed, projected value) value {
	if host.IsMarked() {
		return observed
	}
	if !host.IsKnown() {
		return projected
	}
	if projected.kind != observed.kind {
		return observed
	}
	typ := host.Type()
	if observed.kind == "object" && (typ.IsObjectType() || typ.IsMapType()) {
		for it := host.ElementIterator(); it.Next(); {
			k, child := it.Element()
			key := k.AsString()
			member, observedKey := observed.members[key]
			if _, traced := projected.members[key]; observedKey && traced {
				observed.members[key] = supplementValue(child, member, projected.placedMember(key))
			}
		}
		return observed
	}
	if observed.kind != "array" || observed.set || projected.set || !typ.IsTupleType() && !typ.IsListType() {
		return observed
	}
	for i := range projected.elements {
		index, known := projected.observedIndex(i, len(observed.elements))
		if known {
			actual := host.Index(cty.NumberIntVal(int64(index)))
			observed.elements[index] = supplementValue(actual, observed.elements[index], projected.placedElement(i))
		}
	}
	return observed
}

// A known host length fixes both ends even with optional members inside.
func (v value) observedIndex(i, length int) (int, bool) {
	delta := length - len(v.elements)
	switch {
	case delta < 0 || delta != 0 && v.firstGap == nil:
		return 0, false
	case delta == 0 || v.fixedIndex(i):
		return i, true
	case i >= v.lastGap:
		return i + delta, true
	default:
		return 0, false
	}
}

// Flatten only sequence layers. A marked nested collection protects the entire
// result, whereas a marked scalar protects just its own position. An unknown
// sequence of leaves can change the length without hiding another collection.
func (a *expressionReader) appendFlattened(out *value, expr hcl.Expression, p position) bool {
	raw := a.evaluate(expr)
	if raw.IsMarked() || raw.IsNull() {
		return false
	}
	if items, diags := hcl.ExprList(expr); !diags.HasErrors() {
		for _, item := range items {
			v := a.evaluate(item)
			typ := v.Type()
			switch {
			case !v.IsKnown() && typ == cty.DynamicPseudoType:
				return false
			case !v.IsNull() && mayBeSequence(typ):
				if !a.appendGroupedValues(out, item, p) && !a.appendFlattened(out, item, p) {
					return false
				}
			default:
				out.elements = append(out.elements, a.read(item, p.element()))
			}
		}
		return true
	}

	typ := raw.Type()
	switch {
	case typ.IsTupleType():
		if slices.ContainsFunc(typ.TupleElementTypes(), mayBeSequence) {
			return a.appendStoredLeaves(out, expr, raw, nil, p.element())
		}
	case typ.IsListType(), typ.IsSetType():
		if mayBeSequence(typ.ElementType()) {
			return a.appendStoredLeaves(out, expr, raw, nil, p.element())
		}
	default:
		return false
	}
	input := a.read(expr, p)
	if input.marked || input.set && !raw.IsWhollyKnown() {
		return false
	}
	if input.kind == "array" {
		out.appendSequence(input)
	} else {
		out.addGap(len(out.elements))
	}
	return true
}

// A stored sequence has no inline list syntax. Its ordered host slots locate
// the supplying expression even when an encoded leaf is only partially known.
func (a *expressionReader) appendStoredLeaves(out *value, expr hcl.Expression, actual cty.Value, path []sourceStep, leaf position) bool {
	if !actual.IsNull() && mayBeSequence(actual.Type()) {
		if actual.IsMarked() || !actual.IsKnown() || !actual.Type().IsTupleType() && !actual.Type().IsListType() {
			return false
		}
		for it := actual.ElementIterator(); it.Next(); {
			key, child := it.Element()
			if !a.appendStoredLeaves(out, expr, child, append(path, sourceStep{index: key, sequenceSlot: true}), leaf) {
				return false
			}
		}
		return true
	}
	at := origin{Range: expr.Range()}
	for _, step := range path {
		key, _ := objectKey(step.index)
		at = at.child(key)
	}
	child := fromValue(actual, at, leaf)
	if !actual.IsMarked() && !actual.IsWhollyKnown() {
		if traced, ok := a.readSource(expr, leaf, path, a.scope, func() cty.Value { return actual }); ok {
			child = supplementValue(actual, child, traced)
		}
	}
	child.use = &at
	out.elements = append(out.elements, child)
	return true
}

func mayBeSequence(typ cty.Type) bool {
	return typ == cty.DynamicPseudoType || typ.IsTupleType() || typ.IsListType() || typ.IsSetType()
}
