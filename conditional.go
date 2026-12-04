package main

import (
	"maps"
	"slices"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// Use HCL's own result-type unification, including object-to-map and null
// conversions. Failure in an arm that might never be selected yields no proof.
func (a *expressionReader) conditionalArms(e *hclsyntax.ConditionalExpr) ([2]cty.Value, bool) {
	var arms [2]cty.Value
	condition, err := convert.Convert(a.evaluate(e.Condition), cty.Bool)
	if err != nil || condition.IsMarked() || condition.IsKnown() || !a.publicExpression(e, a.scope, map[string]bool{}) {
		return arms, false
	}
	previous := a.err
	defer func() { a.err = previous }()
	left, right := a.evaluate(e.TrueResult), a.evaluate(e.FalseResult)
	if !left.IsWhollyKnown() || !right.IsWhollyKnown() || left.ContainsMarked() || right.ContainsMarked() {
		return arms, false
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
