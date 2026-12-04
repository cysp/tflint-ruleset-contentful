package main

import (
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// Read a selected value in its consumer's position. For example, the result
// of rules[0] can be an encoded validation, while a string in its JSON is not.
type selectedPosition struct {
	key   string
	child position
}

func (p selectedPosition) element() position { return p.child }

func (p selectedPosition) member(key string) position {
	if key == p.key {
		return p.child
	}
	return ignored
}

// Follow the consumer's path while decoding an encoded rule only at its
// destination. The enclosing binding belongs to that selection.
func (a *expressionReader) readSequenceSelection(expr *hclsyntax.FunctionCallExpr, p position, keys []sourceStep, bound boundValue) (value, bool) {
	element := nativeCall(expr, "element")
	if element == nil && (len(keys) == 0 || !sequenceConstructor(expr)) {
		return value{}, false
	}
	if a.hasBoundSelection(expr, bound) {
		return value{}, false
	}
	for i, key := range slices.Backward(keys) {
		k, ok := objectKey(key.index)
		if !ok || key.selectKey {
			return value{}, false
		}
		// Every slot in an ordered sequence uses the same element schema.
		// Keep the index for selection below, and retain object attribute
		// names (including numeric strings) in the projection.
		if key.sequenceSlot || i == 0 && element == nil {
			k = ""
		}
		p = selectedPosition{key: k, child: p}
	}
	var result value
	var ok bool
	if element != nil {
		result, ok = a.readElement(element, p)
	} else {
		result, ok = a.readSequenceCall(expr, p, nil)
	}
	if !ok || result.marked {
		return result, ok
	}
	for _, key := range keys {
		switch result.kind {
		case "array":
			i, valid := sequenceIndex(key.index, len(result.elements))
			if !valid || result.set || !result.fixedIndex(i) {
				return value{}, false
			}
			result = result.placedElement(i)
		case "object":
			k, _ := objectKey(key.index)
			result = result.placedMember(k)
		default:
			return value{}, false
		}
	}
	return result, result.kind != "" || result.marked
}

// The host can bind opaque computations for an expanded resource instance.
// Delegate a known selection to the existing scoped evaluator, which checks
// the protection of the original expression before consuming that binding.
func (a *expressionReader) hasBoundSelection(e hcl.Expression, bound boundValue) bool {
	if bound == nil || !a.scope.dependsOn(e) {
		return false
	}
	v := bound()
	return v != cty.NilVal && (v.IsWhollyKnown() || v.IsMarked())
}

type sequenceProjection struct {
	expr     *hclsyntax.FunctionCallExpr
	position selectedPosition
}

func sequenceConstructor(expr *hclsyntax.FunctionCallExpr) bool {
	switch strings.TrimPrefix(expr.Name, "core::") {
	case "concat", "slice", "reverse", "flatten", "compact", "distinct", "sort", "tolist", "toset", "values", "coalescelist", "chunklist", "setunion", "setsubtract", "setintersection":
		return true
	default:
		return false
	}
}

func (a *expressionReader) readSequenceCall(e hcl.Expression, p position, bound boundValue) (value, bool) {
	expr, ok := e.(*hclsyntax.FunctionCallExpr)
	if !ok || !sequenceConstructor(expr) {
		return value{}, false
	}
	name := strings.TrimPrefix(expr.Name, "core::")
	call := nativeCall(expr, name)
	if call == nil {
		if name != "concat" {
			return value{}, false
		}
		call = expr
	}
	// A shared local can be indexed by every resource instance. Reuse its
	// projection only when it is independent of iterator and host bindings.
	projection, selected := p.(selectedPosition)
	cache := selected && a.scope == nil && bound == nil && expr.Range().Filename != decodedTemplateFile
	key := sequenceProjection{expr: expr, position: projection}
	if cache {
		if result, found := a.sequences[key]; found {
			return result, true
		}
	}
	var result value
	switch name {
	case "concat":
		result = a.readConcat(call, p, bound)
	case "values":
		result, ok = a.readValues(call, p, bound)
	case "coalescelist":
		result, ok = a.readCoalescelist(call, p, bound)
	case "chunklist":
		result, ok = a.readChunklist(call, p, bound)
	case "slice":
		if a.hasBoundSelection(call, bound) {
			return value{}, false
		}
		result, ok = a.readSlice(call, p)
	case "setunion", "setsubtract", "setintersection", "sort", "tolist":
		result, ok = a.readStringSet(call, name, p, bound)
		if !ok && (name == "sort" || name == "tolist") {
			result, ok = a.readSequenceOperation(call, p, bound)
		}
	default:
		result, ok = a.readSequenceOperation(call, p, bound)
	}
	if ok && cache {
		if a.sequences == nil {
			a.sequences = map[sequenceProjection]value{}
		}
		a.sequences[key] = result
	}
	return result, ok
}

func (a *expressionReader) readElement(call *hclsyntax.FunctionCallExpr, p position) (value, bool) {
	if len(call.Args) != 2 || !a.needsSequenceProjection(call) {
		return value{}, false
	}
	seq := a.read(call.Args[0], selectedPosition{child: p})
	if seq.marked {
		return seq, true
	}
	index, ok := integerIndex(a.evaluate(call.Args[1]))
	if !ok {
		return value{}, false
	}
	i, ok := seq.elementIndex(index)
	if !ok {
		return value{}, false
	}
	return seq.placedElement(i), true
}

func (a *expressionReader) readSlice(call *hclsyntax.FunctionCallExpr, p position) (value, bool) {
	if len(call.Args) != 3 || !a.needsSequenceProjection(call) {
		return value{}, false
	}
	seq := a.read(call.Args[0], p)
	if seq.marked {
		return seq, true
	}
	start, lo := integerIndex(a.evaluate(call.Args[1]))
	end, hi := integerIndex(a.evaluate(call.Args[2]))
	if !lo || !hi || start < 0 || end < start {
		return value{}, false
	}
	// A slice needs fixed slots. The public host length can locate a known
	// suffix even when the projected middle contains only guaranteed rows.
	if seq.firstGap != nil && end > *seq.firstGap {
		if host := a.evaluate(call.Args[0]); host.IsKnown() {
			seq = supplementSequence(host, seq, p)
		}
	}
	if seq.kind != "array" || seq.set || end > len(seq.elements) {
		return value{}, false
	}
	result := value{kind: "array", at: origin{Range: call.Range()}, tuple: seq.tuple}
	for i := start; i < end; i++ {
		el := value{at: result.at}
		if seq.fixedIndex(i) {
			el = seq.placedElement(i)
		}
		result.elements = append(result.elements, el)
	}
	return result, true
}

func (a *expressionReader) needsSequenceProjection(call *hclsyntax.FunctionCallExpr) bool {
	v := a.evaluate(call.Args[0])
	ty := v.Type()
	return !v.IsWhollyKnown() && !v.IsNull() &&
		(ty.IsTupleType() || ty.IsListType() || ty == cty.DynamicPseudoType)
}

// element wraps at the actual length. With gaps, only positions inside the
// fixed prefix and negative offsets inside the fixed suffix survive all lengths.
func (v value) elementIndex(i int) (int, bool) {
	if v.kind != "array" || v.set || len(v.elements) == 0 {
		return 0, false
	}
	if v.firstGap == nil {
		i %= len(v.elements)
	}
	if i < 0 {
		i += len(v.elements)
		return i, i >= v.lastGap
	}
	return i, i < len(v.elements) && v.fixedIndex(i)
}
