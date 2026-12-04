package main

import (
	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

// sensitive followed by nonsensitive preserves the operand if it had no outer
// mark. An already marked operand may be deliberately declassified and needs
// the host's result. The outer release leaves marks on stored members intact.
func (a *expressionReader) readSensitivityRoundTrip(arg hcl.Expression, p position, keys []sourceStep, bound boundValue) (value, bool) {
	cache := staticConstructors{}
	source, scope, exact := a.staticSource(arg, a.scope, nil, cache, releasedOrigin)
	if !exact {
		return value{}, false
	}
	outer := a.scope
	a.scope = scope
	defer func() { a.scope = outer }()
	actual := a.evaluate(source)
	if actual.IsMarked() {
		return value{}, false
	}
	for _, step := range keys {
		if !actual.IsKnown() || actual.IsMarked() || step.selectKey {
			return value{}, false
		}
		child, d := hcl.Index(actual, step.index, nil)
		if d.HasErrors() {
			return value{}, false
		}
		actual = child
	}
	if len(keys) > 0 {
		source, scope, exact = a.staticSource(source, scope, keys, cache, exactOrigin)
		if !exact {
			return value{}, false
		}
	}
	return a.readReleasedMember(source, scope, actual, p, bound, cache), true
}

// A public operand retains its authored projection. In a mixed container,
// each statically selected member has its own protection. An unknown public
// host value alone cannot rule out a mark from an optional contributor.
func (a *expressionReader) readReleasedMember(e hcl.Expression, scope iterationScope, actual cty.Value, p position, bound boundValue, cache staticConstructors) value {
	outer := a.scope
	a.scope = scope
	defer func() { a.scope = outer }()
	if !actual.ContainsMarked() && a.publicSources(e, scope, map[string]bool{}, collectionInput) {
		return a.readBound(e, p, bound)
	}
	result := fromValue(actual, origin{Range: e.Range()}, p)
	if actual.IsMarked() || actual.IsNull() || !actual.IsKnown() {
		return result
	}
	readChild := func(key cty.Value, pos position, observed value) value {
		source, next, exact := a.staticSource(e, scope, []sourceStep{{index: key}}, cache, exactOrigin)
		if !exact {
			return observed
		}
		child, _ := hcl.Index(actual, key, nil)
		v := a.readReleasedMember(source, next, child, pos, bound.child(key), cache)
		v.keyAt = observed.keyAt
		return v
	}
	switch typ := actual.Type(); {
	case typ.IsObjectType() && result.kind == "object":
		for name, member := range result.members {
			result.members[name] = readChild(cty.StringVal(name), p.member(name), member)
		}
	case typ.IsTupleType() && result.kind == "array":
		for i, elem := range result.elements {
			result.elements[i] = readChild(cty.NumberIntVal(int64(i)), p.element(), elem)
		}
	}
	return result
}
