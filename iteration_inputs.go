package main

import (
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// An apparently known HCL result can change when a later conversion fails,
// including when try catches that error. Check the row's actual bindings.
// For one unresolved public Boolean, HCL can check every completion directly.
type iterationInputs struct {
	rows     []hcl.Traversal
	boolean  string
	nullable bool
	direct   bool
	locals   map[string][]cty.Value
}

// Module locals need their own context. In particular, an iterator named "var"
// must stay bound to its row when a local reads an unresolved root variable.
type sampledLocal struct {
	variable string
	nullable bool
	values   []cty.Value
}

func (a *expressionReader) iterationInputs(expr hcl.Expression, scope iterationScope) *iterationInputs {
	return a.collectIterationInputs(expr, scope, map[hcl.Expression]*sampledLocal{})
}

func (a *expressionReader) collectIterationInputs(expr hcl.Expression, scope iterationScope, memo map[hcl.Expression]*sampledLocal) *iterationInputs {
	inputs := &iterationInputs{}
	refs := expr.Variables()
	if len(refs) == 0 {
		return inputs
	}
	fixed := a.fixedInputs(expr, scope)
	for _, ref := range refs {
		if fixed[ref.SourceRange()] {
			continue
		}
		if b, ok := scope[ref.RootName()]; ok {
			if !a.stableBinding(ref, scope, b) {
				return nil
			}
			inputs.rows = append(inputs.rows, ref)
			continue
		}
		if len(ref) < 2 {
			return nil
		}
		attr, named := ref[1].(hcl.TraverseAttr)
		if !named {
			return nil
		}
		if ref.RootName() == "local" {
			sample := a.sampleLocal(a.locals[attr.Name], memo)
			if sample == nil {
				// Unrelated attributes can be unknown or protected. A
				// statically selected concrete member still needs no replay.
				source, outer := a.referenceSource(ref, scope)
				if outer != nil {
					return nil
				}
				member := a.sampleLocal(source, memo)
				if member == nil || member.variable != "" {
					return nil
				}
				continue
			}
			if sample.variable != "" {
				if !inputs.acceptVariable(sample.variable, sample.nullable) {
					return nil
				}
				if inputs.locals == nil {
					inputs.locals = map[string][]cty.Value{}
				}
				inputs.locals[attr.Name] = sample.values
			}
			continue
		}
		if expr.Range().Filename == decodedTemplateFile {
			return nil
		}
		// Path and workspace values come from the active Terraform context
		// independently of any unresolved root input.
		switch ref.RootName() {
		case "var", "path", "terraform":
		default:
			return nil
		}
		v := a.hostValue(&hclsyntax.ScopeTraversalExpr{Traversal: ref, SrcRange: ref.SourceRange()})
		if v.IsWhollyKnown() {
			continue
		}
		decl := a.rootVars[attr.Name]
		if ref.RootName() != "var" || len(ref) != 2 || v.Type() != cty.Bool || v.IsMarked() || decl.protection != publicInput ||
			!inputs.acceptVariable(attr.Name, v.Range().CouldBeNull() && !decl.nonNull) {
			return nil
		}
		inputs.direct = true
	}
	if inputs.boolean != "" && !implementedIterationCalls(expr) {
		return nil
	}
	return inputs
}

// A resource instance or enclosing loop can hold a concrete result computed
// before a conversion fails. Recheck the selected term in its original scope.
func (a *expressionReader) stableBinding(ref hcl.Traversal, scope iterationScope, b binding) bool {
	source, owner, steps, ok := a.traversalSource(ref, scope, nil)
	if source == nil || !ok {
		// A concrete count index or a finite candidate row has its own proof.
		return b.stable != nil && b.stable(nil, cty.NilVal)
	}
	observed, d := ref.TraverseAbs(&hcl.EvalContext{Variables: map[string]cty.Value{ref.RootName(): b.val}})
	if d.HasErrors() || !observed.IsWhollyKnown() || observed.ContainsMarked() {
		return false
	}
	outer := a.scope
	defer func() { a.scope = outer }()
	term, ownerScope, exact := a.staticSource(source, owner, steps, stableOrigin)
	if !exact {
		return b.stable != nil && b.stable(steps, observed)
	}
	a.scope = ownerScope
	return (!a.scope.dependsOn(term) || implementedIterationCalls(term)) &&
		a.stableIterationSource(term, observed.RawEquals)
}

func (in *iterationInputs) acceptVariable(name string, nullable bool) bool {
	if in.boolean != "" && (in.boolean != name || in.nullable != nullable) {
		return false
	}
	in.boolean, in.nullable = name, nullable
	return true
}

func (a *expressionReader) sampleLocal(expr hcl.Expression, memo map[hcl.Expression]*sampledLocal) *sampledLocal {
	if expr == nil {
		return nil
	}
	if sample, seen := memo[expr]; seen {
		return sample
	}
	if len(memo) >= maxFilterTerms {
		return nil
	}
	memo[expr] = nil
	result := a.sampleInScope(expr, nil, memo)
	memo[expr] = result
	return result
}

func (a *expressionReader) sampleInScope(expr hcl.Expression, scope iterationScope, memo map[hcl.Expression]*sampledLocal) *sampledLocal {
	outer := a.scope
	a.scope = scope
	defer func() { a.scope = outer }()
	inputs := a.collectIterationInputs(expr, scope, memo)
	if inputs == nil {
		return nil
	}
	result := &sampledLocal{variable: inputs.boolean, nullable: inputs.nullable}
	if inputs.boolean == "" && len(inputs.rows) == 0 {
		return result // Module inputs are already observed by the ordinary host.
	}
	if !implementedIterationCalls(expr) || !a.publicSources(expr, scope, map[string]bool{}, collectionInput) || !a.repeatableInputs(expr) {
		return nil
	}
	ctx, _ := a.scopedContext(expr, expr.Range().Filename != decodedTemplateFile)
	record := func(v cty.Value) bool {
		result.values = append(result.values, v)
		return true
	}
	if ctx == nil || !inputs.agrees(expr, ctx, record) {
		return nil
	}
	if inputs.boolean == "" {
		// No alternate root bindings were needed, but this source still
		// depends on the enclosing iterator. Observe its actual evaluation.
		v, d := expr.Value(ctx)
		if d.HasErrors() || !v.IsWhollyKnown() || v.ContainsMarked() {
			return nil
		}
		record(v)
	}
	return result
}

func replayMembers(ctx *hcl.EvalContext, namespace string) map[string]cty.Value {
	root := hcl.Traversal{hcl.TraverseRoot{Name: namespace}}
	members, d := root.TraverseAbs(ctx)
	if d.HasErrors() || !members.IsKnown() || members.IsMarked() || members.IsNull() || !members.Type().IsObjectType() {
		return nil
	}
	return members.AsValueMap()
}

// The caller applies its result conversion to each possible value. For a
// known observation they must agree; an unknown filter may vary if each
// completion successfully produces a public, non-null Boolean.
func (in *iterationInputs) agrees(expr hcl.Expression, ctx *hcl.EvalContext, accept func(cty.Value) bool) bool {
	if in == nil {
		return false
	}
	for _, tr := range in.rows {
		if v, d := tr.TraverseAbs(ctx); d.HasErrors() || !v.IsWhollyKnown() {
			return false
		}
	}
	if in.boolean == "" {
		return true
	}
	var vars, locals map[string]cty.Value
	if in.direct {
		vars = replayMembers(ctx, "var")
		if vars == nil {
			return false
		}
	}
	if len(in.locals) > 0 {
		locals = replayMembers(ctx, "local")
		if locals == nil {
			return false
		}
	}
	replay := ctx.NewChild()
	replay.Variables = map[string]cty.Value{}
	choices := []cty.Value{cty.False, cty.True}
	if in.nullable {
		choices = append(choices, cty.NullVal(cty.Bool))
	}
	for i, choice := range choices {
		if vars != nil {
			vars[in.boolean] = choice
			replay.Variables["var"] = cty.ObjectVal(vars)
		}
		if locals != nil {
			for name, values := range in.locals {
				locals[name] = values[i]
			}
			replay.Variables["local"] = cty.ObjectVal(locals)
		}
		v, d := expr.Value(replay)
		if d.HasErrors() || v.ContainsMarked() || !v.IsWhollyKnown() || !accept(v) {
			return false
		}
	}
	return true
}

// Validate a concrete source segment before using its members as finite facts.
// The ordinary host value remains authoritative when all inputs are concrete.
func (a *expressionReader) stableIterationSource(expr hcl.Expression, accept func(cty.Value) bool) bool {
	in := a.iterationInputs(expr, a.scope)
	if in == nil || len(in.rows) == 0 && in.boolean == "" {
		return in != nil
	}
	ctx, _ := a.scopedContext(expr, expr.Range().Filename != decodedTemplateFile)
	return ctx != nil && in.agrees(expr, ctx, accept)
}

func (in *iterationInputs) agreesBoolean(expr hcl.Expression, ctx *hcl.EvalContext, observed cty.Value) bool {
	return in.agrees(expr, ctx, func(v cty.Value) bool {
		b, err := convert.Convert(v, cty.Bool)
		return err == nil && !b.IsNull() && (!observed.IsKnown() || b.RawEquals(observed))
	})
}
