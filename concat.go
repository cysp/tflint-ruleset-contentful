package main

import (
	"slices"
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
	args := make([]cty.Value, 0, len(call.Args))
	for i, expr := range call.Args {
		v := a.evaluate(expr)
		if call.ExpandFinal && i == len(call.Args)-1 {
			// HCL expands a known collection and transfers its marks to the
			// arguments. An empty expansion transfers no marks.
			raw, marks := v.Unmark()
			if !raw.IsKnown() {
				if len(marks) != 0 {
					return value{at: at, marked: true}
				}
				return a.readEvaluated(call, p, bound)
			}
			typ := raw.Type()
			if raw.IsNull() || !typ.IsListType() && !typ.IsTupleType() && !typ.IsSetType() {
				return a.readEvaluated(call, p, bound)
			}
			if len(marks) != 0 && raw.LengthInt() > 0 {
				return value{at: at, marked: true}
			}
			if typ.IsSetType() {
				return a.readEvaluated(call, p, bound)
			}
			args = append(args, raw.AsValueSlice()...)
		} else {
			args = append(args, v)
		}
	}
	allKnown := true
	for _, arg := range args {
		if arg.IsMarked() {
			return value{at: at, marked: true}
		}
		typ := arg.Type()
		if arg.IsNull() || !typ.IsTupleType() && !typ.IsListType() && typ != cty.DynamicPseudoType {
			return a.readEvaluated(call, p, bound)
		}
		allKnown = allKnown && arg.IsKnown()
	}
	target, err := stdlib.ConcatFunc.ReturnTypeForValues(args)
	if err != nil {
		return a.readEvaluated(call, p, bound)
	}
	var host cty.Value
	var observed value
	var offsets []concatOffset
	var onlyUnknown, unplaced bool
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
			onlyUnknown = !slices.ContainsFunc(host.AsValueSlice(), func(v cty.Value) bool {
				return v.IsKnown() || v.IsMarked()
			})
			bound = func() cty.Value { return host }
		}
	}
	list := value{kind: "array", at: at}
	hasTuple, unresolvedType := false, false
	for i, arg := range args {
		expr, expanded := concatArgument(call, i)
		source := origin{Range: expr.Range()}
		start, positioned := len(list.elements), list.firstGap == nil
		if offsets != nil {
			start, positioned = offsets[i].fixed()
		}
		var binding boundValue
		if positioned && arg.IsKnown() {
			binding = bound.slice(start, start+arg.LengthInt())
		}
		var input value
		if expanded >= 0 {
			source = source.child(strconv.Itoa(expanded))
			steps := []sourceStep{{index: cty.NumberIntVal(int64(expanded))}}
			input, _ = a.readSource(expr, p, steps, a.scope, binding)
			if !a.scope.dependsOn(expr) {
				input.use = &source
			}
		} else {
			input = a.readBound(expr, p, binding)
		}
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
		if offsets == nil || onlyUnknown {
			list.appendSequence(part)
		}
		if offsets != nil {
			placed := fillConcatElements(observed.elements, host, offsets[i], part, converted)
			unplaced = unplaced || !placed && len(part.elements) != 0
		}
	}
	// When every host slot is unknown and public, the authored sequence can
	// retain a definite member even though several output indexes fit it.
	if offsets != nil && (!onlyUnknown || !unplaced) {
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

// The expanded collection has a single source expression regardless of how
// many arguments it supplied. Its members keep their original lexical scope.
func concatArgument(call *hclsyntax.FunctionCallExpr, i int) (hcl.Expression, int) {
	last := len(call.Args) - 1
	if call.ExpandFinal && i >= last {
		return call.Args[last], i - last
	}
	return call.Args[i], -1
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

// Align each operand before supplementing unknown descendants of a host value.
func fillConcatElements(elements []value, host cty.Value, offsets concatOffset, part value, converted cty.Value) bool {
	if !converted.IsKnown() || !part.hasFixedPositions() || len(part.elements) != converted.LengthInt() {
		return false
	}
	start, ok := offsets.fixed()
	if !ok {
		start, ok = offsets.match(elements, part.elements)
	}
	if !ok || start+len(part.elements) > len(elements) {
		return false
	}
	for j := range part.elements {
		actual := host.Index(cty.NumberIntVal(int64(start + j)))
		original := converted.Index(cty.NumberIntVal(int64(j)))
		if original.Type().Equals(actual.Type()) {
			elements[start+j] = supplementValue(actual, elements[start+j], part.placedElement(j))
		}
	}
	return true
}

// Known public content may rule out a position that length alone allows.
// Stop once two placements remain, keeping their output indexes unresolved.
func (r concatOffset) match(host, part []value) (int, bool) {
	start := -1
positions:
	for i := r.lo; i <= min(r.hi, len(host)-len(part)); i++ {
		for j, v := range part {
			if conflictsWith(v, host[i+j]) {
				continue positions
			}
		}
		if start >= 0 {
			return 0, false
		}
		start = i
	}
	return start, start >= 0
}

// Only shared public facts can disprove equality. Unknown and protected
// values, including missing object keys, supply no conflicting evidence.
func conflictsWith(a, b value) bool {
	if a.marked || b.marked || a.kind == "" || b.kind == "" {
		return false
	}
	if a.kind != b.kind {
		return true
	}
	switch a.kind {
	case "string":
		return a.str != b.str
	case "number":
		return a.number.Cmp(b.number) != 0
	case "object":
		for k, member := range a.members {
			if conflictsWith(member, b.members[k]) {
				return true
			}
		}
	}
	return false
}

// Bound each operand's start from both ends of the host's observed sequence.
// Intersecting the two ranges identifies the positions all completions share.
func concatOffsets(call *hclsyntax.FunctionCallExpr, args []cty.Value, total int) []concatOffset {
	lengths := make([]concatOffset, len(args))
	offsets := make([]concatOffset, len(args))
	left := concatOffset{}
	for i, arg := range args {
		offsets[i] = left
		expr, expanded := concatArgument(call, i)
		if expanded >= 0 {
			// The outer collection's syntax says nothing about this slot's length.
			expr = nil
		}
		length := concatLength(expr, arg)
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
