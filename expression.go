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
	"github.com/zclconf/go-cty/cty/function/stdlib"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// A path disambiguates descendants of a serialized or computed value whose
// only available HCL range is the expression supplying the entire value.
type origin struct {
	hcl.Range
	path string
}

var escapePointerToken = strings.NewReplacer("~", "~0", "/", "~1")

func (o origin) child(key string) origin {
	o.path += "/" + escapePointerToken.Replace(key)
	return o
}

// Keep the expression ranges and the known members of partially known objects.
// A missing member and an explicitly unknown member have different meanings.
type value struct {
	kind        string // "" is unknown
	at, keyAt   origin
	use         *origin // local reference placing this value in its surrounding context
	str         string
	number      *big.Float
	members     map[string]value
	elements    []value
	unknownKeys bool

	partialSetMember bool // may coalesce with another member when its value becomes known
}

func (v value) get(k string) value { return v.members[k] }
func (v value) keys() []string {
	return slices.Sorted(maps.Keys(v.members))
}

func (v value) hasFixedPositions() bool {
	return v.kind == "array" && !slices.ContainsFunc(v.elements, func(el value) bool { return el.partialSetMember })
}

// A rule can be valid in one field and invalid in another. Keep the local
// reference for errors about placement, and use the definition for errors
// intrinsic to the value. Selecting a child of a shared whole collection
// retains the child's path at the reference.
func (v value) placement(fallback origin) origin {
	if v.use != nil {
		return *v.use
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
	return v.placed(v.elements[i], strconv.Itoa(i))
}

type expressionReader struct {
	runner       tflint.Runner
	scope        iterationScope
	funcs        map[string]function.Function
	root         string
	moduleValues map[hcl.Range]cty.Value
	locals       map[string]hcl.Expression
	visiting     map[string]bool
	err          error
}

type position int

const (
	jsonValue position = iota
	fieldList
	fieldObject
	validationList
	encodedRule
	ignored
)

func (p position) element() position {
	switch p {
	case fieldList:
		return fieldObject
	case validationList:
		return encodedRule
	default:
		return jsonValue
	}
}

func (p position) member(key string) position {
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

func (a *expressionReader) evaluate(e hcl.Expression) cty.Value {
	// JSON syntax with a nil evaluation context treats templates as literal
	// text. A non-nil empty context evaluates constant templates correctly.
	if v, d := e.Value(&hcl.EvalContext{}); !d.HasErrors() {
		return v
	}
	if a.scope.dependsOn(e) {
		// Source tracing probes intermediate expressions. Only the effective
		// expression can establish an error in the selected instance.
		v, _ := a.inScope(e, nil)
		return v
	}
	return a.moduleValue(e)
}

func (a *expressionReader) moduleValue(e hcl.Expression) cty.Value {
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
	if result, ok := a.readLocal(e, p, nil); ok {
		result.use = &at
		return result
	}
	if n, ok := e.(*hclsyntax.ConditionalExpr); ok {
		if branch := a.selectedBranch(n, bound); branch != nil {
			return a.readBound(branch, p, bound)
		}
	}
	if p == encodedRule {
		if arg := jsonEncodeArgument(e); arg != nil {
			return a.readBound(arg, jsonValue, bound.decoded())
		}
		v := a.effective(e, bound)
		if hcljson.IsJSONExpression(e) && !v.IsMarked() && !v.IsKnown() {
			if partial, ok := partialJSONEncode(e); ok {
				return fromValue(partial, at, jsonValue)
			}
		}
		return fromValue(v, at, p)
	}
	if p == validationList {
		if call := nativeCall(e, "concat"); call != nil {
			return a.readValidationConcat(call, at)
		}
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
				v.keyAt = origin{Range: pair.Key.Range()}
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
	return fromValue(a.effective(e, bound), at, p)
}

// Use TFLint's concat function for conversions and marks. Each result
// element belongs to one argument, even when TFLint traces it to a module caller.
func (a *expressionReader) readValidationConcat(call *hclsyntax.FunctionCallExpr, at origin) value {
	args := make([]cty.Value, len(call.Args))
	for i, arg := range call.Args {
		args[i] = a.evaluate(arg)
	}
	result, err := stdlib.Concat(args...)
	if err != nil {
		return fromValue(a.evaluate(call), at, validationList)
	}
	if result.IsMarked() || !result.IsKnown() {
		return value{at: at}
	}

	list := value{kind: "array", at: at}
	elements := result.ElementIterator()
	for i, arg := range args {
		source := origin{Range: call.Args[i].Range()}
		for j := range arg.LengthInt() {
			elements.Next()
			_, element := elements.Element()
			list.elements = append(list.elements, fromValue(element, source.child(strconv.Itoa(j)), encodedRule))
		}
	}
	return list
}

// HCL's JSON ExprCall interprets ordinary strings as static call syntax.
// In a value position only an interpolation-only template invokes the call.
// Escaping makes offsets in the decoded template unsuitable as source ranges.
func partialJSONEncode(e hcl.Expression) (cty.Value, bool) {
	raw := literalString(e)
	expr, d := hclsyntax.ParseTemplate([]byte(raw), e.Range().Filename, hcl.InitialPos)
	wrap, ok := expr.(*hclsyntax.TemplateWrapExpr)
	if d.HasErrors() || !ok {
		return cty.NilVal, false
	}
	arg := jsonEncodeArgument(wrap.Wrapped)
	if arg == nil {
		return cty.NilVal, false
	}
	vars := map[string]cty.Value{}
	for _, tr := range arg.Variables() {
		vars[tr.RootName()] = cty.DynamicVal
	}
	v, d := arg.Value(&hcl.EvalContext{Variables: vars})
	return v, !d.HasErrors()
}

func nativeCall(e hcl.Expression, name string) *hclsyntax.FunctionCallExpr {
	call, ok := e.(*hclsyntax.FunctionCallExpr)
	if !ok || call.ExpandFinal || strings.TrimPrefix(call.Name, "core::") != name {
		return nil
	}
	return call
}

func jsonEncodeArgument(e hcl.Expression) hcl.Expression {
	if call := nativeCall(e, "jsonencode"); call != nil && len(call.Args) == 1 {
		return call.Args[0]
	}
	return nil
}

// Follow statically selected members to their authored expression. Evaluating
// the entire jsonencode would hide known children when any one is unknown.
func (a *expressionReader) readLocal(e hcl.Expression, p position, remaining hcl.Traversal) (value, bool) {
	e = unwrapExpression(e)
	if hcljson.IsJSONExpression(e) {
		return value{}, false
	}
	if rel, ok := e.(*hclsyntax.RelativeTraversalExpr); ok {
		return a.readLocal(rel.Source, p, slices.Concat(rel.Traversal, remaining))
	}
	tr, d := hcl.AbsTraversalForExpr(e)
	if d.HasErrors() || len(tr) < 2 || tr.RootName() != "local" {
		return value{}, false
	}
	name, ok := tr[1].(hcl.TraverseAttr)
	if !ok || a.locals[name.Name] == nil {
		return value{}, false
	}
	if a.visiting[name.Name] {
		return value{at: origin{Range: e.Range()}}, true
	}
	if a.visiting == nil {
		a.visiting = map[string]bool{}
	}
	a.visiting[name.Name] = true
	defer delete(a.visiting, name.Name)

	def := a.locals[name.Name]
	steps := slices.Concat(tr[2:], remaining)
	for i, step := range steps {
		var key cty.Value
		switch step := step.(type) {
		case hcl.TraverseAttr:
			key = cty.StringVal(step.Name)
		case hcl.TraverseIndex:
			key = step.Key
		default:
			return value{}, false
		}
		next, marked := a.selectExpression(unwrapExpression(def), key)
		if marked {
			return value{at: origin{Range: e.Range()}}, true
		}
		if next == nil {
			// A local alias may supply the constructor for the remaining steps.
			return a.readLocal(def, p, steps[i:])
		}
		def = next
	}
	return a.read(def, p), true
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

func (a *expressionReader) selectExpression(e hcl.Expression, key cty.Value) (selected hcl.Expression, marked bool) {
	if pairs, d := hcl.ExprMap(e); !d.HasErrors() {
		keys := a.unmarkedKeys(pairs)
		if keys == nil {
			return nil, true
		}
		wanted, ok := objectKey(key)
		if !ok {
			return nil, false
		}
		for i, pair := range slices.Backward(pairs) {
			name, known := objectKey(keys[i])
			if !known {
				return nil, false
			}
			if name == wanted {
				return pair.Value, false
			}
		}
	} else if elements, d := hcl.ExprList(e); !d.HasErrors() {
		number, err := convert.Convert(key, cty.Number)
		if err != nil || number.IsNull() || !number.IsKnown() {
			return nil, false
		}
		index, acc := number.AsBigFloat().Int64()
		if acc == big.Exact && index >= 0 && index < int64(len(elements)) {
			return elements[index], false
		}
	}
	return nil, false
}

func fromValue(v cty.Value, at origin, p position) value {
	n := value{at: at}
	if v.IsMarked() || !v.IsKnown() {
		return n
	}
	if p == encodedRule {
		// Terraform owns the outer attribute type.
		if v.IsNull() || v.Type() != cty.String {
			return n
		}
		var decoded ctyjson.SimpleJSONValue
		// Reject duplicate names before cty infers member types. Keep the
		// Unicode replacement behavior of the original JSON decoder.
		if err := json.Unmarshal([]byte(v.AsString()), &decoded, jsontext.AllowInvalidUTF8(true)); err != nil {
			if syntax, ok := errors.AsType[*jsontext.SyntacticError](err); ok && syntax.Err == jsontext.ErrDuplicateName {
				n.kind = "duplicate JSON member"
				n.at.path += string(syntax.JSONPointer)
				return n
			}
			n.kind = "malformed JSON"
			return n
		}
		return fromValue(decoded.Value, at, jsonValue)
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
		for it := v.ElementIterator(); it.Next(); {
			_, child := it.Element()
			el := fromValue(child, at.child(strconv.Itoa(len(n.elements))), p.element())
			el.partialSetMember = ty.IsSetType() && !child.IsWhollyKnown()
			n.elements = append(n.elements, el)
		}
	}
	return n
}
