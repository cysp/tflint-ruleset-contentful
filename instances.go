package main

import (
	"iter"
	"maps"
	"math/big"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/terraform-linters/tflint-plugin-sdk/hclext"
	tfmarks "github.com/terraform-linters/tflint-plugin-sdk/terraform/lang/marks"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function/stdlib"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// A binding has an evaluated value and, when traceable, its authored source.
// The step selects the value or key in the source collection.
type binding struct {
	val          cty.Value
	outer        iterationScope
	resourceEach bool
	publicSource func(cty.Value, hcl.Traversal) bool
	stable       func([]sourceStep, cty.Value) bool // compare a selection across possible source values
	witness      *value                             // definite member without a known collection index
	source       hcl.Expression
	step         sourceStep
}

// sourcePath translates a traversal of an iterator into a path in its collection.
func (b binding) sourcePath(steps []sourceStep) ([]sourceStep, bool) {
	step := b.step
	if step.index == cty.NilVal { // A mandatory value can move after an optional member.
		return nil, false
	}
	if b.resourceEach {
		if len(steps) == 0 {
			return nil, false
		}
		switch {
		case steps[0].index.RawEquals(cty.StringVal("key")):
			step.selectKey = true
		case steps[0].index.RawEquals(cty.StringVal("value")):
		default:
			return nil, false
		}
		steps = steps[1:]
	}
	return slices.Concat([]sourceStep{step}, steps), true
}

type iterationScope map[string]binding

func (s iterationScope) dependsOn(e hcl.Expression) bool {
	if len(s) > 0 {
		for _, tr := range e.Variables() {
			if _, ok := s[tr.RootName()]; ok {
				return true
			}
		}
	}
	return false
}

type resourceInstance struct {
	scope iterationScope
	index int
}

// Expand the effective declaration. TFLint merges overrides after its own
// expansion and can attach an override to just the first instance.
func (a *expressionReader) instances(attrs hclext.Attributes, fields, space *hclext.Attribute) iter.Seq[resourceInstance] {
	return func(yield func(resourceInstance) bool) {
		scoped := iterationScope{"count": {}, "each": {}}
		dependent := scoped.dependsOn(fields.Expr) || space != nil && scoped.dependsOn(space.Expr)
		visit := func(scope iterationScope, i int) bool { return yield(resourceInstance{scope, i}) && dependent }
		if meta := attrs["count"]; meta != nil {
			raw := a.moduleValue(meta.Expr)
			if n, ok := instanceCount(raw); ok {
				minimum := sync.OnceValue(func() int {
					sample := a.sampleLocal(meta.Expr, map[hcl.Expression]*sampledLocal{})
					if sample == nil {
						return 0
					}
					guaranteed := n
					for _, v := range sample.values {
						size, ok := instanceCount(v)
						if !ok {
							return 0
						}
						guaranteed = min(guaranteed, size)
					}
					return guaranteed
				})
				public := a.publicRepetition(meta.Expr)
				for i := range n {
					index := cty.NumberIntVal(int64(i))
					stable := func([]sourceStep, cty.Value) bool { return i < minimum() }
					if !visit(iterationScope{"count": {val: cty.ObjectVal(map[string]cty.Value{"index": index}), publicSource: public, stable: stable}}, i) {
						break
					}
				}
				return
			}
		} else if meta := attrs["for_each"]; meta != nil {
			v := a.moduleValue(meta.Expr)
			if knownInstanceKeys(v) {
				stable := a.bindingSelections(meta.Expr, nil)
				public := a.publicRepetition(meta.Expr)
				i := 0
				for it := v.ElementIterator(); it.Next(); {
					k, elem := it.Element()
					each := binding{
						val:    cty.ObjectVal(map[string]cty.Value{"key": k, "value": elem}),
						source: meta.Expr, step: sourceStep{index: k, selectKey: v.Type().IsSetType()}, resourceEach: true, publicSource: public, stable: stable,
					}
					if !visit(iterationScope{"each": each}, i) {
						break
					}
					i++
				}
				return
			}
		}
		// Unknown repetition still permits inspection of the authored body.
		yield(resourceInstance{index: -1})
	}
}

// A public member of an authored for_each object can share an instance with a
// protected sibling. Establish every key on its path before inspecting the
// member's own provenance. Other repetition expressions require public inputs.
func (a *expressionReader) publicRepetition(expr hcl.Expression) func(cty.Value, hcl.Traversal) bool {
	locals := map[string]bool{}
	whole := sync.OnceValue(func() bool { return a.publicExpression(expr, nil, locals) })
	return func(instance cty.Value, ref hcl.Traversal) bool {
		if whole() {
			return true
		}
		if instance == cty.NilVal || ref.RootName() != "each" {
			return false
		}
		b := binding{source: expr, resourceEach: true, step: sourceStep{index: instance}}
		source, scope := a.referenceSource(ref, iterationScope{"each": b})
		return source != nil && source != expr && a.publicExpression(source, scope, locals)
	}
}

// Bindings shadow module namespaces, and their sources have their own scope.
func (a *expressionReader) traversalSource(ref hcl.Traversal, scope iterationScope, tail []sourceStep) (hcl.Expression, iterationScope, []sourceStep, bool) {
	if b, bound := scope[ref.RootName()]; bound {
		steps, ok := b.sourcePath(traversalKeys(ref[1:]))
		if !ok {
			return b.source, b.outer, nil, false
		}
		return b.source, b.outer, slices.Concat(steps, tail), true
	}
	if len(ref) > 1 && ref.RootName() == "local" {
		if attr, ok := ref[1].(hcl.TraverseAttr); ok {
			return a.locals[attr.Name], nil, slices.Concat(traversalKeys(ref[2:]), tail), true
		}
	}
	return nil, nil, nil, false
}

// Follow the same statically selected source for protection and repeatability.
// At a dynamic or opaque selection, inspect every possible member of the
// remaining expression. A local declaration always has module scope.
func (a *expressionReader) referenceSource(ref hcl.Traversal, scope iterationScope) (hcl.Expression, iterationScope) {
	source, scope, steps, ok := a.traversalSource(ref, scope, nil)
	if !ok {
		return source, scope
	}
	source, scope, _ = a.staticSource(source, scope, steps, selectedMember)
	return source, scope
}

type sourceSelection uint8

const (
	selectedMember sourceSelection = iota
	exactOrigin
	stableOrigin
	releasedOrigin
)

// A conservative source proof may examine an entire unresolved expression.
// Tracing a released value also requires that every selection was exact.
func (a *expressionReader) staticSource(source hcl.Expression, scope iterationScope, steps []sourceStep, kind sourceSelection) (hcl.Expression, iterationScope, bool) {
	seen := map[hcl.Expression]bool{}
	found := kind != releasedOrigin
	for source != nil && (kind != selectedMember || len(steps) > 0) {
		node := unwrapExpression(source)
		if kind == releasedOrigin {
			if tr, ok := node.(*hclsyntax.RelativeTraversalExpr); ok {
				source, steps = tr.Source, slices.Concat(traversalKeys(tr.Traversal), steps)
				continue
			}
			// Indexing a wholly sensitive container propagates its mark to the
			// selected value. Only a release outside that selection removes it.
			if held := nativeCall(node, "sensitive"); held != nil && len(held.Args) == 1 {
				found = true
				source = held.Args[0]
				continue
			}
		}
		if tr, diags := hcl.AbsTraversalForExpr(node); !diags.HasErrors() {
			alias, outer, path, exact := a.traversalSource(tr, scope, steps)
			if alias == nil || !exact || seen[node] {
				return source, scope, found && len(steps) == 0 && alias == nil
			}
			seen[node] = true
			source, scope, steps = alias, outer, path
			continue
		}
		if len(steps) == 0 {
			break
		}
		step := steps[0]
		steps = steps[1:]
		switch n := node.(type) {
		case *hclsyntax.ObjectConsExpr:
			name, ok := objectKey(step.index)
			if !ok {
				return source, scope, false
			}
			object := a.staticMembers(n)
			if kind == stableOrigin && !object.fixedKeys {
				return source, scope, false
			}
			member, ok := object.members[name]
			if !ok {
				return source, scope, false
			}
			if step.selectKey {
				source = member.KeyExpr
			} else {
				source = member.ValueExpr
			}
		case *hclsyntax.FunctionCallExpr:
			// values returns a static object's members in lexical key order.
			call := nativeCall(n, "values")
			if call == nil || len(call.Args) != 1 {
				return source, scope, false
			}
			def, module, resolved := a.staticSource(call.Args[0], scope, nil, stableOrigin)
			if !resolved {
				return source, scope, false
			}
			obj, ok := def.(*hclsyntax.ObjectConsExpr)
			if !ok {
				return source, scope, false
			}
			index := a.staticMembers(obj)
			i, ok := sequenceIndex(step.index, len(index.members))
			if !index.fixedKeys || !ok {
				return source, scope, false
			}
			if step.selectKey {
				return &hclsyntax.LiteralValueExpr{Val: step.index, SrcRange: n.Range()}, scope, found && len(steps) == 0
			}
			if index.keys == nil {
				index.keys = slices.Sorted(maps.Keys(index.members))
			}
			source, scope = index.members[index.keys[i]].ValueExpr, module
		case *hclsyntax.TupleConsExpr:
			i, ok := sequenceIndex(step.index, len(n.Exprs))
			if !ok {
				return source, scope, false
			}
			if step.selectKey {
				return &hclsyntax.LiteralValueExpr{Val: step.index, SrcRange: n.Range()}, scope, found && len(steps) == 0
			}
			source = n.Exprs[i]
		default:
			return source, scope, false
		}
	}
	return source, scope, found && source != nil
}

type staticObject struct {
	members   map[string]hclsyntax.ObjectConsItem
	keys      []string // in values() order, populated on demand
	fixedKeys bool
}

// Index the object once. A closed key without function calls cannot change
// between the empty context and an instance or replay context.
func (a *expressionReader) staticMembers(e *hclsyntax.ObjectConsExpr) *staticObject {
	if members, ok := a.staticMemberIndex[e]; ok {
		return members
	}
	object := &staticObject{members: make(map[string]hclsyntax.ObjectConsItem, len(e.Items)), fixedKeys: true}
	for _, item := range e.Items {
		v, d := item.KeyExpr.Value(&hcl.EvalContext{})
		name, known := objectKey(v)
		if d.HasErrors() || !known || !a.publicExpression(item.KeyExpr, nil, map[string]bool{}) {
			object.members = nil
			object.fixedKeys = false
			break
		}
		if object.fixedKeys {
			object.fixedKeys = closedWithoutCalls(item.KeyExpr)
		}
		object.members[name] = item
	}
	if a.staticMemberIndex == nil {
		a.staticMemberIndex = make(map[*hclsyntax.ObjectConsExpr]*staticObject)
	}
	a.staticMemberIndex[e] = object
	return object
}

func instanceCount(v cty.Value) (int, bool) {
	n, err := convert.Convert(v, cty.Number)
	if err != nil || !n.IsKnown() || n.IsNull() {
		return 0, false
	}
	// Terraform exposes the instance indexes of a sensitive count.
	n, marks := n.Unmark()
	delete(marks, tfmarks.Sensitive)
	if len(marks) != 0 {
		return 0, false
	}
	size, acc := n.AsBigFloat().Int64()
	return int(size), acc == big.Exact && size >= 0 && int64(int(size)) == size
}

func knownInstanceKeys(v cty.Value) bool {
	if !v.IsKnown() || v.IsNull() || v.IsMarked() {
		return false
	}
	t := v.Type()
	return t.IsObjectType() || t.IsMapType() || t.Equals(cty.Set(cty.String)) && v.IsWhollyKnown() && !v.ContainsMarked()
}

type boundValue func() cty.Value

// Prefer the evaluated source member. The enclosing attribute may carry more
// information when the member came from a partially evaluated comprehension.
func (b boundValue) or(enclosing boundValue) boundValue {
	if b == nil {
		return enclosing
	}
	if enclosing == nil {
		return b
	}
	return func() cty.Value {
		v := b()
		if v != cty.NilVal && (v.IsWhollyKnown() || v.ContainsMarked()) {
			return v
		}
		if outer := enclosing(); outer != cty.NilVal {
			return outer
		}
		return v
	}
}

func (b boundValue) slice(start, end int) boundValue {
	if b == nil {
		return nil
	}
	return sync.OnceValue(func() cty.Value {
		v := b()
		if v == cty.NilVal || !v.IsKnown() || v.IsNull() || v.IsMarked() {
			return cty.NilVal
		}
		part, err := stdlib.Slice(v, cty.NumberIntVal(int64(start)), cty.NumberIntVal(int64(end)))
		if err != nil {
			return cty.NilVal
		}
		return part
	})
}

func (b boundValue) decoded() boundValue {
	if b == nil {
		return nil
	}
	return sync.OnceValue(func() cty.Value {
		v := b()
		if v == cty.NilVal || !v.IsKnown() || v.IsNull() || v.IsMarked() || v.Type() != cty.String {
			return cty.NilVal
		}
		var decoded ctyjson.SimpleJSONValue
		if err := decoded.UnmarshalJSON([]byte(v.AsString())); err != nil {
			return cty.NilVal
		}
		return decoded.Value
	})
}

func (b boundValue) child(key cty.Value) boundValue {
	if b == nil {
		return nil
	}
	return func() cty.Value {
		v := b()
		if v == cty.NilVal || !v.IsKnown() || v.IsMarked() || v.IsNull() {
			return cty.NilVal
		}
		child, d := hcl.Index(v, key, nil)
		if d.HasErrors() {
			return cty.NilVal
		}
		return child
	}
}

type instanceAttribute struct {
	at    hcl.Range
	index int
}

// Consult the host lazily for opaque computations such as templatefile. Bindings
// from expanded overrides are ambiguous, so use the effective authored scope there.
type expandedAttributes struct {
	reader     *expressionReader
	cache      map[string]map[instanceAttribute]cty.Value
	compatible map[hcl.Range]bool
}

func (b *expandedAttributes) attribute(resource resourceSource, attr *hclext.Attribute, index int) boundValue {
	if index < 0 {
		return nil
	}
	if isOverrideFile(attr.Expr.Range().Filename) {
		return nil
	}
	return func() cty.Value {
		if !b.sameRepetition(resource) {
			return cty.NilVal
		}
		if b.cache == nil {
			b.cache = map[string]map[instanceAttribute]cty.Value{}
		}
		values, loaded := b.cache[attr.Name]
		if !loaded {
			values = b.load(attr.Name)
			b.cache[attr.Name] = values
		}
		return values[instanceAttribute{attr.Expr.Range(), index}]
	}
}

func (b *expandedAttributes) load(name string) map[instanceAttribute]cty.Value {
	schema := providerArgumentSchema([]hclext.AttributeSchema{{Name: name}})
	body, err := b.reader.runner.GetResourceContent(resourceName, schema, nil)
	if err != nil {
		return nil
	}
	values := map[instanceAttribute]cty.Value{}
	record := func(body *hclext.BodyContent, index int) {
		attr := body.Attributes[name]
		if attr == nil {
			return
		}
		if expr, ok := attr.Expr.(*hclext.BoundExpr); ok {
			values[instanceAttribute{expr.Range(), index}] = expr.Val
		}
	}
	next := map[string]int{}
	for _, block := range body.Blocks {
		// Count each instance even when an override hides its primary expression.
		resource := block.Labels[1]
		index := next[resource]
		next[resource]++
		record(block.Body, index)
		for _, escaped := range block.Body.Blocks {
			record(escaped.Body, index)
		}
	}
	return values
}

// An override of an unrelated argument leaves a primary attribute's binding
// intact. A replacement repetition is also safe when its original and effective
// values are wholly known and identical, including for_each values and ordering.
func (b *expandedAttributes) sameRepetition(resource resourceSource) bool {
	for _, name := range []string{"count", "for_each"} {
		meta := resource.effective[name]
		if meta == nil {
			continue
		}
		// Terraform gives count priority if separate files define both.
		if !isOverrideFile(meta.Expr.Range().Filename) {
			return true
		}
		if b.compatible == nil {
			b.compatible = map[hcl.Range]bool{}
		}
		at := meta.Expr.Range()
		if ok, checked := b.compatible[at]; checked {
			return ok
		}
		original := resource.primary[name]
		ok := false
		if original != nil {
			// The superseded expression can fail in a valid effective module.
			var before cty.Value
			if err := b.reader.runner.EvaluateExpr(original.Expr, &before, nil); err == nil {
				after := b.reader.moduleValue(meta.Expr)
				ok = before.IsWhollyKnown() && after.IsWhollyKnown() && before.RawEquals(after)
			}
		}
		b.compatible[at] = ok
		return ok
	}
	return true
}

func isOverrideFile(path string) bool {
	base := strings.TrimSuffix(filepath.Base(path), ".json")
	return base == "override.tf" || strings.HasSuffix(base, "_override.tf")
}
