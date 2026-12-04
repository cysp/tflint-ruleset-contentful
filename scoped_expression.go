package main

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	hcljson "github.com/hashicorp/hcl/v2/json"
	tfmarks "github.com/terraform-linters/tflint-plugin-sdk/terraform/lang/marks"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// unobservedInput distinguishes a missing SDK binding from an explicitly
// protected result. Its value or selection cannot establish a diagnostic.
type unobservedInput struct{}

// An unexpanded expression belongs to the host's module scope. Only expressions
// that actually reference a bound iterator need a local HCL evaluation context.
func (a *expressionReader) scopedContext(e hcl.Expression, nativeRefs bool) (*hcl.EvalContext, bool) {
	return a.inputContext(e, nativeRefs, a.moduleValue, false)
}

func (a *expressionReader) inputContext(e hcl.Expression, nativeRefs bool, read func(hcl.Expression) cty.Value, allowSensitive bool) (*hcl.EvalContext, bool) {
	variables := map[string]cty.Value{}
	members := map[string]map[string]cty.Value{}
	for _, ref := range e.Variables() {
		root := ref.RootName()
		if b, ok := a.scope[root]; ok {
			variables[root] = b.val
			continue
		}
		if len(ref) < 2 {
			return nil, false
		}
		attr, ok := ref[1].(hcl.TraverseAttr)
		if !ok {
			return nil, false
		}
		if members[root] == nil {
			members[root] = map[string]cty.Value{}
		}
		if _, found := members[root][attr.Name]; found {
			continue
		}
		v := cty.DynamicVal
		publicRootInput := root == "var" && a.rootVars[attr.Name].protection == publicInput
		if !nativeRefs && !publicRootInput {
			// An embedded reference has no addressable SDK source. A module
			// caller can mark its argument independently of the declaration.
			v = v.Mark(unobservedInput{})
		}
		switch {
		case root == "local" && a.locals[attr.Name] != nil:
			v = read(a.locals[attr.Name])
		case nativeRefs && root != "data" && root != "ephemeral":
			// Native traversal ranges are original source accepted by the SDK.
			tr := ref[:2]
			v = a.hostValue(&hclsyntax.ScopeTraversalExpr{Traversal: tr, SrcRange: tr.SourceRange()})
		}
		members[root][attr.Name] = v
	}
	for root, attrs := range members {
		variables[root] = cty.ObjectVal(attrs)
	}
	public := true
	for name, v := range variables {
		if !v.ContainsMarked() {
			continue
		}
		_, marks := v.UnmarkDeep()
		delete(marks, unobservedInput{})
		if allowSensitive {
			delete(marks, tfmarks.Sensitive)
		}
		if len(marks) > 0 {
			public = false
		}
		// An operation such as can or an object index can discard a mark.
		// Keep public siblings, but withhold the underlying protected input.
		masked, err := maskProtected(v, allowSensitive)
		if err != nil {
			return nil, false
		}
		variables[name] = masked
	}
	return &hcl.EvalContext{Variables: variables, Functions: a.functions(e)}, public
}

func maskProtected(v cty.Value, allowSensitive bool) (cty.Value, error) {
	return cty.Transform(v, func(_ cty.Path, elem cty.Value) (cty.Value, error) {
		if elem.IsMarked() && (!allowSensitive || len(elem.Marks()) != 1 || !elem.HasMark(tfmarks.Sensitive)) {
			return cty.UnknownVal(elem.Type()).WithMarks(elem.Marks()), nil
		}
		return elem, nil
	})
}

func (a *expressionReader) inScope(e hcl.Expression, bound boundValue) (cty.Value, hcl.Diagnostics) {
	ctx, public := a.scopedContext(e, !hcljson.IsJSONExpression(e) && e.Range().Filename != decodedTemplateFile)
	if ctx == nil {
		return cty.DynamicVal, nil
	}
	var host cty.Value
	if public && bound != nil && (e.Range().Filename != decodedTemplateFile || !a.templateNeedsMask(e)) {
		host = bound()
		if host != cty.NilVal && (host.IsWhollyKnown() || host.IsMarked()) {
			return host, nil
		}
	}
	v, d := e.Value(ctx)
	if host != cty.NilVal && host.IsKnown() && (d.HasErrors() || !v.IsKnown() && !v.IsMarked()) {
		return host, nil
	}
	if d.HasErrors() {
		return cty.DynamicVal, d
	}
	return v, nil
}

func (a *expressionReader) effective(e hcl.Expression, bound boundValue) cty.Value {
	if e.Range().Filename == decodedTemplateFile || a.scope.dependsOn(e) {
		v, diags := a.inScope(e, bound)
		if diags.HasErrors() && a.err == nil && e.Range().Filename != decodedTemplateFile {
			a.err = diags
		}
		return v
	}
	return a.evaluate(e)
}

func (a *expressionReader) readEvaluated(e hcl.Expression, p position, bound boundValue) value {
	at := origin{Range: e.Range()}
	if a.childModule && at.Filename != decodedTemplateFile && !hcljson.IsJSONExpression(e) && a.scope.usesComprehensionIterator(e) {
		input := e
		if c, ok := e.(*hclsyntax.ConditionalExpr); ok {
			if branch := a.branch(c); branch != nil {
				input = branch
			}
		}
		at.inputs = a.inputRanges(input)
	}
	return fromValue(a.effective(e, bound), at, p)
}

// TFLint parses the reported range independently to find caller arguments.
// A free iterator name is invalid outside its comprehension.
func (scope iterationScope) usesComprehensionIterator(e hcl.Expression) bool {
	if len(scope) > 0 {
		for _, ref := range e.Variables() {
			b := scope[ref.RootName()]
			if b.source != nil && !b.resourceEach {
				return true
			}
		}
	}
	return false
}

func (a *expressionReader) inputRanges(e hcl.Expression) []hcl.Range {
	inputs := map[string]hcl.Range{}
	a.collectInputs(a.scope, e, inputs)
	ranges := make([]hcl.Range, 0, len(inputs))
	for _, r := range inputs {
		ranges = append(ranges, r)
	}
	slices.SortFunc(ranges, func(i, j hcl.Range) int {
		return cmp.Or(cmp.Compare(i.Filename, j.Filename), cmp.Compare(i.Start.Byte, j.Start.Byte))
	})
	return ranges
}

func (a *expressionReader) collectInputs(scope iterationScope, e hcl.Expression, inputs map[string]hcl.Range) {
	if e.Range().Filename == decodedTemplateFile || hcljson.IsJSONExpression(e) {
		return
	}
	for _, ref := range e.Variables() {
		if b, ok := scope[ref.RootName()]; ok {
			if b.source != nil {
				a.collectInputs(b.outer, b.source, inputs)
			}
			continue
		}
		// A direct local alias retains the input's addressable SDK range.
		seen := map[string]bool{}
		for len(ref) >= 2 {
			attr, ok := ref[1].(hcl.TraverseAttr)
			if !ok {
				break
			}
			if ref.RootName() == "var" {
				if _, found := inputs[attr.Name]; !found {
					inputs[attr.Name] = ref[:2].SourceRange()
				}
				break
			}
			source := a.locals[attr.Name]
			if ref.RootName() != "local" || seen[attr.Name] || source == nil || hcljson.IsJSONExpression(source) {
				break
			}
			seen[attr.Name] = true
			ref, _ = hcl.AbsTraversalForExpr(unwrapExpression(source))
		}
	}
}

// A bare local alias retains its definition in module scope. Iterator bindings
// at the use cannot capture references inside the definition.
func (a *expressionReader) localDefinition(e hcl.Expression) (hcl.Expression, iterationScope) {
	scope := a.scope
	seen := map[string]bool{}
	for {
		e = unwrapExpression(e)
		tr, diags := hcl.AbsTraversalForExpr(e)
		if _, shadowed := scope["local"]; shadowed || diags.HasErrors() || len(tr) != 2 || tr.RootName() != "local" {
			return e, scope
		}
		name, ok := tr[1].(hcl.TraverseAttr)
		if !ok || seen[name.Name] || a.locals[name.Name] == nil {
			return e, scope
		}
		seen[name.Name] = true
		e, scope = a.locals[name.Name], nil
	}
}

func (a *expressionReader) readReference(e hcl.Expression, p position, keys []sourceStep, bound boundValue) (value, bool) {
	e = unwrapExpression(e)
	if hcljson.IsJSONExpression(e) {
		return a.readConstructorMember(e, p, keys, bound)
	}
	at := origin{Range: e.Range()}
	switch n := e.(type) {
	case *hclsyntax.SplatExpr:
		return a.readRowSplat(n, p, keys, bound)
	case *hclsyntax.IndexExpr:
		k := a.evaluate(n.Key)
		if k.IsMarked() {
			return value{at: at}, true
		}
		if !k.IsKnown() || k.IsNull() {
			return value{}, false
		}
		return a.readReference(n.Collection, p, slices.Concat([]sourceStep{{index: k}}, keys), bound)
	case *hclsyntax.RelativeTraversalExpr:
		return a.readReference(n.Source, p, slices.Concat(traversalKeys(n.Traversal), keys), bound)
	}
	if tr, d := hcl.AbsTraversalForExpr(e); !d.HasErrors() {
		steps := slices.Concat(traversalKeys(tr[1:]), keys)
		b, iter := a.scope[tr.RootName()]
		if !iter && tr.RootName() == "local" && len(steps) > 0 {
			name, ok := objectKey(steps[0].index)
			if !ok || a.locals[name] == nil {
				return value{}, false
			}
			if a.visiting[name] {
				return value{at: at}, true
			}
			if a.visiting == nil {
				a.visiting = map[string]bool{}
			}
			a.visiting[name] = true
			defer delete(a.visiting, name)
			return a.readSource(a.locals[name], p, steps[1:], nil, bound)
		}
		if iter && b.witness != nil && len(steps) == 0 {
			return fromValue(b.val, b.witness.at, p), true
		}
		if !iter || b.source == nil {
			return value{}, false
		}
		// The collection may have a known member even when a neighbouring
		// unknown made the containing fields or JSON string unavailable.
		var member boundValue = func() cty.Value { return b.val }
		for _, step := range steps {
			member = member.child(step.index)
		}
		path, ok := b.sourcePath(steps)
		if !ok {
			return value{}, false
		}
		actual := member()
		if actual != cty.NilVal && actual.IsMarked() {
			return fromValue(actual, at, p), true
		}
		traced, ok := a.readSource(b.source, p, path, b.outer, member.or(bound))
		if ok && actual != cty.NilVal {
			traced = preserveStoredMarks(actual, traced)
		}
		return traced, ok
	}
	if call, ok := e.(*hclsyntax.FunctionCallExpr); ok {
		if release := nativeCall(call, "nonsensitive"); release != nil && len(release.Args) == 1 {
			return a.readSensitivityRoundTrip(release.Args[0], p, keys, bound)
		}
		if zip := nativeCall(call, "zipmap"); zip != nil {
			return a.readZipmap(call, zip, p, keys, bound)
		}
		if conversion := a.collectionConversion(call); conversion != nil {
			return a.readConversion(conversion, call, p, keys, bound)
		}
		if result, ok := a.readSequenceSelection(call, p, keys, bound); ok {
			return result, true
		}
	}
	if len(keys) == 0 {
		return value{}, false
	}
	if conditional, ok := e.(*hclsyntax.ConditionalExpr); ok {
		return a.readConditional(conditional, p, keys, bound)
	}
	if f, ok := e.(*hclsyntax.ForExpr); ok {
		return a.selectFor(f, p, keys, bound)
	}
	if call := nativeCall(e, "merge"); call != nil {
		// merge is shallow: exactly one argument supplies a known member.
		k, ok := objectKey(keys[0].index)
		if !ok {
			return value{}, false
		}
		var winner hcl.Expression
		for _, arg := range call.Args {
			obj := a.evaluate(arg)
			if obj.IsMarked() {
				return value{at: at}, true
			}
			present, known := mergeMembership(obj, k)
			if !known {
				winner = nil
			} else if present {
				winner = arg
			}
		}
		if winner != nil {
			return a.readSource(winner, p, keys, a.scope, bound)
		}
		return value{}, false
	}
	return a.readConstructorMember(e, p, keys, bound)
}

// Reading a stored value through an iterator must retain the protection on its
// descendants. Keep the authored evidence and locations for unmarked siblings.
func preserveStoredMarks(actual cty.Value, traced value) value {
	if !actual.ContainsMarked() {
		return traced
	}
	opaque := value{at: traced.at, keyAt: traced.keyAt, marked: true}
	if actual.IsMarked() {
		return opaque
	}
	switch typ := actual.Type(); {
	case traced.kind == "object" && (typ.IsObjectType() || typ.IsMapType()):
		traced.members = maps.Clone(traced.members)
		for it := actual.ElementIterator(); it.Next(); {
			key, child := it.Element()
			if source, ok := traced.members[key.AsString()]; ok {
				traced.members[key.AsString()] = preserveStoredMarks(child, source)
			}
		}
	case traced.kind == "array" && !traced.set && (typ.IsTupleType() || typ.IsListType()):
		traced.elements = slices.Clone(traced.elements)
		for i, source := range traced.elements {
			index, known := traced.observedIndex(i, actual.LengthInt())
			if !known {
				traced.elements[i] = value{at: source.at, marked: true}
				continue
			}
			traced.elements[i] = preserveStoredMarks(actual.Index(cty.NumberIntVal(int64(index))), source)
		}
	default:
		return opaque
	}
	return traced
}

func (a *expressionReader) readConstructorMember(e hcl.Expression, p position, keys []sourceStep, bound boundValue) (value, bool) {
	if len(keys) == 0 {
		return value{}, false
	}
	next, marked := a.selectExpression(e, keys[0])
	if marked {
		return value{at: origin{Range: e.Range()}}, true
	}
	if next == nil {
		return value{}, false
	}
	if keys[0].selectKey {
		if len(keys) != 1 {
			return value{}, false
		}
		return fromValue(keys[0].index, a.keyOrigin(next), p), true
	}
	return a.readSource(next, p, keys[1:], a.scope, bound)
}

// Follow a computed key to its definition. A bare constructor key names itself.
func (a *expressionReader) keyOrigin(e hcl.Expression) origin {
	at := origin{Range: e.Range()}
	if key, ok := e.(*hclsyntax.ObjectConsKeyExpr); ok {
		if !key.ForceNonLiteral && hcl.ExprAsKeyword(key.Wrapped) != "" {
			return at
		}
		e = key.Wrapped
	}
	if v, ok := a.readReference(e, jsonValue, nil, nil); ok {
		return v.at
	}
	return at
}

// Lists and maps retain their input positions and keys. Sets can reorder or
// coalesce elements, so only unique, unchanged strings identify input positions.
type collectionConversion struct {
	input, output cty.Value
	setPositions  map[string]int64
}

func (a *expressionReader) readConversion(c *collectionConversion, call *hclsyntax.FunctionCallExpr, p position, keys []sourceStep, bound boundValue) (value, bool) {
	arg := call.Args[0]
	if c.setPositions != nil {
		if len(keys) == 1 && keys[0].selectKey {
			name, known := objectKey(keys[0].index)
			if i, found := c.setPositions[name]; known && found && i >= 0 {
				return a.readSource(arg, p, []sourceStep{{index: cty.NumberIntVal(i)}}, a.scope, bound)
			}
		}
		return value{}, false
	}
	return a.readConverted(arg, c.input, c.output, origin{Range: call.Range()}, p, keys, bound, false)
}

// After Terraform converts a value, a list/tuple position or object/map key
// identifies the same input slot. A changed primitive or reordered set must
// come from the converted result itself.
func (a *expressionReader) readConverted(source hcl.Expression, input, output cty.Value, at origin, p position, keys []sourceStep, bound boundValue, stored bool) (value, bool) {
	for _, step := range keys {
		if !alignedContainers(input, output) {
			// An unchanged nested collection can have a known source prefix
			// even when the host cannot determine its length. A stored
			// selection still needs evidence that the selected value is public.
			if !input.IsKnown() && !input.IsMarked() && !input.Type().HasDynamicTypes() && input.RawEquals(output) &&
				(!stored || a.publicSources(source, a.scope, map[string]bool{}, collectionInput)) {
				return a.readSource(source, p, keys, a.scope, bound)
			}
			return value{}, false
		}
		k := step.index
		before, inputDiags := hcl.Index(input, k, nil)
		after, outputDiags := hcl.Index(output, k, nil)
		if inputDiags.HasErrors() || outputDiags.HasErrors() {
			return value{}, false
		}
		if step.selectKey {
			return a.readSource(source, p, keys, a.scope, bound)
		}
		name, _ := objectKey(k)
		at = at.child(name)
		input, output = before, after
	}
	if stored && output.IsMarked() || !input.Type().Equals(output.Type()) && !alignedContainers(input, output) {
		return fromValue(output, at, p), true
	}
	traced, ok := a.readSource(source, p, keys, a.scope, bound)
	if !ok {
		return value{}, false
	}
	result := convertedEvidence(input, output, traced, at, p)
	// A conditional supplies a stored result. An explicit tolist/tomap
	// instead supplies its authored argument: native jsonencode can retain
	// public siblings there even when a different term is protected.
	if stored {
		result = preserveStoredMarks(output, result)
	}
	return result, true
}

func alignedContainers(in, out cty.Value) bool {
	if in.IsMarked() || out.IsMarked() || !in.IsKnown() || !out.IsKnown() || in.IsNull() || out.IsNull() {
		return false
	}
	s, t := in.Type(), out.Type()
	return (s.IsTupleType() || s.IsListType()) && (t.IsTupleType() || t.IsListType()) && in.LengthInt() == out.LengthInt() ||
		(s.IsMapType() || s.IsObjectType()) && (t.IsMapType() || t.IsObjectType())
}

func convertedEvidence(input, output cty.Value, traced value, at origin, p position) value {
	if input.Type().Equals(output.Type()) {
		return traced
	}
	if alignedContainers(input, output) {
		switch {
		case traced.kind == "array" && !traced.set && (output.Type().IsTupleType() || output.Type().IsListType()) &&
			traced.firstGap == nil && len(traced.elements) == output.LengthInt():
			traced.elements = slices.Clone(traced.elements)
			traced.tuple = output.Type().IsTupleType()
			for i, child := range traced.elements {
				k := cty.NumberIntVal(int64(i))
				traced.elements[i] = convertedEvidence(input.Index(k), output.Index(k), child, at.child(strconv.Itoa(i)), p.element())
			}
			return traced
		case traced.kind == "object" && (output.Type().IsMapType() || output.Type().IsObjectType()):
			members := make(map[string]value)
			for it := output.ElementIterator(); it.Next(); {
				k, v := it.Element()
				name := k.AsString()
				child := p.member(name)
				if child == ignored {
					continue
				}
				original, diag := hcl.Index(input, k, nil)
				source, ok := traced.members[name]
				if diag.HasErrors() || !ok {
					members[name] = fromValue(v, at.child(name), child)
				} else {
					converted := convertedEvidence(original, v, source, at.child(name), child)
					converted.keyAt = source.keyAt
					members[name] = converted
				}
			}
			traced.members = members
			return traced
		}
	}
	return fromValue(output, at, p)
}

func (a *expressionReader) collectionConversion(call *hclsyntax.FunctionCallExpr) *collectionConversion {
	if call.ExpandFinal || len(call.Args) != 1 {
		return nil
	}
	name := strings.TrimPrefix(call.Name, "core::")
	if name != "tomap" && name != "tolist" && name != "toset" {
		return nil
	}
	if a.scope == nil {
		if projected, ok := a.conversions[call]; ok {
			return projected
		}
	}
	input, output := a.evaluate(call.Args[0]), a.evaluate(call)
	projected := traceConversion(name, input, output)
	if a.scope == nil {
		if a.conversions == nil {
			a.conversions = map[*hclsyntax.FunctionCallExpr]*collectionConversion{}
		}
		a.conversions[call] = projected
	}
	return projected
}

func traceConversion(name string, input, output cty.Value) *collectionConversion {
	if !input.IsKnown() || input.IsNull() || input.IsMarked() || !output.IsKnown() || output.IsNull() || output.IsMarked() {
		return nil
	}
	source, target := input.Type(), output.Type()
	projection := &collectionConversion{input: input, output: output}
	switch name {
	case "tomap":
		if !source.IsMapType() && !source.IsObjectType() || !target.IsMapType() {
			return nil
		}
		return projection
	case "tolist":
		if !source.IsTupleType() && !source.IsListType() || !target.IsListType() {
			return nil
		}
		return projection
	}
	if !source.IsTupleType() && !source.IsListType() || !target.Equals(cty.Set(cty.String)) {
		return nil
	}
	projection.setPositions = map[string]int64{}
	for it := input.ElementIterator(); it.Next(); {
		k, v := it.Element()
		converted, err := convert.Convert(v, target.ElementType())
		if err != nil || !converted.IsKnown() || converted.IsNull() || converted.IsMarked() {
			return nil
		}
		key := converted.AsString()
		index, _ := k.AsBigFloat().Int64()
		if _, exists := projection.setPositions[key]; exists || !v.Type().Equals(target.ElementType()) {
			index = -1
		}
		projection.setPositions[key] = index
	}
	return projection
}

func traversalKeys(tr hcl.Traversal) []sourceStep {
	keys := make([]sourceStep, 0, len(tr))
	for _, s := range tr {
		switch s := s.(type) {
		case hcl.TraverseAttr:
			keys = append(keys, sourceStep{index: cty.StringVal(s.Name)})
		case hcl.TraverseIndex:
			keys = append(keys, sourceStep{index: s.Key})
		}
	}
	return keys
}

func (a *expressionReader) readSource(e hcl.Expression, p position, keys []sourceStep, scope iterationScope, bound boundValue) (value, bool) {
	previous := a.scope
	a.scope = scope
	defer func() { a.scope = previous }()
	if len(keys) == 0 {
		return a.readBound(e, p, bound), true
	}
	if result, ok := a.readReference(e, p, keys, bound); ok {
		return result, true
	}
	// A caller or an opaque operation may supply the collection. Select from
	// its actual value and retain its expression for TFLint's module remapping.
	result := a.evaluate(e)
	at := origin{Range: e.Range()}
	for _, step := range keys {
		if result.IsMarked() {
			return value{at: at}, true
		}
		if !result.IsKnown() {
			return value{}, false
		}
		token, ok := objectKey(step.index)
		if !ok {
			return value{}, false
		}
		at = at.child(token)
		if step.selectKey && result.Type().IsSetType() {
			// The iterator uses the set member itself as both key and value.
			result = step.index
			continue
		}
		child, diags := hcl.Index(result, step.index, nil)
		if diags.HasErrors() {
			return value{}, false
		}
		if step.selectKey {
			result = step.index
		} else {
			result = child
		}
	}
	// A scoped operation can be opaque here even when TFLint bound its result.
	// Let the consumer consult that binding under its normal protection checks.
	if a.scope.dependsOn(e) && !result.IsWhollyKnown() && !result.ContainsMarked() {
		return value{}, false
	}
	return fromValue(result, at, p), true
}

// A nullable unknown object can contribute only its declared attributes.
// A null merge argument contributes none of them.
func mergeMembership(obj cty.Value, key string) (present, known bool) {
	switch {
	case obj.IsNull():
		return false, true
	case obj.Type().IsObjectType():
		if !obj.Type().HasAttribute(key) {
			return false, true
		}
		return true, obj.IsKnown() || obj.Range().DefinitelyNotNull()
	case obj.Type().IsMapType() && obj.IsKnown():
		return obj.HasIndex(cty.StringVal(key)).True(), true
	default:
		return false, false
	}
}

func (a *expressionReader) readMerge(call *hclsyntax.FunctionCallExpr, p position, bound boundValue) value {
	at := origin{Range: call.Range()}
	obj := value{kind: "object", at: at, members: map[string]value{}}
	for _, arg := range call.Args {
		raw := a.evaluate(arg)
		if raw.IsMarked() {
			return value{at: at}
		}
		if raw.IsNull() {
			continue
		}
		var part value
		if _, diags := hcl.ExprMap(arg); !diags.HasErrors() || nativeCall(arg, "merge") != nil {
			// A constructor only projects its own members. A later argument that
			// replaces one of them also replaces its source before inspection.
			part = a.readBound(arg, p, bound)
		} else {
			part = a.read(arg, p)
		}
		if part.kind != "object" || part.unknownKeys {
			obj.unknownKeys = true
			for k, v := range obj.members {
				if present, known := mergeMembership(raw, k); present || !known {
					obj.members[k] = value{at: v.at, keyAt: v.keyAt}
				}
			}
		}
		maps.Copy(obj.members, part.members)
	}
	return obj
}

func (a *expressionReader) branch(e *hclsyntax.ConditionalExpr) hcl.Expression {
	return selectedArm(e, a.evaluate(e.Condition))
}

func selectedArm(e *hclsyntax.ConditionalExpr, condition cty.Value) hcl.Expression {
	test, err := convert.Convert(condition, cty.Bool)
	if err != nil || test.IsMarked() || !test.IsKnown() || test.IsNull() {
		return nil
	}
	if test.True() {
		return e.TrueResult
	}
	return e.FalseResult
}

// HCL can mark the entire conditional from either arm and can convert the
// selected arm to a different type. The evaluated result owns both decisions.
func (a *expressionReader) selectedValues(e *hclsyntax.ConditionalExpr, bound boundValue) (hcl.Expression, cty.Value, cty.Value) {
	branch := a.branch(e)
	if branch != nil {
		result := a.effective(e, bound)
		if !result.IsMarked() {
			return branch, a.evaluate(branch), result
		}
	}
	return nil, cty.NilVal, cty.NilVal
}

func (a *expressionReader) unchangedBranch(e *hclsyntax.ConditionalExpr) hcl.Expression {
	branch, input, output := a.selectedValues(e, nil)
	if branch != nil && input.Type().Equals(output.Type()) {
		return branch
	}
	return nil
}

func (a *expressionReader) readConditional(e *hclsyntax.ConditionalExpr, p position, keys []sourceStep, bound boundValue) (value, bool) {
	var whole boundValue
	if len(keys) == 0 {
		whole = bound
	}
	branch, input, output := a.selectedValues(e, whole)
	if branch == nil {
		return value{}, false
	}
	// A partially evaluated condition can look settled until binding an
	// input exposes a conversion error or changes which try argument wins.
	// A stronger set predicate may already have proved an unknown host result.
	unchanged := input.Type().Equals(output.Type())
	// A scoped placeholder can make a surrounding operation look known even
	// when the real host call fails. Only an independently bound, public
	// result can supply this selection.
	if !unchanged && a.scope.dependsOn(e.Condition) && !implementedIterationCalls(e.Condition) {
		at := origin{Range: e.Range()}
		if bound != nil && a.publicSources(e, a.scope, map[string]bool{}, collectionInput) {
			if v := bound(); v != cty.NilVal {
				return fromValue(v, at, p), true
			}
		}
		return value{at: at}, true
	}
	if !unchanged || a.hasScopedDecision(e.Condition, a.scope) {
		if observed := a.ordinaryValue(e.Condition); observed.IsKnown() && !a.stableIterationSource(e.Condition, observed.RawEquals) {
			return value{at: origin{Range: e.Range()}}, true
		}
	}
	if unchanged {
		return a.readSource(branch, p, keys, a.scope, bound)
	}
	if !alignedContainers(input, output) {
		return value{}, false
	}
	return a.readConverted(branch, input, output, origin{Range: e.Range()}, p, keys, bound, true)
}

// Project the iteration once, keeping the lexical scope of each output. Both
// direct reads and subsequent selections (for example each.value.fields from
// a for_each comprehension) can then follow the same source expression.
type forRows struct {
	sequenceShape
	required []iterationScope
	possible []iterationScope // in source order, populated only when some rows are optional
}

func (rows *forRows) append(scope iterationScope, optional bool) {
	if optional {
		if rows.firstGap == nil {
			rows.possible = slices.Clone(rows.required)
		}
		rows.addGap(len(rows.required))
	}
	if rows.firstGap != nil {
		rows.possible = append(rows.possible, scope)
	}
	if !optional {
		rows.required = append(rows.required, scope)
	}
}

type forProjection struct {
	forRows
	groups map[string]*forRows
	host   boundValue
}

func (a *expressionReader) projectFor(e *hclsyntax.ForExpr) (result *forProjection) {
	outer := a.scope
	if outer == nil {
		if projection, ok := a.projections[e]; ok {
			return projection
		}
		defer func() {
			if result != nil {
				if a.projections == nil {
					a.projections = map[*hclsyntax.ForExpr]*forProjection{}
				}
				a.projections[e] = result
			}
		}()
	}
	coll := a.evaluate(e.CollExpr)
	if !coll.IsKnown() && !coll.IsMarked() {
		return a.projectPartialFor(e)
	}
	if coll.IsNull() || coll.IsMarked() || !coll.CanIterateElements() || coll.Type().IsSetType() && !coll.IsWhollyKnown() {
		return nil
	}
	defer func() { a.scope = outer }()
	result = &forProjection{}
	// The SDK can evaluate the whole comprehension in module scope, including
	// Terraform functions that have no implementation in the iterator scope.
	if e.Range().Filename != decodedTemplateFile && !outer.dependsOn(e) {
		result.host = func() cty.Value { return a.moduleValue(e) }
	}
	if e.KeyExpr != nil {
		result.groups = map[string]*forRows{}
	}
	stable := a.bindingSelections(e.CollExpr, outer)
	for it := coll.ElementIterator(); it.Next(); {
		k, v := it.Element()
		scope := make(iterationScope, len(outer)+2)
		maps.Copy(scope, outer)
		scope[e.ValVar] = binding{val: v, source: e.CollExpr, stable: stable, step: sourceStep{index: k, selectKey: coll.Type().IsSetType()}, outer: outer}
		if e.KeyVar != "" {
			scope[e.KeyVar] = binding{val: k, source: e.CollExpr, stable: stable, step: sourceStep{index: k, selectKey: true}, outer: outer}
		}
		a.scope = scope
		optional := false
		if e.CondExpr != nil {
			cond, err := convert.Convert(a.evaluate(e.CondExpr), cty.Bool)
			if err != nil || cond.IsMarked() || cond.IsNull() {
				return nil
			}
			optional = !cond.IsKnown()
			if !optional && !cond.True() {
				continue
			}
		}
		rows := &result.forRows
		if e.KeyExpr != nil {
			if optional && !e.Group {
				return nil
			}
			// An optional row need not evaluate its key in the actual expression.
			prior := a.err
			key, ok := objectKey(a.evaluate(e.KeyExpr))
			if optional {
				a.err = prior
			}
			if !ok || !e.Group && result.groups[key] != nil {
				return nil
			}
			if result.groups[key] == nil {
				result.groups[key] = &forRows{}
			}
			rows = result.groups[key]
		}
		rows.append(scope, optional)
	}
	return result
}

func (a *expressionReader) readFor(e *hclsyntax.ForExpr, p position, bound boundValue) (value, bool) {
	projection := a.projectFor(e)
	if projection == nil {
		return value{}, false
	}
	bound = projection.host.or(bound)
	if projection.firstGap != nil {
		if host := a.effective(e, bound); host.IsKnown() || host.IsMarked() {
			return a.readEvaluated(e, p, bound), true
		}
	}
	outer := a.scope
	defer func() { a.scope = outer }()
	at := origin{Range: e.Range()}
	if e.KeyExpr == nil {
		return a.readRows(e, &projection.forRows, p, nil, bound), true
	}
	result := value{kind: "object", at: at, members: map[string]value{}}
	for _, key := range slices.Sorted(maps.Keys(projection.groups)) {
		group := projection.groups[key]
		if len(group.required) == 0 {
			result.unknownKeys = true
			continue
		}
		child := p.member(key)
		if child == ignored {
			continue
		}
		source := bound.child(cty.StringVal(key))
		var item value
		if e.Group {
			item = a.readRows(e, group, child, nil, source)
		} else {
			a.scope = group.required[0]
			item = a.readBound(e.ValExpr, child, source)
		}
		item.keyAt = origin{Range: e.KeyExpr.Range()}
		if len(group.required) == 1 && group.firstGap == nil {
			a.scope = group.required[0]
			item.keyAt = a.keyOrigin(e.KeyExpr)
		}
		result.members[key] = item
	}
	return result, true
}

// A tuple comprehension and each grouped tuple have the same member and
// position guarantees. Read only mandatory rows in their original scope.
func (a *expressionReader) readRows(e *hclsyntax.ForExpr, rows *forRows, p position, path []sourceStep, bound boundValue) value {
	result := value{kind: "array", at: origin{Range: e.Range()}, sequenceShape: rows.sequenceShape}
	result.tuple = true
	selected := rows.required
	var host cty.Value
	if rows.firstGap != nil && bound != nil {
		host = bound()
		if host != cty.NilVal && host.IsMarked() {
			return fromValue(host, result.at, p)
		}
		if host != cty.NilVal && host.IsKnown() && !host.IsNull() && (host.Type().IsListType() || host.Type().IsTupleType()) {
			// At either extreme the observed length identifies every included
			// source row, even if the rows' values are only partially known.
			switch n := host.LengthInt(); {
			case n < len(rows.required) || n > len(rows.possible):
				return fromValue(host, result.at, p)
			case n == len(rows.possible):
				selected = rows.possible
				result.firstGap = nil
			case n == len(rows.required):
				result.firstGap = nil
			}
		} else {
			host = cty.NilVal
		}
	}
	for i, scope := range selected {
		var source boundValue
		if result.fixedIndex(i) {
			index := cty.NumberIntVal(int64(i))
			source = bound.child(index)
			// A protected encoded string remains opaque when its surrounding
			// tuple reveals that the filtered row was included.
			if host != cty.NilVal {
				if actual := host.Index(index); actual.IsMarked() {
					result.elements = append(result.elements, fromValue(actual, result.at, p.element()))
					continue
				}
			}
		}
		child, _ := a.readSource(e.ValExpr, p.element(), path, scope, source)
		result.elements = append(result.elements, child)
	}
	if host != cty.NilVal && result.firstGap != nil {
		// Intermediate lengths can leave the supplying row ambiguous. Keep
		// the host's known slots and trace only positions that still align.
		return supplementGroupedRows(host, result, p)
	}
	return result
}

func (a *expressionReader) selectFor(e *hclsyntax.ForExpr, p position, keys []sourceStep, bound boundValue) (value, bool) {
	projected := a.projectFor(e)
	if projected == nil {
		return value{}, false
	}
	host := projected.host
	for _, step := range keys {
		if step.selectKey {
			host = nil
			break
		}
		host = host.child(step.index)
	}
	bound = host.or(bound)
	rows := &projected.forRows
	if e.KeyExpr != nil {
		key, known := objectKey(keys[0].index)
		rows = projected.groups[key]
		if !known || rows == nil || len(rows.required) == 0 {
			return value{}, false
		}
		if keys[0].selectKey {
			if len(keys) != 1 || len(rows.required) != 1 || rows.firstGap != nil {
				return value{}, false
			}
			outer := a.scope
			a.scope = rows.required[0]
			defer func() { a.scope = outer }()
			return fromValue(keys[0].index, a.keyOrigin(e.KeyExpr), p), true
		}
		keys = keys[1:]
		if !e.Group {
			return a.readSource(e.ValExpr, p, keys, rows.required[0], bound)
		}
		if len(keys) == 0 {
			return a.readRows(e, rows, p, nil, bound), true
		}
	}
	i, ok := sequenceIndex(keys[0].index, len(rows.required))
	if !ok || keys[0].selectKey || !rows.fixedIndex(i) {
		return value{}, false
	}
	return a.readSource(e.ValExpr, p, keys[1:], rows.required[i], bound)
}
