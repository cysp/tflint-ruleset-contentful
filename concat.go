package main

import (
	"strconv"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

// concat may convert an element. Trace through its argument only when the
// element retains its type. Keep its argument range for caller-supplied lists.
func (a *expressionReader) readConcat(call *hclsyntax.FunctionCallExpr, p position, bound boundValue) value {
	at := origin{Range: call.Range()}
	args := make([]cty.Value, len(call.Args))
	allKnown := true
	for i, arg := range call.Args {
		args[i] = a.evaluate(arg)
		if args[i].IsMarked() {
			return value{at: at, marked: true}
		}
		typ := args[i].Type()
		if args[i].IsNull() || !typ.IsTupleType() && !typ.IsListType() && typ != cty.DynamicPseudoType {
			return a.readEvaluated(call, p, bound)
		}
		allKnown = allKnown && args[i].IsKnown()
	}
	target, err := stdlib.ConcatFunc.ReturnTypeForValues(args)
	if err != nil {
		return a.readEvaluated(call, p, bound)
	}
	var host cty.Value
	var observed value
	var offsets []concatOffset
	if !allKnown {
		host = a.effective(call, bound)
		if host.IsKnown() || host.IsMarked() {
			observed = fromValue(host, at, p)
			if observed.kind != "array" || observed.set || host.IsWhollyKnown() {
				return observed
			}
			target = host.Type()
			offsets = concatOffsets(call, args, len(observed.elements))
			if offsets == nil {
				return observed
			}
			bound = func() cty.Value { return host }
		}
	}
	list := value{kind: "array", at: at}
	hasTuple, unresolvedType := false, false
	for i, arg := range args {
		source := origin{Range: call.Args[i].Range()}
		start, positioned := len(list.elements), list.firstGap == nil
		if offsets != nil {
			start, positioned = offsets[i].fixed()
		}
		var binding boundValue
		if positioned && arg.IsKnown() {
			binding = bound.slice(start, start+arg.LengthInt())
		}
		input := a.readBound(call.Args[i], p, binding)
		if input.marked {
			return value{at: at, marked: true}
		}
		typ := arg.Type()
		hasTuple = hasTuple || typ.IsTupleType() || typ == cty.DynamicPseudoType && input.tuple
		unresolvedType = unresolvedType || typ.HasDynamicTypes() && !arg.IsWhollyKnown()
		converted := arg
		if target.IsListType() {
			converted, err = convert.Convert(arg, target)
			if err != nil {
				return a.readEvaluated(call, p, bound)
			}
		}
		part := concatElements(arg, converted, input, source, p)
		if offsets == nil {
			list.appendSequence(part)
		} else if positioned {
			fillConcatElements(observed.elements, host, start, part, converted)
		}
	}
	if offsets != nil {
		return observed
	}
	// A future binding for list(any) can change the common element type.
	// A tuple operand, including a filtered tuple, rules out that conversion.
	if unresolvedType && !hasTuple {
		return value{at: at}
	}
	list.tuple = !target.IsListType()
	return list
}

func concatElements(arg, converted cty.Value, input value, source origin, p position) value {
	sameMembers := !arg.IsKnown() || input.firstGap == nil && len(input.elements) == arg.LengthInt()
	if input.kind == "array" && converted.Type().Equals(arg.Type()) && sameMembers {
		return input
	}
	part := value{kind: "array", at: source}
	if !converted.IsKnown() {
		// A tuple's arity belongs to its type. Its unknown members
		// still occupy fixed positions in every successful concat.
		if converted.Type().IsTupleType() {
			for j := range converted.Type().TupleElementTypes() {
				part.elements = append(part.elements, value{at: source.child(strconv.Itoa(j))})
			}
		} else {
			part.addGap(0)
		}
		return part
	}
	for it := converted.ElementIterator(); it.Next(); {
		_, element := it.Element()
		part.elements = append(part.elements, fromValue(element, source.child(strconv.Itoa(len(part.elements))), p.element()))
	}
	return part
}

type concatOffset struct{ lo, hi int }

func (r concatOffset) fixed() (int, bool) { return r.lo, r.lo == r.hi }

// Preserve every observed member, including objects with unknown descendants.
// Only a wholly unknown, unprotected slot can receive a projected element.
func fillConcatElements(elements []value, host cty.Value, start int, part value, converted cty.Value) {
	if !converted.IsKnown() || part.firstGap != nil || len(part.elements) != converted.LengthInt() || start+len(part.elements) > len(elements) {
		return
	}
	for j := range part.elements {
		actual := host.Index(cty.NumberIntVal(int64(start + j)))
		original := converted.Index(cty.NumberIntVal(int64(j)))
		if !actual.IsKnown() && !actual.IsMarked() && original.Type().Equals(actual.Type()) {
			elements[start+j] = part.placedElement(j)
		}
	}
}

// Bound each operand's start from both ends of the host's observed sequence.
// Intersecting the two ranges identifies the positions all completions share.
func concatOffsets(call *hclsyntax.FunctionCallExpr, args []cty.Value, total int) []concatOffset {
	lengths := make([]concatOffset, len(args))
	offsets := make([]concatOffset, len(args))
	left := concatOffset{}
	for i, arg := range args {
		offsets[i] = left
		length := concatLength(call.Args[i], arg)
		lengths[i] = length
		// Saturate before adding an unbounded length (math.MaxInt).
		left.lo = min(total+1, left.lo+min(total+1, length.lo))
		left.hi = min(total, left.hi+min(total, length.hi))
	}
	if total < left.lo || total > left.hi {
		return nil
	}
	right := concatOffset{total, total}
	for i := len(args) - 1; i >= 0; i-- {
		right.lo = max(0, right.lo-lengths[i].hi)
		right.hi -= lengths[i].lo
		offsets[i].lo = max(offsets[i].lo, right.lo)
		offsets[i].hi = min(offsets[i].hi, right.hi)
	}
	return offsets
}

func concatLength(e hcl.Expression, v cty.Value) concatOffset {
	if v.IsKnown() || v.Type().IsTupleType() {
		n := v.LengthInt()
		return concatOffset{n, n}
	}
	r := v.Range()
	length := concatOffset{r.LengthLowerBound(), r.LengthUpperBound()}
	// HCL unifies two tuple arms into a list without retaining their arities.
	if cond, ok := unwrapExpression(e).(*hclsyntax.ConditionalExpr); ok {
		a, aTuple := unwrapExpression(cond.TrueResult).(*hclsyntax.TupleConsExpr)
		b, bTuple := unwrapExpression(cond.FalseResult).(*hclsyntax.TupleConsExpr)
		if aTuple && bTuple {
			return concatOffset{min(len(a.Exprs), len(b.Exprs)), max(len(a.Exprs), len(b.Exprs))}
		}
	}
	return length
}
