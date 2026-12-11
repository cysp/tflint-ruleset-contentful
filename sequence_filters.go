package main

import (
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

type filterKey struct {
	str  string
	null bool
}

func (k filterKey) value() cty.Value {
	if k.null {
		return cty.NullVal(cty.String)
	}
	return cty.StringVal(k.str)
}

type filterTerm struct {
	member cty.Value // the actual iterator value when the consumer does not convert to string
	key    filterKey
	source *value // nil when this occurrence is optional
	local  string // a direct local reference shared by possible first occurrences
}

const maxFilterTerms = 16 * 1024

type filterInput struct {
	verifyInputs       bool // finite decisions require successfully evaluated source terms
	preserveTypes      bool // keep element types for iteration through nested concatenations
	remaining          int
	terms              []filterTerm
	nonprimitive       bool
	allStrings         bool
	requiredString     bool
	hasNumber, hasBool bool // typed nulls also participate in set unification
	sort               bool
	set                bool
	unknownOrder       bool
}

// All three operations promote marks on any input element to the entire result.
// Inspect every possible segment for marks before retaining a mandatory term.
func (a *expressionReader) readFilteredSequence(call *hclsyntax.FunctionCallExpr, name string, p position) (value, bool) {
	policy := publicOnly
	if name == "sort" {
		policy = collectionInput
	}
	if !a.publicSources(call.Args[0], a.scope, map[string]bool{}, policy) {
		return value{}, false
	}
	if name == "sort" && !a.repeatableInputs(call.Args[0]) {
		return value{at: origin{Range: call.Range()}}, true
	}
	prior := a.err
	a.err = nil
	defer func() { a.err = prior }()
	if name == "compact" {
		if result, ok := a.compactFixedMembers(call, p); ok {
			return result, true
		}
	}
	input := filterInput{remaining: maxFilterTerms, allStrings: true, sort: name == "sort"}
	if _, ok := a.collectFilterInput(call.Args[0], p, &input); !ok || a.err != nil {
		// A public list with unknown contents leaves sort's result unknown.
		// Other operands of an enclosing concat can still be inspected.
		if name == "sort" && !a.evaluate(call.Args[0]).ContainsMarked() {
			return value{at: origin{Range: call.Range()}}, true
		}
		return value{}, false
	}
	result := value{kind: "array", at: origin{Range: call.Range()}}
	// Distinct accepts list(any). A mandatory string fixes the common
	// type for primitive members; an optional string alone cannot.
	if input.nonprimitive || name == "distinct" && !input.allStrings && !input.requiredString {
		result.addGap(0)
		return result, true
	}
	if name == "distinct" {
		input.distinct(&result, p.element())
		return result, true
	}
	if name == "sort" {
		// Terraform sorts strings lexicographically and rejects null elements.
		// Sort the optional terms too so their gaps move with them.
		if slices.ContainsFunc(input.terms, func(t filterTerm) bool { return t.key.null }) {
			result.addGap(0)
			return result, true
		}
		slices.SortStableFunc(input.terms, func(a, b filterTerm) int {
			return strings.Compare(a.key.str, b.key.str)
		})
		if input.unknownOrder {
			result.addGap(0)
		}
	}
	for _, term := range input.terms {
		if name == "compact" && (term.key.null || term.key.str == "") {
			continue
		}
		if term.source == nil {
			result.addGap(len(result.elements))
		} else {
			result.elements = append(result.elements, *term.source)
		}
	}
	if input.unknownOrder {
		result.addGap(len(result.elements))
	}
	return result, true
}

// Compact removes only null and empty strings after conversion to list(string).
// A known position can hold an unknown string whose prefix proves it survives.
func (a *expressionReader) compactFixedMembers(call *hclsyntax.FunctionCallExpr, p position) (value, bool) {
	arg := call.Args[0]
	raw := a.evaluate(arg)
	if !raw.IsKnown() || raw.IsNull() || raw.ContainsMarked() || raw.IsWhollyKnown() ||
		!raw.Type().IsListType() && !raw.Type().IsTupleType() || raw.LengthInt() > maxFilterTerms {
		return value{}, false
	}
	input := a.read(arg, p)
	if !input.hasFixedPositions() || len(input.elements) != raw.LengthInt() {
		return value{}, false
	}
	result := value{kind: "array", at: origin{Range: call.Range()}}
	// Contextual issues belong to this use; each member keeps its own source.
	result.use = &result.at
	for i, v := range raw.AsValueSlice() {
		// A dynamic value might resolve to a type that compact cannot convert.
		if v.Type() == cty.DynamicPseudoType && !v.IsNull() {
			return value{}, false
		}
		converted, err := convert.Convert(v, cty.String)
		source := input.placedElement(i)
		if err != nil || source.marked {
			return value{}, false
		}
		if converted.IsNull() || converted.IsKnown() && converted.AsString() == "" {
			continue
		}
		if !converted.IsKnown() && (!converted.Range().DefinitelyNotNull() || converted.Range().StringPrefix() == "") {
			result.addGap(len(result.elements))
			continue
		}
		result.elements = append(result.elements, filterSource(v, converted, source, p.element()))
	}
	return result, a.err == nil
}

// Report whether the successfully collected expression must produce a tuple.
func (a *expressionReader) collectFilterInput(e hcl.Expression, p position, input *filterInput) (tuple, ok bool) {
	// A small graph of concatenated local aliases can expand to many segments.
	if input.remaining == 0 {
		return false, false
	}
	input.remaining--
	var use *origin
	e = unwrapExpression(e)
	if tr, d := hcl.AbsTraversalForExpr(e); !d.HasErrors() && len(tr) == 2 && tr.RootName() == "local" {
		attr, ok := tr[1].(hcl.TraverseAttr)
		_, shadowed := a.scope["local"]
		if ok && !shadowed && a.locals[attr.Name] != nil {
			if a.visiting[attr.Name] {
				return false, false
			}
			if a.visiting == nil {
				a.visiting = map[string]bool{}
			}
			a.visiting[attr.Name] = true
			outer := a.scope
			a.scope = nil
			defer func() {
				delete(a.visiting, attr.Name)
				a.scope = outer
			}()
			use = &origin{Range: e.Range()}
			e = unwrapExpression(a.locals[attr.Name])
		}
	}
	raw := a.evaluate(e)
	if raw.ContainsMarked() || raw.IsNull() {
		return false, false
	}
	if raw.IsWhollyKnown() {
		if input.verifyInputs && !a.stableIterationSource(e, raw.RawEquals) {
			return false, false
		}
		traced := a.read(e, p)
		if use != nil {
			traced.use = use
		}
		return raw.Type().IsTupleType(), a.appendFilterTerms(input, e, raw, traced, false, p.element())
	}
	if cond, ok := e.(*hclsyntax.ConditionalExpr); ok {
		arms, public := a.conditionalArms(cond, nil)
		if !public {
			return false, false
		}
		if input.verifyInputs {
			// Check each pre-conversion arm before relying on its members.
			for _, branch := range []hcl.Expression{cond.TrueResult, cond.FalseResult} {
				if !a.stableIterationSource(branch, a.evaluate(branch).RawEquals) {
					return false, false
				}
			}
		}
		if arms[0].RawEquals(arms[1]) {
			traced := fromValue(arms[0], origin{Range: e.Range()}, p)
			return arms[0].Type().IsTupleType(), a.appendFilterTerms(input, e, arms[0], traced, false, p.element())
		}
		start := len(input.terms)
		if !a.appendFilterTerms(input, cond.TrueResult, arms[0], value{}, true, p.element()) {
			return false, false
		}
		middle := len(input.terms)
		if !a.appendFilterTerms(input, cond.FalseResult, arms[1], value{}, true, p.element()) {
			return false, false
		}
		if !input.nonprimitive {
			if input.set {
				a.retainSetMembers(input, start, middle, cond, arms[0].Type().IsSetType(), p.element())
			} else {
				a.retainFilterPrefix(input, start, middle, arms, origin{Range: cond.Range()}, p.element())
			}
		}
		return arms[0].Type().IsTupleType() && arms[1].Type().IsTupleType(), true
	}
	if call := nativeCall(e, "concat"); call != nil {
		start := len(input.terms)
		hasTuple := false
		for _, arg := range call.Args {
			argTuple, ok := a.collectFilterInput(arg, p, input)
			if !ok {
				return false, false
			}
			hasTuple = hasTuple || argTuple
		}
		// An unknown length can erase concat's cty return type. Any tuple
		// operand still guarantees a tuple, including through a nested alias.
		target := raw.Type()
		tuple := target.IsTupleType() || target == cty.DynamicPseudoType && hasTuple
		return tuple, !input.preserveTypes || tuple || convertIterationList(target, input.terms[start:], &input.remaining)
	}
	if input.sort && raw.IsKnown() && (raw.Type().IsTupleType() || raw.Type().IsListType()) {
		traced := a.read(e, p)
		if use != nil {
			traced.use = use
		}
		return raw.Type().IsTupleType(), a.appendFilterTerms(input, e, raw, traced, false, p.element())
	}
	if use != nil {
		// A local definition may itself be an alias.
		return a.collectFilterInput(e, p, input)
	}
	return false, false
}

// A common prefix contributes once, before either arm's optional remainder.
// Compare HCL's converted values, keeping their shared local when it supplied
// that same value before the filter's string conversion.
func (a *expressionReader) retainFilterPrefix(in *filterInput, start, middle int, arms [2]cty.Value, at origin, p position) {
	left, right := in.terms[start:middle], in.terms[middle:]
	n := 0
	for n < min(len(left), len(right)) {
		index := cty.NumberIntVal(int64(n))
		raw := arms[0].Index(index)
		if !raw.RawEquals(arms[1].Index(index)) {
			break
		}
		term := &left[n]
		converted := term.key.value()
		var source value
		if def := a.locals[term.local]; def != nil && term.local == right[n].local && a.evaluate(def).RawEquals(converted) {
			source = a.read(def, p)
		} else {
			term.local = ""
			source = fromValue(converted, at.child(strconv.Itoa(n)), p)
		}
		term.source = &source
		in.requiredString = in.requiredString || raw.Type() == cty.String && !raw.IsNull()
		n++
	}
	in.terms = slices.Delete(in.terms, middle, middle+n)
}

// Compact and sort convert to list(string). Distinct uses the same conversion only
// when all possible non-null members are strings or a required string forces
// the common primitive type. Preserve the authored term through identity conversions.
func (a *expressionReader) appendFilterTerms(in *filterInput, e hcl.Expression, raw cty.Value, traced value, optional bool, p position) bool {
	unordered := in.set && raw.Type().IsSetType()
	if raw.IsNull() || !unordered && !raw.Type().IsListType() && !raw.Type().IsTupleType() {
		return false
	}
	n := raw.LengthInt()
	if n > in.remaining || !optional && !unordered && (!traced.hasFixedPositions() || len(traced.elements) != n) {
		return false
	}
	in.remaining -= n
	exprs, diags := hcl.ExprList(e)
	_, shadowed := a.scope["local"]
	for i, v := range raw.AsValueSlice() {
		if !v.Type().IsPrimitiveType() && v.Type() != cty.DynamicPseudoType {
			in.nonprimitive = true
			continue
		}
		in.hasNumber = in.hasNumber || v.Type() == cty.Number
		in.hasBool = in.hasBool || v.Type() == cty.Bool
		converted, err := convert.Convert(v, cty.String)
		if err != nil {
			return false
		}
		if !converted.IsKnown() {
			if !in.sort || v.Type() == cty.DynamicPseudoType || !converted.Range().DefinitelyNotNull() || traced.elements[i].marked {
				return false
			}
			// This public string can sort before or after any known member.
			in.unknownOrder = true
			continue
		}
		t := filterTerm{key: filterKey{null: converted.IsNull()}}
		if in.preserveTypes {
			t.member = v
		}
		if !shadowed && !diags.HasErrors() && len(exprs) == n {
			if tr, d := hcl.AbsTraversalForExpr(exprs[i]); !d.HasErrors() && len(tr) == 2 && tr.RootName() == "local" {
				if attr, ok := tr[1].(hcl.TraverseAttr); ok {
					t.local = attr.Name
				}
			}
		}
		if !t.key.null {
			t.key.str = converted.AsString()
			in.allStrings = in.allStrings && v.Type() == cty.String
			in.requiredString = in.requiredString || !optional && v.Type() == cty.String
		}
		if !optional {
			var source value
			if unordered {
				// A known set from an opaque expression has no authored index.
				at := origin{Range: e.Range()}
				if n > 1 {
					// These are indexes in the fully known, serialized input.
					// They identify source members even when the result has no order.
					site := at.child(strconv.Itoa(i))
					at.source = &site
				}
				source = fromValue(v, at, p)
			} else {
				source = traced.placedElement(i)
			}
			if source.marked {
				return false
			}
			source = filterSource(v, converted, source, p)
			t.source = &source
		}
		in.terms = append(in.terms, t)
	}
	return true
}

// String conversions preserve source locations. Only unchanged strings can
// carry an authored projection of the value itself.
func filterSource(original, converted cty.Value, source value, p position) value {
	if original.Type() == cty.String {
		return source
	}
	updated := fromValue(converted, source.at, p)
	updated.use = source.use
	return updated
}

type occurrence struct {
	first, required int
	canMove         bool
	local           string
}

func (in filterInput) distinct(out *value, p position) {
	occurrences := map[filterKey]occurrence{}
	runStart := 0
	for i, t := range in.terms {
		if i > 0 && t.key != in.terms[i-1].key {
			runStart = i
		}
		seen, ok := occurrences[t.key]
		if !ok {
			seen = occurrence{first: i, required: -1, local: t.local}
		} else if seen.required < 0 && seen.local != t.local {
			seen.local = ""
		}
		if t.source != nil && seen.required < 0 {
			seen.required = i
			seen.canMove = seen.first < runStart
		}
		occurrences[t.key] = seen
	}
	for i, t := range in.terms {
		seen := occurrences[t.key]
		if seen.required < 0 || i < seen.required && seen.canMove {
			out.addGap(len(out.elements))
			continue
		}
		if i != seen.required {
			continue
		}
		source := *t.source
		if seen.first != i && seen.local == "" {
			// Several authored occurrences can supply the first equal value.
			at := out.elementOrigin(out.at, len(out.elements))
			source = fromValue(t.key.value(), at.withSource(source.at), p)
		}
		out.elements = append(out.elements, source)
		// An earlier optional occurrence can reorder other mandatory values.
		// Neither forward nor backward indexing may select across that interval.
		if seen.canMove {
			out.addGap(len(out.elements))
		}
	}
}
