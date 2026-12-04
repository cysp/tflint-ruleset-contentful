package main

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// Every key is possible. A non-nil source witnesses guaranteed membership
// after conversion to the common string element type.
type stringMembers map[filterKey]filterTerm

// Union can obtain one value from several independent sites. A shared local
// keeps its repair location. Otherwise point at the combining expression and
// keep one authored witness to distinguish errors inside the member.
func (m stringMembers) include(t filterTerm, at origin, p position) {
	other, seen := m[t.key]
	if !seen {
		m[t.key] = t
		return
	}
	if other.source != nil {
		t.source = other.source
	}
	if t.local == "" || t.local != other.local {
		t.local = ""
		if t.source != nil {
			witness := t.source.at
			if witness.Range != at.Range {
				at.source = &witness
				member := fromValue(t.key.value(), at, p)
				t.source = &member
			}
		}
	}
	m[t.key] = t
}

func (a *expressionReader) readStringSet(call *hclsyntax.FunctionCallExpr, name string, p position, bound boundValue) (value, bool) {
	outer := a.scope
	defer func() { a.scope = outer }()
	budget := maxFilterTerms
	source := a.setSource(call, &budget)
	op := source.op
	if op == nil {
		return value{}, false
	}
	a.scope = source.scope
	host := a.evaluate(op)
	if host.IsWhollyKnown() {
		return value{}, false
	}
	at := origin{Range: call.Range()}
	// An optional nested mark can protect the whole set. Once the inputs
	// are public, failure to establish members delegates to the host.
	if host.ContainsMarked() || !a.publicSources(op, a.scope, map[string]bool{}, collectionInput) {
		return value{at: at, marked: true}, true
	}
	// A fully bound enclosing attribute can supply opaque computations.
	a.scope = outer
	out := a.effective(call, bound)
	if out.IsMarked() || out.IsWhollyKnown() {
		return fromValue(out, at, p), true
	}
	a.scope = source.scope
	if !a.repeatableInputs(op) {
		return value{at: at}, true
	}
	prior := a.err
	a.err = nil
	defer func() { a.err = prior }()
	set := a.setOperationMembers(op, p, &budget).afterSort(source.requiresNonNull)
	if set == nil || a.err != nil {
		return value{}, false
	}
	result := value{kind: "array", at: at, set: name != "sort" && name != "tolist"}
	result.use = &result.at
	keys := slices.Collect(maps.Keys(set))
	if source.ordered {
		slices.SortFunc(keys, func(a, b filterKey) int { return strings.Compare(a.str, b.str) })
	}
	if !source.ordered && len(keys) > 1 {
		result.addGap(0)
	}
	for _, key := range keys {
		if src := set[key].source; src != nil {
			result.elements = append(result.elements, *src)
		} else {
			result.addGap(len(result.elements))
		}
	}
	if !source.ordered && len(keys) > 1 {
		result.addGap(len(result.elements))
	}
	return result, true
}

type setSource struct {
	op              *hclsyntax.FunctionCallExpr
	scope           iterationScope
	ordered         bool
	requiresNonNull bool
}

// Converting a finite string set to a list and back preserves membership.
// Sorting also preserves it when every possible member is non-null.
func (a *expressionReader) setSource(e hcl.Expression, budget *int) setSource {
	outer := a.scope
	defer func() { a.scope = outer }()
	var source setSource
	var ordering string
	for *budget > 0 {
		e, a.scope = a.localDefinition(e)
		if op := setOperation(e); op != nil {
			source.op, source.scope, source.ordered = op, a.scope, ordering == "sort"
			return source
		}
		call, ok := e.(*hclsyntax.FunctionCallExpr)
		if !ok {
			break
		}
		name := strings.TrimPrefix(call.Name, "core::")
		if name != "tolist" && name != "toset" && name != "sort" {
			break
		}
		call = nativeCall(call, name)
		if call == nil || len(call.Args) != 1 {
			break
		}
		if name != "tolist" && ordering == "" {
			ordering = name
		}
		source.requiresNonNull = source.requiresNonNull || name == "sort"
		e = call.Args[0]
		*budget--
	}
	return setSource{}
}

func (m stringMembers) afterSort(sorted bool) stringMembers {
	if _, possibleNull := m[filterKey{null: true}]; sorted && possibleNull {
		return nil
	}
	return m
}

func setOperation(e hcl.Expression) *hclsyntax.FunctionCallExpr {
	call, ok := e.(*hclsyntax.FunctionCallExpr)
	if !ok {
		return nil
	}
	name := strings.TrimPrefix(call.Name, "core::")
	switch name {
	case "setunion", "setsubtract", "setintersection":
		// Keep the authored call as the identity of a module-scoped proof.
		// Normalize its arguments only when the proof actually runs.
		if !call.ExpandFinal || expansionTuple(call) != nil {
			return call
		}
	}
	return nil
}

func (a *expressionReader) setOperationMembers(op *hclsyntax.FunctionCallExpr, p position, budget *int) stringMembers {
	name := strings.TrimPrefix(op.Name, "core::")
	op = nativeCall(op, name)
	if len(op.Args) == 0 || name == "setsubtract" && len(op.Args) != 2 || len(op.Args) > *budget {
		return nil
	}
	*budget -= len(op.Args)
	var result stringMembers
	stableString := false
	for i, arg := range op.Args {
		members, stringsKnown := a.setOperandMembers(arg, p, budget)
		if members == nil {
			return nil
		}
		stableString = stableString || stringsKnown
		if i == 0 {
			result = members
			continue
		}
		if len(members) > *budget {
			return nil
		}
		*budget -= len(members)
		switch name {
		case "setunion":
			for _, term := range members {
				result.include(term, origin{Range: op.Range()}, p.element())
			}
		case "setsubtract":
			for k, right := range members {
				if right.source != nil {
					delete(result, k)
				} else if left, present := result[k]; present {
					left.source = nil
					result[k] = left
				}
			}
		case "setintersection":
			// Scan the new operand once, keeping A's source where both
			// operands guarantee the member.
			for k, right := range members {
				if left, possible := result[k]; !possible {
					delete(members, k)
				} else if right.source != nil {
					members[k] = left
				}
			}
			result = members
		}
	}
	if !stableString {
		return nil
	}
	return result
}

func (a *expressionReader) setOperandMembers(e hcl.Expression, p position, budget *int) (stringMembers, bool) {
	outer := a.scope
	defer func() { a.scope = outer }()
	e, a.scope = a.localDefinition(e)
	if e == nil || *budget <= 0 {
		return nil, false
	}
	if cond, ok := e.(*hclsyntax.ConditionalExpr); ok {
		if branch := a.selectedBranch(cond, nil); branch != nil {
			if !a.stableIterationSource(cond.Condition, a.evaluate(cond.Condition).RawEquals) {
				return nil, false
			}
			*budget--
			return a.setOperandMembers(branch, p, budget)
		}
	}
	raw := a.evaluate(e)
	if raw.ContainsMarked() || raw.IsNull() {
		return nil, false
	}
	if source := a.setSource(e, budget); source.op != nil {
		a.scope = source.scope
		members := a.setOperationMembers(source.op, p, budget).afterSort(source.requiresNonNull)
		return members, members != nil
	}
	source := e
	if toset := nativeCall(e, "toset"); toset != nil && len(toset.Args) == 1 {
		source = toset.Args[0]
	}
	knownString := false
	if raw.IsWhollyKnown() {
		converted, err := convert.Convert(raw, cty.Set(cty.DynamicPseudoType))
		if err != nil || converted.IsNull() {
			return nil, false
		}
		knownString = converted.Type().ElementType() == cty.String
	}
	input := filterInput{remaining: *budget, allStrings: true, set: true, verifyInputs: true}
	if _, ok := a.collectFilterInput(source, p, &input); !ok || input.nonprimitive {
		return nil, false
	}
	*budget = input.remaining
	// A partial tuple of multiple primitive types needs a guaranteed string
	// to establish its common type. A bool/number mix can fail as a set
	// even when a different operand would later require strings.
	if !raw.IsWhollyKnown() && input.hasNumber && input.hasBool && !input.requiredString {
		return nil, false
	}
	members := stringMembers{}
	for _, term := range input.terms {
		members.include(term, origin{Range: e.Range()}, p.element())
		knownString = knownString || input.allStrings && term.source != nil && !term.key.null
	}
	return members, knownString || input.requiredString
}

// Order is immaterial to set membership. A value in both arms contributes
// once even when its position differs. The remaining terms stay optional.
func (a *expressionReader) retainSetMembers(in *filterInput, start, middle int, cond *hclsyntax.ConditionalExpr, unorderedArm bool, p position) {
	left, right := in.terms[start:middle], in.terms[middle:]
	other := map[filterKey]int{}
	for i, t := range right {
		other[t.key] = i
	}
	for i := range left {
		t := &left[i]
		j, ok := other[t.key]
		if !ok {
			continue
		}
		v := t.key.value()
		example := origin{Range: cond.TrueResult.Range()}
		if !unorderedArm {
			example = example.child(strconv.Itoa(i))
		}
		at := origin{Range: cond.Range(), source: &example}
		src := fromValue(v, at, p)
		if def := a.locals[t.local]; t.local != "" && right[j].local == t.local && def != nil && a.evaluate(def).RawEquals(v) {
			src = a.read(def, p)
		}
		t.source = &src
	}
}
