package main

import (
	"maps"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// Use HCL's own result-type unification, including object-to-map and null
// conversions. Failure in an arm that might never be selected yields no proof.
func (a *expressionReader) conditionalArms(e *hclsyntax.ConditionalExpr, p position) ([2]cty.Value, bool) {
	var arms [2]cty.Value
	condition, err := convert.Convert(a.evaluate(e.Condition), cty.Bool)
	if err != nil || condition.IsMarked() || condition.IsKnown() || !a.publicExpression(e, a.scope, map[string]bool{}) {
		return arms, false
	}
	previous := a.err
	defer func() { a.err = previous }()
	left, right := a.evaluate(e.TrueResult), a.evaluate(e.FalseResult)
	if a.err != nil || left.ContainsMarked() || right.ContainsMarked() {
		return arms, false
	}
	if !left.IsWhollyKnown() || !right.IsWhollyKnown() {
		checked := map[hcl.Expression]bool{}
		for _, arm := range []hcl.Expression{e.TrueResult, e.FalseResult} {
			if !a.validationWithUnknownMessage(arm, p, checked) {
				return arms, false
			}
		}
	}
	replay := *e
	replay.TrueResult = &hclsyntax.LiteralValueExpr{Val: left}
	replay.FalseResult = &hclsyntax.LiteralValueExpr{Val: right}
	for i, test := range []cty.Value{cty.True, cty.False} {
		replay.Condition = &hclsyntax.LiteralValueExpr{Val: test}
		out, diags := replay.Value(nil)
		if diags.HasErrors() {
			return arms, false
		}
		arms[i] = out
	}
	return arms, true
}

// A public, typed message can vary while every selector argument stays fixed.
// Follow only supplied constructors and local aliases. Other computations can
// hide a caught error, convert a sibling, or reorder a partially known set.
func (a *expressionReader) validationWithUnknownMessage(expr hcl.Expression, p position, checked map[hcl.Expression]bool) bool {
	if p != jsonValue && p != encodedRule && p != validationList {
		return false
	}
	outer := a.scope
	expr, a.scope = a.localDefinition(expr)
	defer func() { a.scope = outer }()
	switch p {
	case validationList:
		items, d := hcl.ExprList(expr)
		if d.HasErrors() {
			return false
		}
		for _, item := range items {
			if !a.validationWithUnknownMessage(item, encodedRule, checked) {
				return false
			}
		}
		return true
	case encodedRule:
		arg := jsonEncodeArgument(expr)
		if arg == nil {
			// Authored JSON text already has the converted string value.
			return literalString(expr) != ""
		}
		expr = arg
	}
	if !a.suppliedTerm(expr, a.scope, checked) {
		return false
	}
	data := a.ordinaryValue(expr)
	if a.err != nil || !data.IsKnown() || data.IsNull() || data.ContainsMarked() || !data.Type().IsObjectType() || data.Type().HasDynamicTypes() {
		return false
	}
	for it := data.ElementIterator(); it.Next(); {
		key, member := it.Element()
		if !member.IsWhollyKnown() && (key.AsString() != "message" || member.Type() != cty.String) {
			return false
		}
	}
	return true
}

// Preserve HCL's converted value. For a partially known encoded string,
// its public jsonencode argument can still supply independently known members.
// Both alternatives use the conditional's range and path for shared findings.
func (a *expressionReader) conditionalValue(expr hcl.Expression, converted cty.Value, at origin, p position) value {
	result := fromValue(converted, at, p)
	if p != encodedRule && p != validationList || converted.IsWhollyKnown() {
		return result
	}
	outer, prior := a.scope, a.err
	expr, a.scope = a.localDefinition(expr)
	defer func() { a.scope, a.err = outer, prior }()
	switch p {
	case encodedRule:
		if arg := jsonEncodeArgument(expr); arg != nil && converted.Type() == cty.String {
			if data := a.evaluate(arg); a.err == nil {
				return fromValue(data, at, jsonValue)
			}
		}
	case validationList:
		// A tuple constructor preserves its slots through tuple-to-list
		// conversion. The converted element still determines the type.
		items, d := hcl.ExprList(expr)
		if !d.HasErrors() && result.kind == "array" && !result.set && len(items) == len(result.elements) {
			for i, el := range converted.AsValueSlice() {
				if !el.IsWhollyKnown() {
					result.elements[i] = a.conditionalValue(items[i], el, result.elements[i].at, encodedRule)
				}
			}
		}
	}
	return result
}

// Limit speculative checks for a single validation. Independent terms in the
// ordinary projection are still checked when the number of choices is larger.
const maxConditionalInputs = 5

func (a *diagnostics) checkChoices(v value, check func(*diagnostics, value)) {
	begin := len(*a)
	check(a, v)
	choices := map[*[2]value]uint{}
	first, changed := v.choose(choices, 0)
	if !changed || len(choices) > maxConditionalInputs {
		return
	}
	var common diagnostics
	check(&common, first)
	for mask := 1; len(common) > 0 && mask < 1<<len(choices); mask++ {
		var current diagnostics
		other, _ := v.choose(choices, mask)
		check(&current, other)
		common = common.shared(current)
	}
	for _, finding := range common {
		if !slices.Contains((*a)[begin:], finding) {
			*a = append(*a, finding)
		}
	}
}

func (d diagnostics) shared(other diagnostics) diagnostics {
	// A misplaced selector has the same cause and repair site even when
	// different concrete types reject it. Keep a concrete context if shared.
	present := make(map[diagnostic]bool, len(other))
	for _, finding := range other {
		present[finding] = true
		if finding.selector != "" {
			finding.context = ""
			present[finding] = true
		}
	}
	common := d[:0]
	for _, finding := range d {
		if finding.selector != "" && !present[finding] {
			finding.context = ""
		}
		if present[finding] {
			common = append(common, finding)
		}
	}
	return common
}

// A conditional can select an entire collection or field. In that case its
// field types, rule placement and sibling requirements must be checked together.
func (d *diagnostics) wholeChoice(v value, check func(*diagnostics, value)) bool {
	if v.choices == nil {
		return false
	}
	var left, right diagnostics
	first, second := v.choices[0], v.choices[1]
	first.use, second.use = v.use, v.use
	check(&left, first)
	check(&right, second)
	*d = append(*d, left.shared(right)...)
	return true
}

// The field and item types determine which validators apply. A common
// result must survive each eligible context, including an inapplicable one.
func (d *diagnostics) fieldChoice(v value, check func(*diagnostics, value)) bool {
	if d.wholeChoice(v, check) {
		return true
	}
	for _, key := range []string{"type", "link_type"} {
		if d.wholeChoice(v.get(key), func(out *diagnostics, selected value) {
			field := v
			field.members = maps.Clone(v.members)
			field.members[key] = selected
			check(out, field)
		}) {
			return true
		}
	}
	return false
}

// Reuse ordinary validation and source attribution for every possible value.
// Clone only containers enclosing a choice. The reader can share everything
// else between resource instances and between candidate results.
func (v value) choose(slots map[*[2]value]uint, mask int) (value, bool) {
	if v.choices != nil {
		slot, ok := slots[v.choices]
		if !ok {
			slot = uint(len(slots))
			slots[v.choices] = slot
		}
		out := v.choices[(mask>>slot)&1]
		out.keyAt, out.use = v.keyAt, v.use
		return out, true
	}
	changed := false
	for k, child := range v.members {
		if out, ok := child.choose(slots, mask); ok {
			if !changed {
				v.members = maps.Clone(v.members)
			}
			v.members[k] = out
			changed = true
		}
	}
	for i, child := range v.elements {
		if out, ok := child.choose(slots, mask); ok {
			if !changed {
				v.elements = slices.Clone(v.elements)
			}
			v.elements[i] = out
			changed = true
		}
	}
	return v, changed
}
