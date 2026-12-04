package main

import (
	"maps"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// A local declaration has module scope even when its consumer binds an iterator.
func (a *expressionReader) forSource(e hcl.Expression) (*hclsyntax.ForExpr, iterationScope) {
	scope := a.scope
	seen := map[string]bool{}
	for {
		e = unwrapExpression(e)
		if f, ok := e.(*hclsyntax.ForExpr); ok {
			return f, scope
		}
		tr, d := hcl.AbsTraversalForExpr(e)
		if d.HasErrors() || len(tr) != 2 || tr.RootName() != "local" {
			return nil, nil
		}
		attr, ok := tr[1].(hcl.TraverseAttr)
		if _, shadowed := scope["local"]; shadowed || !ok || seen[attr.Name] || a.locals[attr.Name] == nil {
			return nil, nil
		}
		seen[attr.Name] = true
		e, scope = a.locals[attr.Name], nil
	}
}

// An absent row can still invalidate an enclosing operation if a later
// binding includes it. Test every possible source before tracing the result.
func (a *expressionReader) rowsMatch(e *hclsyntax.ForExpr, rows *forRows, match func(cty.Value) bool) bool {
	outer, prior := a.scope, a.err
	defer func() { a.scope, a.err = outer, prior }()
	a.err = nil
	candidates := rows.required
	if rows.firstGap != nil {
		candidates = rows.possible
	}
	for _, row := range candidates {
		a.scope = row
		if !match(a.evaluate(e.ValExpr)) || a.err != nil {
			return false
		}
	}
	return true
}

// A full splat on a tuple comprehension preserves its row order and types.
// Following static object attributes neither coerces the member nor depends
// on where a preceding optional row lands in the final tuple.
func (a *expressionReader) readRowSplat(e *hclsyntax.SplatExpr, p position, keys []sourceStep, bound boundValue) (value, bool) {
	tr, ok := e.Each.(*hclsyntax.RelativeTraversalExpr)
	if !ok || tr.Source != e.Item {
		return value{}, false
	}
	f, scope := a.forSource(e.Source)
	if f == nil || f.KeyExpr != nil {
		return value{}, false
	}
	if host := a.evaluate(e); host.IsWhollyKnown() || host.IsMarked() {
		return value{}, false
	}
	outer := a.scope
	a.scope = scope
	defer func() { a.scope = outer }()
	projection := a.projectFor(f)
	if projection == nil || !a.rowsMatch(f, &projection.forRows, func(v cty.Value) bool {
		for _, step := range tr.Traversal {
			attr, ok := step.(hcl.TraverseAttr)
			if !ok || v.IsMarked() || !v.Type().IsObjectType() || !v.Type().HasAttribute(attr.Name) || v.Range().CouldBeNull() {
				return false
			}
			v = v.GetAttr(attr.Name)
		}
		return true
	}) {
		return value{}, false
	}
	path := traversalKeys(tr.Traversal)
	if len(keys) == 0 {
		return a.readRows(f, &projection.forRows, p, path, bound), true
	}
	i, valid := sequenceIndex(keys[0].index, len(projection.required))
	if !valid || !projection.fixedIndex(i) || keys[0].selectKey {
		return value{}, false
	}
	return a.readSource(f.ValExpr, p, slices.Concat(path, keys[1:]), projection.required[i], bound)
}

// values returns groups in lexical key order. Each group is a tuple of
// source rows; flatten removes exactly that layer when all possible members
// are leaves. An optional-only group contributes a gap at its lexical position.
func (a *expressionReader) appendGroupedValues(out *value, expr hcl.Expression, p position) bool {
	call := nativeCall(unwrapExpression(expr), "values")
	if call == nil || len(call.Args) != 1 {
		return false
	}
	f, scope := a.forSource(call.Args[0])
	if f == nil || !f.Group {
		return false
	}
	outer := a.scope
	a.scope = scope
	defer func() { a.scope = outer }()
	projection := a.projectFor(f)
	if projection == nil {
		return false
	}
	for _, group := range projection.groups {
		if !a.rowsMatch(f, group, func(v cty.Value) bool { return !mayBeSequence(v.Type()) }) {
			return false
		}
	}
	for _, key := range slices.Sorted(maps.Keys(projection.groups)) {
		group := projection.groups[key]
		out.appendSequence(a.readRows(f, group, p, nil, projection.host.child(cty.StringVal(key))))
	}
	// A context error belongs to this use of the flattened sequence. Its
	// elements retain their original sources for intrinsic validation errors.
	out.use = &out.at
	return true
}
