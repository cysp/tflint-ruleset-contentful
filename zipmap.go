package main

import (
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// zipmap converts its keys to strings and copies the value at the last
// occurrence of each key. The values themselves keep their input types.
func (a *expressionReader) readZipmap(original, call *hclsyntax.FunctionCallExpr, p position, steps []sourceStep, bound boundValue) (value, bool) {
	projection := a.projectZipmap(original, call)
	if projection == nil {
		return value{}, false
	}
	raw, vals, last := projection.raw, projection.vals, projection.last
	at := origin{Range: call.Range()}
	if raw.IsMarked() {
		return value{at: at, marked: true}, true
	}
	member := func(key string, i int, p position, remaining []sourceStep, b boundValue) (value, bool) {
		slot := sourceStep{index: cty.NumberIntVal(int64(i))}
		src := call.Args[1]
		actual := vals.Index(slot.index)
		observed, d := hcl.Index(raw, cty.StringVal(key), nil)
		if d.HasErrors() || !observed.Type().Equals(actual.Type()) {
			return value{}, false
		}
		if actual.IsMarked() || observed.IsMarked() {
			return value{at: at.child(key), marked: true}, true
		}
		if !actual.IsWhollyKnown() {
			// A nested mark in a partial encoded string can be promoted to
			// the entire string. Only inspect independently public sources.
			if !a.publicZipmapSlot(src, slot) {
				return value{}, false
			}
		}
		return a.readSource(src, p, slices.Concat([]sourceStep{slot}, remaining), a.scope, b)
	}
	if len(steps) > 0 {
		key, known := objectKey(steps[0].index)
		i, exists := last[key]
		if !known || !exists || steps[0].selectKey {
			return value{}, false
		}
		return member(key, i, p, steps[1:], bound)
	}
	result := fromValue(raw, at, p)
	if result.kind != "object" {
		return result, true
	}
	for key, i := range last {
		if pos := p.member(key); pos != ignored {
			if v, ok := member(key, i, pos, nil, bound.child(cty.StringVal(key))); ok {
				v.keyAt = at.child(key)
				if original, _ := a.selectExpression(call.Args[0], sourceStep{index: cty.NumberIntVal(int64(i))}); original != nil {
					v.keyAt = a.keyOrigin(original)
				}
				result.members[key] = v
			}
		}
	}
	return result, true
}

func (a *expressionReader) publicZipmapSlot(src hcl.Expression, slot sourceStep) bool {
	previous := a.scope
	src, a.scope = a.localDefinition(src)
	defer func() { a.scope = previous }()
	expr, marked := a.selectExpression(src, slot)
	if marked {
		return false
	}
	if expr == nil {
		expr = src
	}
	return a.publicSources(expr, a.scope, map[string]bool{}, collectionInput)
}

type zipmapProjection struct {
	raw, vals cty.Value
	last      map[string]int
}

// A comprehension can select many keys from one module-local zipmap. The
// winning positions are fixed for that call, but may vary in iterator scope.
// Literal argument expansion creates a copy; cache by the original syntax node.
func (a *expressionReader) projectZipmap(original, call *hclsyntax.FunctionCallExpr) (projected *zipmapProjection) {
	if a.scope == nil {
		if proj, found := a.zipmaps[original]; found {
			return proj
		}
		if a.zipmaps == nil {
			a.zipmaps = map[*hclsyntax.FunctionCallExpr]*zipmapProjection{}
		}
		defer func() { a.zipmaps[original] = projected }()
	}
	if len(call.Args) != 2 {
		return nil
	}
	raw := a.evaluate(call)
	if raw.IsMarked() {
		return &zipmapProjection{raw: raw}
	}
	if !raw.IsKnown() || raw.IsNull() || !raw.Type().IsMapType() && !raw.Type().IsObjectType() {
		return nil
	}
	names, err := convert.Convert(a.evaluate(call.Args[0]), cty.List(cty.String))
	vals := a.evaluate(call.Args[1])
	if err != nil || !names.IsWhollyKnown() || names.ContainsMarked() || names.IsNull() {
		return nil
	}
	if !vals.IsKnown() || vals.IsMarked() || vals.IsNull() || !vals.Type().IsListType() && !vals.Type().IsTupleType() || vals.LengthInt() != names.LengthInt() {
		return nil
	}
	last := map[string]int{}
	for i, key := range names.AsValueSlice() {
		if key.IsNull() {
			return nil
		}
		last[key.AsString()] = i
	}
	return &zipmapProjection{raw: raw, vals: vals, last: last}
}
