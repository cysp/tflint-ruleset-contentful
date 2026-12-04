package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	hcljson "github.com/hashicorp/hcl/v2/json"
	tfmarks "github.com/terraform-linters/tflint-plugin-sdk/terraform/lang/marks"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
)

type protectedOperandKey struct {
	at             hcl.Range
	allowSensitive bool
}

func (a *expressionReader) moduleValue(e hcl.Expression) cty.Value {
	if e.Range().Filename == decodedTemplateFile || !a.hasDecision(e) {
		return a.hostValue(e)
	}
	return a.protectedOperand(e, false)
}

// A caught conversion error can turn a protected value into an unmarked known
// result. Ordinary expressions keep the host's implementation and diagnostics.
func (a *expressionReader) protectedOperand(e hcl.Expression, allowSensitive bool) cty.Value {
	raw := a.hostValue(e)
	key := protectedOperandKey{e.Range(), allowSensitive}
	if v, ok := a.protectedOperands[key]; ok {
		return v
	}
	if a.protectedOperands == nil {
		a.protectedOperands = map[protectedOperandKey]cty.Value{}
	}
	a.protectedOperands[key] = cty.DynamicVal
	// The host already evaluated this expression. Probing an unused dependency
	// cannot establish an additional error in the effective expression.
	prior := a.err
	defer func() { a.err = prior }()
	read := func(input hcl.Expression) cty.Value { return a.protectedOperand(input, allowSensitive) }
	expr := e
	native := !hcljson.IsJSONExpression(e)
	if !native {
		if v, ok := jsonMembers(e, read); ok {
			a.protectedOperands[key] = v
			return v
		}
		if template := jsonTemplate(e); template != nil {
			expr = template
		} else {
			a.protectedOperands[key] = raw
			return raw
		}
	}
	ctx, public := a.inputContext(expr, native, read, allowSensitive)
	v := raw
	if ctx != nil && (!native && a.templatePrivateInputs(expr, allowSensitive) || native && (!public || !allowSensitive && containsCall(expr, "sensitive"))) {
		ctx.Functions = maps.Clone(ctx.Functions)
		replay := expr
		if native {
			replay = a.bindPublicExpressions(expr, ctx, allowSensitive)
		}
		projection, diags := replay.Value(ctx)
		if diags.HasErrors() {
			projection = cty.DynamicVal
		}
		// Preserve the distinction between an ordinary unknown and information
		// withheld from an otherwise known result when another local consumes it.
		v, _ = cty.Transform(projection, func(path cty.Path, member cty.Value) (cty.Value, error) {
			if !member.IsKnown() && !member.IsMarked() {
				observed, err := path.Apply(raw)
				if err == nil && observed.IsKnown() {
					member = member.Mark(withheldDecision{})
				}
			}
			return member, nil
		})
	}
	a.protectedOperands[key] = v
	return v
}

type withheldDecision struct{}

// Cache transitive local dependencies. Each declaration is walked once, even
// when several callers refer to it or its local graph contains a diamond.
func (a *expressionReader) hasDecision(e hcl.Expression) bool {
	r := e.Range()
	if result, seen := a.decisions[r]; seen && r.Filename != decodedTemplateFile {
		return result
	}
	if a.decisions == nil {
		a.decisions = map[hcl.Range]bool{}
	}
	a.decisions[r] = false
	result := containsCall(e, "can", "try")
	if !result {
		for _, ref := range e.Variables() {
			if len(ref) < 2 || ref.RootName() != "local" {
				continue
			}
			attr, ok := ref[1].(hcl.TraverseAttr)
			if ok && a.locals[attr.Name] != nil && a.hasDecision(a.locals[attr.Name]) {
				result = true
				break
			}
		}
	}
	if r.Filename != decodedTemplateFile {
		a.decisions[r] = result
	}
	return result
}

// A successful value can change when a caught error appears after binding an
// input. Iterator references may inherit a caught decision from their source.
func (a *expressionReader) hasScopedDecision(e hcl.Expression, scope iterationScope) bool {
	if a.hasDecision(e) {
		return true
	}
	for _, ref := range e.Variables() {
		if _, bound := scope[ref.RootName()]; !bound {
			continue
		}
		source, outer := a.referenceSource(ref, scope)
		if source == nil || a.hasScopedDecision(source, outer) {
			return true
		}
	}
	return false
}

func containsCall(e hcl.Expression, names ...string) bool {
	found := false
	visitFunctionCalls(e, func(call *hclsyntax.FunctionCallExpr) {
		found = found || slices.Contains(names, strings.TrimPrefix(call.Name, "core::"))
	})
	return found
}

// HCL can evaluate the affected operators with protected operands withheld.
// Keep independently public calls and comprehensions in the native host. Each
// thunk refers to its own original range and is evaluated only if HCL asks for
// it, so an error in an unselected arm retains its ordinary behavior.
func (a *expressionReader) bindPublicExpressions(e hcl.Expression, ctx *hcl.EvalContext, allowSensitive bool) hcl.Expression {
	node, ok := e.(hclsyntax.Node)
	if !ok {
		return e
	}
	src := a.files[e.Range().Filename]
	if src == nil {
		return e
	}
	r := e.Range()
	if !r.CanSliceBytes(src.Bytes) {
		return e
	}
	var text strings.Builder
	next := r.Start.Byte
	freeAt := next
	_ = hclsyntax.VisitAll(node, func(n hclsyntax.Node) hcl.Diagnostics {
		at := n.Range()
		if _, scoped := n.(hclsyntax.ChildScope); scoped {
			freeAt = max(freeAt, at.End.Byte)
			return nil
		}
		if at.Start.Byte < max(next, freeAt) {
			return nil
		}
		var source hcl.Expression
		declass := false
		switch child := n.(type) {
		case *hclsyntax.ForExpr:
			source = child
		case *hclsyntax.FunctionCallExpr:
			source = child
			declass = strings.TrimPrefix(child.Name, "core::") == "nonsensitive" && !child.ExpandFinal && len(child.Args) == 1
			if declass {
				source = child.Args[0]
			}
		default:
			return nil
		}
		if !declass && (at == r || !publicInScope(source, ctx, allowSensitive)) {
			return nil
		}
		name := fmt.Sprintf("__tflint_bound_%d", at.Start.Byte)
		for {
			if _, used := ctx.Functions[name]; !used {
				break
			}
			name += "_"
		}
		ctx.Functions[name] = function.New(&function.Spec{
			Type: function.StaticReturnType(cty.DynamicPseudoType),
			Impl: func([]cty.Value, cty.Type) (cty.Value, error) {
				prior := a.err
				a.err = nil
				var v cty.Value
				if declass {
					v = a.protectedOperand(source, true)
				} else {
					v = a.hostValue(source)
				}
				err := a.err
				a.err = prior
				if err != nil {
					return cty.NilVal, err
				}
				if declass {
					var marks cty.ValueMarks
					v, marks = v.Unmark()
					delete(marks, tfmarks.Sensitive)
					v = v.WithMarks(marks)
				}
				return maskProtected(v, allowSensitive)
			},
		})
		text.Write(src.Bytes[next:at.Start.Byte])
		text.WriteString(name + "()")
		next = at.End.Byte
		return nil
	})
	if next == r.Start.Byte {
		return e
	}
	text.Write(src.Bytes[next:r.End.Byte])
	replay, d := hclsyntax.ParseExpression([]byte(text.String()), r.Filename, r.Start)
	if d.HasErrors() {
		return e
	}
	return replay
}

func publicInScope(e hcl.Expression, ctx *hcl.EvalContext, allowSensitive bool) bool {
	if !allowSensitive && containsCall(e, "sensitive") {
		return false
	}
	for _, ref := range e.Variables() {
		v, d := ref.TraverseAbs(ctx)
		if d.HasErrors() {
			return false
		}
		_, marks := v.UnmarkDeep()
		if allowSensitive {
			delete(marks, tfmarks.Sensitive)
		}
		if len(marks) > 0 {
			return false
		}
	}
	return true
}

// The SDK can bind a JSON template, but not individual variable references in
// its decoded text. Keep the host shortcut for public decisions and for a
// declassified result whose inputs carry only sensitivity.
func (a *expressionReader) templateNeedsMask(e hcl.Expression) bool {
	return a.hasDecision(e) && a.templatePrivateInputs(e, false)
}

func (a *expressionReader) templatePrivateInputs(e hcl.Expression, allowSensitive bool) bool {
	// An outer release belongs to the complete host result. Terraform preserves
	// its nested marks. A release inside a larger expression applies only there.
	if call := nativeCall(unwrapExpression(e), "nonsensitive"); call != nil && len(call.Args) == 1 {
		allowSensitive = true
	}
	ctx, _ := a.inputContext(e, false, func(input hcl.Expression) cty.Value { return a.protectedOperand(input, allowSensitive) }, allowSensitive)
	if ctx == nil {
		return true
	}
	allowed := map[hcl.Range]bool{}
	if n, ok := e.(hclsyntax.Node); ok {
		_ = hclsyntax.VisitAll(n, func(n hclsyntax.Node) hcl.Diagnostics {
			call, ok := n.(*hclsyntax.FunctionCallExpr)
			if !ok || strings.TrimPrefix(call.Name, "core::") != "nonsensitive" || call.ExpandFinal || len(call.Args) != 1 {
				return nil
			}
			tr, d := hcl.AbsTraversalForExpr(call.Args[0])
			if !d.HasErrors() && len(tr) >= 2 && tr.RootName() == "var" {
				if attr, ok := tr[1].(hcl.TraverseAttr); ok && a.rootVars[attr.Name].protection != opaqueInput {
					allowed[tr.SourceRange()] = true
				}
			}
			return nil
		})
	}
	if !allowSensitive && containsCall(e, "sensitive") {
		return true
	}
	for _, ref := range e.Variables() {
		if allowSensitive && len(ref) >= 2 && ref.RootName() == "var" {
			if attr, ok := ref[1].(hcl.TraverseAttr); ok && a.rootVars[attr.Name].protection != opaqueInput {
				continue
			}
		}
		if allowed[ref.SourceRange()] {
			continue
		}
		v, d := ref.TraverseAbs(ctx)
		if d.HasErrors() {
			return true
		}
		_, marks := v.UnmarkDeep()
		if allowSensitive {
			delete(marks, tfmarks.Sensitive)
		}
		if len(marks) != 0 {
			return true
		}
	}
	return false
}

// JSON object and tuple members have their own addressable ranges. Evaluate
// them independently so a protected member cannot hide a public host result.
func jsonMembers(e hcl.Expression, read func(hcl.Expression) cty.Value) (cty.Value, bool) {
	if items, d := hcl.ExprList(e); !d.HasErrors() {
		vals := make([]cty.Value, len(items))
		for i, item := range items {
			vals[i] = read(item)
		}
		return cty.TupleVal(vals), true
	}
	if pairs, d := hcl.ExprMap(e); !d.HasErrors() {
		obj := hclsyntax.ObjectConsExpr{SrcRange: e.Range()}
		for _, pair := range pairs {
			obj.Items = append(obj.Items, hclsyntax.ObjectConsItem{
				KeyExpr:   &hclsyntax.LiteralValueExpr{Val: read(pair.Key), SrcRange: pair.Key.Range()},
				ValueExpr: &hclsyntax.LiteralValueExpr{Val: read(pair.Value), SrcRange: pair.Value.Range()},
			})
		}
		v, d := obj.Value(nil)
		if d.HasErrors() {
			return cty.DynamicVal, true
		}
		return v, true
	}
	return cty.NilVal, false
}
