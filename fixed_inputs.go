package main

import (
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// Some expressions are independent of their unknown terms: a static collection
// shape consumes only keys/length, and a public, correctly typed logical
// operand can be skipped by HCL. Their references need no Boolean replay.
func (a *expressionReader) fixedInputs(e hcl.Expression, scope iterationScope) map[hcl.Range]bool {
	root, ok := e.(hclsyntax.Node)
	if !ok {
		return nil
	}
	outer := a.scope
	a.scope = scope
	defer func() { a.scope = outer }()
	var fixed map[hcl.Range]bool
	checked := map[hcl.Expression]bool{}
	skipEnd := -1
	_ = hclsyntax.VisitAll(root, func(n hclsyntax.Node) hcl.Diagnostics {
		r := n.Range()
		if _, nested := n.(hclsyntax.ChildScope); nested {
			skipEnd = max(skipEnd, r.End.Byte)
		}
		if r.Start.Byte < skipEnd {
			return nil
		}
		var expr hcl.Expression
		switch node := n.(type) {
		case *hclsyntax.FunctionCallExpr:
			if !a.hasFixedShape(node, checked) {
				return nil
			}
			expr = node
		case *hclsyntax.BinaryOpExpr:
			if node.Op.ShortCircuit == nil || !a.constantDecides(node.Op, node.LHS, node.RHS) && !a.constantDecides(node.Op, node.RHS, node.LHS) {
				return nil
			}
			expr = node
		default:
			return nil
		}
		if fixed == nil {
			fixed = map[hcl.Range]bool{}
		}
		for _, ref := range expr.Variables() {
			fixed[ref.SourceRange()] = true
		}
		skipEnd = r.End.Byte
		return nil
	})
	return fixed
}

func (a *expressionReader) constantDecides(op *hclsyntax.Operation, candidate, other hcl.Expression) bool {
	source, _ := a.localDefinition(candidate)
	literal, ok := source.(*hclsyntax.LiteralValueExpr)
	return ok && a.decisiveBoolean(op, literal.Val, other) != cty.NilVal
}

func (a *expressionReader) hasFixedShape(call *hclsyntax.FunctionCallExpr, checked map[hcl.Expression]bool) bool {
	length, keys := nativeCall(call, "length"), nativeCall(call, "keys")
	if length == nil && keys == nil || call.ExpandFinal || len(call.Args) != 1 {
		return false
	}
	source, scope := a.localDefinition(call.Args[0])
	switch source.(type) {
	case *hclsyntax.ObjectConsExpr:
	case *hclsyntax.TupleConsExpr:
		if keys != nil {
			return false
		}
	default:
		return false
	}
	return a.suppliedTerm(source, scope, checked)
}
