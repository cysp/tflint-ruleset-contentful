package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	hcljson "github.com/hashicorp/hcl/v2/json"
	"github.com/terraform-linters/tflint-plugin-sdk/tflint"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function"
)

// A path disambiguates descendants of a serialized or computed value whose
// only available HCL range is the expression supplying the entire value.
type origin struct {
	hcl.Range
	path    string
	inputs  []hcl.Range // child-module argument references for a computed value
	inexact bool        // the path ends at a collection whose next index is unknown
	source  *origin     // authored term when its position at the use is unknown
}

var escapePointerToken = strings.NewReplacer("~", "~0", "/", "~1")

func (o origin) child(key string) origin {
	if !o.inexact {
		o.path += "/" + escapePointerToken.Replace(key)
	} else if o.source != nil {
		child := o.source.child(key)
		o.source = &child
	}
	return o
}

// A partially known sequence stores only definite elements. Elements at and
// after the first gap still exist, but their output indexes are unknown.
type sequenceShape struct {
	firstGap *int
	lastGap  int  // definite elements at and after this offset form a fixed suffix
	tuple    bool // the authored result is a tuple even when cty cannot type it yet
	set      bool // iterable but unavailable to Terraform's positional operators
}

func (s *sequenceShape) addGap(i int) {
	if s.firstGap == nil {
		s.firstGap = new(i)
	}
	s.lastGap = i
}

func (s sequenceShape) fixedIndex(i int) bool {
	return s.firstGap == nil || i < *s.firstGap
}

func (s sequenceShape) elementOrigin(at origin, i int) origin {
	if !s.fixedIndex(i) {
		at.inexact = true
		return at
	}
	return at.child(strconv.Itoa(i))
}

// Keep the expression ranges and the known members of partially known objects.
// A missing member and an explicitly unknown member have different meanings.
type value struct {
	sequenceShape
	kind        string // "" is unknown
	at, keyAt   origin
	use         *origin // local reference placing this value in its surrounding context
	str         string
	number      *big.Float // evaluated Terraform number
	literal     *decimal   // authored JSON number
	members     map[string]value
	elements    []value
	unknownKeys bool
	choices     *[2]value // HCL-converted results of an unresolved public conditional

	marked           bool // protected, including when an unresolved operation can promote a nested mark
	partialSetMember bool // may coalesce with another member when its value becomes known
}

func (v value) get(k string) value { return v.members[k] }
func (v value) keys() []string {
	return slices.Sorted(maps.Keys(v.members))
}

func (v value) hasFixedPositions() bool {
	return v.kind == "array" && v.firstGap == nil && !slices.ContainsFunc(v.elements, func(el value) bool { return el.partialSetMember })
}

// A rule can be valid in one field and invalid in another. Keep the local
// reference for errors about placement, and use the definition for errors
// intrinsic to the value. Selecting a child of a shared whole collection
// retains the child's path at the reference.
func (v value) placement(fallback origin) origin {
	if v.use != nil {
		return v.use.withSource(fallback)
	}
	return fallback
}

func (v value) placed(child value, key string) value {
	if v.use != nil {
		at := v.use.child(key)
		child.use = &at
	}
	return child
}

func (v value) placedMember(key string) value {
	return v.placed(v.get(key), key)
}

func (v value) placedElement(i int) value {
	child := v.elements[i]
	if v.use != nil {
		at := v.elementOrigin(*v.use, i)
		child.use = &at
	}
	return child
}

func (v *value) appendSequence(part value) {
	if part.firstGap != nil {
		v.addGap(len(v.elements) + *part.firstGap)
		v.lastGap = len(v.elements) + part.lastGap
	}
	for i := range part.elements {
		v.elements = append(v.elements, part.placedElement(i))
	}
}

type expressionReader struct {
	files             map[string]*hcl.File
	moduleSetMembers  map[*hclsyntax.FunctionCallExpr]stringMembers
	sequences         map[sequenceProjection]value
	objectSources     map[hcl.Expression]map[string]hcl.KeyValuePair
	staticMemberIndex map[*hclsyntax.ObjectConsExpr]*staticObject
	conversions       map[*hclsyntax.FunctionCallExpr]*collectionConversion
	projections       map[*hclsyntax.ForExpr]*forProjection
	zipmaps           map[*hclsyntax.FunctionCallExpr]*zipmapProjection
	runner            tflint.Runner
	childModule       bool
	rootVars          map[string]rootVariable
	scope             iterationScope
	funcs             map[string]function.Function
	root              string
	moduleValues      map[hcl.Range]cty.Value
	decisions         map[hcl.Range]bool
	protectedOperands map[protectedOperandKey]cty.Value
	locals            map[string]hcl.Expression
	visiting          map[string]bool
	err               error
}

type position interface {
	element() position
	member(string) position
}

type schemaPosition int

const (
	jsonValue schemaPosition = iota
	fieldList
	fieldObject
	validationList
	encodedRule
	ignored
	spaceIDAttribute
)

func (p schemaPosition) element() position {
	switch p {
	case fieldList:
		return fieldObject
	case validationList:
		return encodedRule
	default:
		return jsonValue
	}
}

func (p schemaPosition) member(key string) position {
	if p == fieldObject {
		switch key {
		case "type", "link_type":
			return jsonValue
		case "items":
			return fieldObject
		case "validations":
			return validationList
		default:
			return ignored
		}
	}
	return jsonValue
}

// Each mapping member is consumed at the same schema position.
type uniformMembers struct{ position }

func (p uniformMembers) member(string) position { return p.position }

func (a *expressionReader) readValues(call *hclsyntax.FunctionCallExpr, p position, bound boundValue) (value, bool) {
	if len(call.Args) != 1 {
		return value{}, false
	}
	host := a.effective(call, bound)
	if !host.IsKnown() || host.IsNull() || host.IsMarked() || host.IsWhollyKnown() {
		return value{}, false
	}
	input := a.read(call.Args[0], uniformMembers{p.element()})
	if input.kind != "object" || input.unknownKeys || len(input.members) != host.LengthInt() {
		return value{}, false
	}
	result := value{kind: "array", at: origin{Range: call.Range()}, tuple: host.Type().IsTupleType()}
	for _, key := range input.keys() {
		result.elements = append(result.elements, input.placedMember(key))
	}
	return supplementSequence(host, result, p), true
}

func (a *expressionReader) evaluate(e hcl.Expression) cty.Value {
	raw := a.ordinaryValue(e)
	if ty := raw.Type(); raw.IsKnown() || raw.IsMarked() || a.err != nil || ty != cty.DynamicPseudoType && ty != cty.Number && ty != cty.Bool {
		return raw
	}
	// Only a successful scalar refinement may supplement ordinary evaluation.
	// Failed probes of an unused operand cannot introduce a diagnostic.
	defer func() { a.err = nil }()
	budget := maxFilterTerms
	if v := a.setScalar(e, &budget); v != cty.NilVal && a.err == nil {
		return v
	}
	return raw
}

func (a *expressionReader) ordinaryValue(e hcl.Expression) cty.Value {
	// JSON syntax with a nil evaluation context treats templates as literal
	// text. A non-nil empty context evaluates constant templates correctly.
	if v, d := e.Value(&hcl.EvalContext{}); !d.HasErrors() {
		return v
	}
	if e.Range().Filename == decodedTemplateFile || a.scope.dependsOn(e) {
		// Source tracing probes intermediate expressions. Only the effective
		// expression can establish an error in the selected instance.
		v, _ := a.inScope(e, nil)
		return v
	}
	return a.moduleValue(e)
}

func (a *expressionReader) hostValue(e hcl.Expression) cty.Value {
	if v, ok := a.moduleValues[e.Range()]; ok {
		return v
	}
	var v cty.Value
	if err := a.runner.EvaluateExpr(e, &v, nil); err != nil {
		if a.err == nil {
			a.err = err
		}
		return cty.DynamicVal
	}
	if a.moduleValues == nil {
		a.moduleValues = map[hcl.Range]cty.Value{}
	}
	a.moduleValues[e.Range()] = v
	return v
}

func unwrapExpression(e hcl.Expression) hcl.Expression {
	for {
		switch expr := e.(type) {
		case *hclsyntax.ParenthesesExpr:
			e = expr.Expression
		case *hclsyntax.TemplateWrapExpr:
			e = expr.Wrapped
		default:
			return e
		}
	}
}

func (a *expressionReader) read(e hcl.Expression, p position) value {
	return a.readBound(e, p, nil)
}

func (a *expressionReader) readBound(e hcl.Expression, p position, bound boundValue) value {
	e = unwrapExpression(e)
	at := origin{Range: e.Range()}
	if hcljson.IsJSONExpression(e) {
		if partial, ok := a.readJSONTemplate(e, p, bound); ok {
			return partial
		}
	}
	if result, ok := a.readReference(e, p, nil, bound); ok {
		// A scalar used in a comparison can carry two independent repair
		// sites: the expression using it and the source for this iteration.
		// An encoded validation is also a single Terraform string, even when
		// its decoded value is an object. Other collections keep their
		// children's individual placements.
		if !a.scope.dependsOn(e) {
			result.use = &at
		} else if p == encodedRule || result.kind == "number" || result.kind == "string" || result.kind == "boolean" {
			source := result.placement(result.at)
			if source.Range != at.Range {
				if a.childModule {
					// TFLint maps the supplying expression to the caller's argument.
					at, source = source, at
				}
				at.source = &source
				result.use = &at
			}
		}
		return result
	}
	if call, ok := e.(*hclsyntax.FunctionCallExpr); ok && !call.ExpandFinal {
		switch strings.TrimPrefix(call.Name, "core::") {
		case "lookup", "try":
			if result, ok := a.readMapFallback(call, p, bound); ok {
				return result
			}
		}
	}
	if call := nativeCall(e, "merge"); call != nil && p != encodedRule {
		return a.readMerge(call, p, bound)
	}
	switch n := e.(type) {
	case *hclsyntax.ConditionalExpr:
		if branch := a.selectedBranch(n, bound); branch != nil {
			return a.readBound(branch, p, bound)
		}
		if _, project := p.(schemaPosition); project && p != spaceIDAttribute {
			if arms, ok := a.conditionalArms(n, p); ok {
				v := a.readEvaluated(e, p, bound)
				if v.kind == "" && !v.marked {
					v.choices = &[2]value{
						a.conditionalValue(n.TrueResult, arms[0], at, p),
						a.conditionalValue(n.FalseResult, arms[1], at, p),
					}
				}
				return v
			}
		}
	case *hclsyntax.ForExpr:
		if result, ok := a.readFor(n, p, bound); ok {
			return result
		}
	}
	if p == encodedRule {
		if arg := jsonEncodeArgument(e); arg != nil {
			return a.readBound(arg, jsonValue, bound.decoded())
		}
		return a.readEvaluated(e, p, bound)
	}
	if result, ok := a.readSequenceCall(e, p, bound); ok {
		return result
	}
	if pairs, d := hcl.ExprMap(e); !d.HasErrors() {
		keys := a.unmarkedKeys(pairs)
		if keys == nil {
			return value{at: at}
		}
		obj := value{kind: "object", at: at, members: map[string]value{}}
		for i, pair := range pairs {
			key, ok := objectKey(keys[i])
			if !ok {
				obj.unknownKeys = true
				// A later computed key may overwrite an earlier value. Its name
				// still exists, so selector counts and unknown-key checks remain valid.
				for name, v := range obj.members {
					obj.members[name] = value{at: v.at, keyAt: v.keyAt}
				}
				continue
			}
			if child := p.member(key); child != ignored {
				v := a.readBound(pair.Value, child, bound.child(cty.StringVal(key)))
				v.keyAt = a.keyOrigin(pair.Key)
				obj.members[key] = v
			}
		}
		return obj
	}
	if exprs, d := hcl.ExprList(e); !d.HasErrors() {
		list := value{kind: "array", at: at}
		for i, expr := range exprs {
			list.elements = append(list.elements, a.readBound(expr, p.element(), bound.child(cty.NumberIntVal(int64(i)))))
		}
		return list
	}
	return a.readEvaluated(e, p, bound)
}

// An interpolation-only JSON template has native HCL semantics. Preserve known
// siblings inside it with the same reader. Its decoded byte offsets cannot be
// used to ask the SDK about fragments or to locate a finding in the JSON file.
const decodedTemplateFile = "<decoded Terraform JSON template>"

func (a *expressionReader) readJSONTemplate(e hcl.Expression, p position, bound boundValue) (value, bool) {
	wrap, _ := jsonTemplate(e).(*hclsyntax.TemplateWrapExpr)
	if wrap == nil {
		return value{}, false
	}
	evaluated := a.effective(e, bound)
	at := origin{Range: e.Range()}
	_, marks := evaluated.Unmark()
	delete(marks, unobservedInput{})
	if len(marks) > 0 || evaluated.IsWhollyKnown() && !a.templateNeedsMask(wrap.Wrapped) {
		return fromValue(evaluated, at, p), true
	}
	v := a.readBound(wrap.Wrapped, p, func() cty.Value { return evaluated })
	v.placeTemplate(at)
	return v, true
}

func jsonTemplate(e hcl.Expression) hclsyntax.Expression {
	if !hcljson.IsJSONExpression(e) {
		return nil
	}
	raw := literalString(e)
	if !strings.Contains(raw, "${") && !strings.Contains(raw, "%{") {
		return nil
	}
	expr, d := hclsyntax.ParseTemplate([]byte(raw), decodedTemplateFile, hcl.InitialPos)
	if d.HasErrors() {
		return nil
	}
	return expr
}

func (v *value) placeTemplate(at origin) {
	if v.choices != nil {
		choices := *v.choices
		for i := range choices {
			choices[i].placeTemplate(at)
		}
		v.choices = &choices
	}
	if v.at.Filename == decodedTemplateFile {
		if v.kind == "duplicate JSON member" && !at.inexact {
			at.path += v.at.path
		}
		v.at = at.withSource(v.at)
	}
	if v.keyAt.Filename == decodedTemplateFile {
		v.keyAt = at.withSource(v.keyAt)
	}
	if v.use != nil && v.use.Filename == decodedTemplateFile {
		placed := at.withSource(*v.use)
		v.use = &placed
	}
	for k, child := range v.members {
		child.placeTemplate(at.child(k))
		v.members[k] = child
	}
	for i := range v.elements {
		v.elements[i].placeTemplate(v.elementOrigin(at, i))
	}
}

func (o origin) withSource(source origin) origin {
	if o.inexact && o.source == nil && source.Start.Line != 0 {
		o.source = &source
	}
	return o
}

func nativeCall(e hcl.Expression, name string) *hclsyntax.FunctionCallExpr {
	call, ok := e.(*hclsyntax.FunctionCallExpr)
	if !ok || strings.TrimPrefix(call.Name, "core::") != name {
		return nil
	}
	if !call.ExpandFinal {
		return call
	}
	// A tuple constructor supplies one authored expression per argument.
	// An opaque expanded collection still needs host evaluation.
	tuple := expansionTuple(call)
	if tuple == nil {
		return nil
	}
	expanded := *call
	expanded.Args = slices.Concat(call.Args[:len(call.Args)-1], tuple.Exprs)
	expanded.ExpandFinal = false
	return &expanded
}

func expansionTuple(call *hclsyntax.FunctionCallExpr) *hclsyntax.TupleConsExpr {
	tuple, _ := unwrapExpression(call.Args[len(call.Args)-1]).(*hclsyntax.TupleConsExpr)
	return tuple
}

func jsonEncodeArgument(e hcl.Expression) hcl.Expression {
	if call := nativeCall(e, "jsonencode"); call != nil && len(call.Args) == 1 {
		return call.Args[0]
	}
	return nil
}

// HCL object constructors convert primitive keys to strings.
func objectKey(v cty.Value) (string, bool) {
	if v.IsMarked() || !v.IsKnown() || v.IsNull() {
		return "", false
	}
	v, err := convert.Convert(v, cty.String)
	if err != nil {
		return "", false
	}
	return v.AsString(), true
}

// HCL propagates a mark on any key to the whole object. Check keys before
// inspecting member values, including when only one member is selected.
func (a *expressionReader) unmarkedKeys(pairs []hcl.KeyValuePair) []cty.Value {
	keys := make([]cty.Value, len(pairs))
	for i, pair := range pairs {
		keys[i] = a.evaluate(pair.Key)
		if keys[i].IsMarked() {
			return nil
		}
	}
	return keys
}

// A key and its value are independently authored expressions in an HCL object.
type sourceStep struct {
	index        cty.Value
	selectKey    bool
	sequenceSlot bool // known list or tuple position, never an object attribute
}

func (a *expressionReader) selectExpression(e hcl.Expression, step sourceStep) (selected hcl.Expression, marked bool) {
	// ExprList copies an entire native tuple for each selected instance.
	if tuple, ok := e.(*hclsyntax.TupleConsExpr); ok {
		if i, ok := sequenceIndex(step.index, len(tuple.Exprs)); ok && !step.selectKey {
			return tuple.Exprs[i], false
		}
		return nil, false
	}
	members, cached := a.objectSources[e]
	if !cached || a.scope != nil {
		pairs, diags := hcl.ExprMap(e)
		if diags.HasErrors() {
			if elements, d := hcl.ExprList(e); !d.HasErrors() && !step.selectKey {
				if i, ok := sequenceIndex(step.index, len(elements)); ok {
					return elements[i], false
				}
			}
			return nil, false
		}
		members = map[string]hcl.KeyValuePair{}
		for _, pair := range pairs {
			k := a.evaluate(pair.Key)
			if k.IsMarked() {
				members = nil
				break
			}
			if name, known := objectKey(k); known {
				members[name] = pair
			} else {
				// This key may overwrite any earlier member.
				clear(members)
			}
		}
		if a.scope == nil {
			if a.objectSources == nil {
				a.objectSources = map[hcl.Expression]map[string]hcl.KeyValuePair{}
			}
			a.objectSources[e] = members
		}
	}
	if members == nil {
		return nil, true
	}
	name, ok := objectKey(step.index)
	if !ok {
		return nil, false
	}
	member := members[name]
	if step.selectKey {
		return member.Key, false
	}
	return member.Value, false
}

func sequenceIndex(key cty.Value, length int) (int, bool) {
	i, ok := integerIndex(key)
	return i, ok && i >= 0 && i < length
}

func integerIndex(key cty.Value) (int, bool) {
	number, err := convert.Convert(key, cty.Number)
	if err != nil || number.IsMarked() || number.IsNull() || !number.IsKnown() {
		return 0, false
	}
	i, acc := number.AsBigFloat().Int64()
	return int(i), acc == big.Exact && int64(int(i)) == i
}

func fromValue(v cty.Value, at origin, p position) value {
	n := value{at: at, marked: v.IsMarked()}
	if n.marked || !v.IsKnown() {
		return n
	}
	if p == spaceIDAttribute {
		var err error
		v, err = convert.Convert(v, cty.String)
		if err != nil {
			return n
		}
	}
	if p == encodedRule {
		// Terraform owns the outer attribute type.
		if v.IsNull() || v.Type() != cty.String {
			return n
		}
		decoded := value{at: at}
		if err := json.Unmarshal([]byte(v.AsString()), &decoded, jsontext.AllowInvalidUTF8(true)); err != nil {
			if syntax, ok := errors.AsType[*jsontext.SyntacticError](err); ok && syntax.Err == jsontext.ErrDuplicateName {
				n.kind = "duplicate JSON member"
				n.at.path += string(syntax.JSONPointer)
				return n
			}
			n.kind = "malformed JSON"
			return n
		}
		return decoded
	}
	if v.IsNull() {
		n.kind = "null"
		return n
	}
	ty := v.Type()
	switch {
	case ty == cty.String:
		n.kind = "string"
		n.str = v.AsString()
	case ty == cty.Number:
		n.kind = "number"
		n.number = v.AsBigFloat()
	case ty == cty.Bool:
		n.kind = "boolean"
	case ty.IsObjectType() || ty.IsMapType():
		n.kind = "object"
		n.members = map[string]value{}
		for it := v.ElementIterator(); it.Next(); {
			k, child := it.Element()
			key := k.AsString()
			if pos := p.member(key); pos != ignored {
				m := fromValue(child, at.child(key), pos)
				m.keyAt = m.at
				n.members[key] = m
			}
		}
	case ty.IsTupleType() || ty.IsListType() || ty.IsSetType():
		n.kind = "array"
		n.set = ty.IsSetType()
		for it := v.ElementIterator(); it.Next(); {
			_, child := it.Element()
			el := fromValue(child, at.child(strconv.Itoa(len(n.elements))), p.element())
			el.partialSetMember = ty.IsSetType() && !child.IsWhollyKnown()
			n.elements = append(n.elements, el)
		}
	}
	return n
}
