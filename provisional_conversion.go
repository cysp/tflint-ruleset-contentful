package main

import (
	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// cty can infer a common numeric or Boolean type before a dynamic sibling
// is bound. Try the same conversion with string-typed unknowns to see which
// existing members would widen. Known nulls already have their final value.
func widenedConversion(input cty.Value, target cty.Type) cty.Value {
	if !input.Type().HasDynamicTypes() || input.IsWhollyKnown() {
		return cty.NilVal
	}
	alternative := stringBindingType(input)
	if alternative.Equals(input.Type()) {
		return cty.NilVal
	}
	widened, err := convert.Convert(cty.UnknownVal(alternative), target)
	if err != nil {
		return cty.NilVal
	}
	return widened
}

// Tuple slots and object attributes have independent types. A list, map or
// set already has a common element type. Leave that constraint in place.
func stringBindingType(v cty.Value) cty.Type {
	ty := v.Type()
	if !ty.HasDynamicTypes() || v.IsNull() {
		return ty
	}
	if !v.IsKnown() {
		if ty == cty.DynamicPseudoType {
			return cty.String
		}
		return ty
	}
	v, _ = v.Unmark()
	if ty.IsTupleType() {
		types := make([]cty.Type, 0, ty.Length())
		for it := v.ElementIterator(); it.Next(); {
			_, member := it.Element()
			types = append(types, stringBindingType(member))
		}
		return cty.Tuple(types)
	}
	if ty.IsObjectType() {
		types := make(map[string]cty.Type, len(ty.AttributeTypes()))
		for it := v.ElementIterator(); it.Next(); {
			key, member := it.Element()
			types[key.AsString()] = stringBindingType(member)
		}
		return cty.Object(types)
	}
	return ty
}

func (c *collectionConversion) changesSelectedPrimitive(keys []sourceStep) bool {
	if c.widened == cty.NilVal {
		return false
	}
	actual, widened := c.output, c.widened
	for _, key := range keys {
		if key.selectKey {
			return false
		}
		var d hcl.Diagnostics
		actual, d = hcl.Index(actual, key.index, nil)
		if d.HasErrors() {
			return false
		}
		widened, d = hcl.Index(widened, key.index, nil)
		if d.HasErrors() {
			return false
		}
	}
	return (actual.Type() == cty.Number || actual.Type() == cty.Bool) && widened.Type() == cty.String
}
