package main

import "github.com/hashicorp/hcl/v2/hclsyntax"

// The evaluated result supplies the chunk boundaries and the common element
// type after Terraform's list conversion. Recover unchanged input elements
// in order, including validation strings whose JSON is only partly known.
func (a *expressionReader) readChunklist(call *hclsyntax.FunctionCallExpr, p position, bound boundValue) (value, bool) {
	if len(call.Args) != 2 {
		return value{}, false
	}
	host := a.effective(call, bound)
	if !host.IsKnown() || host.IsNull() || host.IsMarked() || host.IsWhollyKnown() || !host.Type().IsListType() || !host.Type().ElementType().IsListType() {
		return value{}, false
	}
	if !a.publicExpression(call.Args[1], a.scope, map[string]bool{}) {
		return value{}, false
	}
	arg := call.Args[0]
	raw := a.evaluate(arg)
	if !raw.IsKnown() || raw.IsMarked() || raw.IsNull() || !raw.Type().IsListType() && !raw.Type().IsTupleType() {
		return value{}, false
	}
	input := a.read(arg, p.element())
	if !input.hasFixedPositions() || input.set || len(input.elements) != raw.LengthInt() {
		return value{}, false
	}
	source := raw.AsValueSlice()
	result := fromValue(host, origin{Range: call.Range()}, p)
	if !result.hasFixedPositions() || len(result.elements) != host.LengthInt() {
		return value{}, false
	}
	offset := 0
	for i, chunk := range host.AsValueSlice() {
		traced := result.elements[i]
		if !traced.hasFixedPositions() || len(traced.elements) != chunk.LengthInt() || len(traced.elements) > len(source)-offset {
			return value{}, false
		}
		for j, actual := range chunk.AsValueSlice() {
			if actual.Type().Equals(source[offset].Type()) {
				traced.elements[j] = supplementValue(actual, traced.elements[j], input.placedElement(offset))
			}
			offset++
		}
	}
	return result, offset == len(source)
}
