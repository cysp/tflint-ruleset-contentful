package main

import (
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	tfmarks "github.com/terraform-linters/tflint-plugin-sdk/terraform/lang/marks"
)

// A function such as can can return an unmarked result derived from protected
// data. Speculation requires public sources as well as public evaluated values.
func (a *expressionReader) publicExpression(e hcl.Expression, scope iterationScope, locals map[string]bool) bool {
	return a.publicSources(e, scope, locals, publicOnly)
}

type sourcePolicy uint8

const (
	publicOnly sourcePolicy = iota
	collectionInput
	// A primitive result has no nested marks. An explicit nonsensitive call
	// may release sensitivity in its sources but cannot release other marks.
	releasedPrimitive
)

// Collection operations can also use file: its result inherits the path's
// marks. A template can introduce its own marks.
func (a *expressionReader) publicSources(e hcl.Expression, scope iterationScope, locals map[string]bool, policy sourcePolicy) bool {
	node, native := e.(hclsyntax.Node)
	if !native {
		return false
	}
	public := true
	var releasedRefs map[hcl.Range]bool
	skipEnd := -1
	_ = hclsyntax.VisitAll(node, func(n hclsyntax.Node) hcl.Diagnostics {
		if !public || n.Range().Start.Byte < skipEnd {
			return nil
		}
		switch v := n.(type) {
		case *hclsyntax.LiteralValueExpr:
			_, marks := v.Val.UnmarkDeep()
			if policy == releasedPrimitive {
				delete(marks, tfmarks.Sensitive)
			}
			public = len(marks) == 0
		case *hclsyntax.FunctionCallExpr:
			name := strings.TrimPrefix(v.Name, "core::")
			if policy == collectionInput && name == "nonsensitive" && !v.ExpandFinal && len(v.Args) == 1 {
				public = a.publicRelease(v, scope, locals)
				skipEnd = v.Range().End.Byte
				if releasedRefs == nil {
					releasedRefs = map[hcl.Range]bool{}
				}
				for _, tr := range v.Variables() {
					releasedRefs[tr.SourceRange()] = true
				}
				return nil
			}
			_, pure := pureFunctions[v.Name]
			switch name {
			case "file":
				public = policy != publicOnly
			case "sensitive", "nonsensitive":
				public = policy == releasedPrimitive
			default:
				public = pure
			}
		}
		return nil
	})
	if !public {
		return false
	}
	for _, tr := range e.Variables() {
		if releasedRefs[tr.SourceRange()] {
			continue
		}
		if b, bound := scope[tr.RootName()]; bound {
			if b.publicSource == nil || !b.publicSource(b.step.index, tr) {
				return false
			}
			continue
		}
		if len(tr) < 2 {
			return false
		}
		attr, ok := tr[1].(hcl.TraverseAttr)
		if !ok {
			return false
		}
		switch tr.RootName() {
		case "var":
			protection := a.rootVars[attr.Name]
			if protection != publicInput && (policy != releasedPrimitive || protection != sensitiveInput) {
				return false
			}
		case "local":
			if _, seen := locals[attr.Name]; !seen {
				expr := a.locals[attr.Name]
				if expr == nil {
					return false
				}
				locals[attr.Name] = false
				locals[attr.Name] = a.publicSources(expr, nil, locals, policy)
			}
			if !locals[attr.Name] {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// A primitive has no nested marks. Its explicit release permits sensitivity
// in its sources, while an ephemeral or unobserved source still withholds it.
func (a *expressionReader) publicRelease(call *hclsyntax.FunctionCallExpr, scope iterationScope, locals map[string]bool) bool {
	prior := a.err
	result := a.evaluate(call)
	a.err = prior // A speculative source check can inspect an unselected arm.
	if result.ContainsMarked() {
		return false
	}
	input := call.Args[0]
	if result.Type().IsPrimitiveType() {
		return a.publicSources(input, scope, map[string]bool{}, releasedPrimitive)
	}
	// Removing an explicit container mark leaves its children's marks intact.
	wrapped := nativeCall(unwrapExpression(input), "sensitive")
	return wrapped != nil && len(wrapped.Args) == 1 && a.publicSources(wrapped.Args[0], scope, locals, collectionInput)
}
