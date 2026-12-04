package main

import (
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	tfmarks "github.com/terraform-linters/tflint-plugin-sdk/terraform/lang/marks"
	"github.com/zclconf/go-cty/cty"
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

// Plain file operations propagate their arguments' marks. A template can
// introduce its own marks, even with a literal path and public arguments.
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
			case "file", "filebase64", "fileexists", "fileset", "filemd5", "filesha1", "filesha256", "filesha512", "filebase64sha256", "filebase64sha512":
				public = policy != publicOnly
			case "sensitive", "nonsensitive":
				public = policy == releasedPrimitive
			default:
				public = pure || policy == collectionInput && hostFunctionClass(v.Name) != unauditedHost
			}
		}
		return nil
	})
	if !public {
		return false
	}
	constructors := staticConstructors{}
	for _, tr := range e.Variables() {
		if releasedRefs[tr.SourceRange()] {
			continue
		}
		var source hcl.Expression
		var sourceScope iterationScope
		if b, bound := scope[tr.RootName()]; bound {
			if policy != collectionInput || b.source == nil {
				if b.publicSource == nil || !b.publicSource(b.step.index, tr) {
					return false
				}
				continue
			}
			v, d := tr.TraverseAbs(&hcl.EvalContext{Variables: map[string]cty.Value{tr.RootName(): b.val}})
			if d.HasErrors() || v.ContainsMarked() {
				return false
			}
		} else {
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
				continue
			case "local":
				source = a.locals[attr.Name]
			default:
				return false
			}
		}
		if policy == collectionInput {
			source, sourceScope = a.referenceSource(tr, scope, constructors)
		}
		if source == nil {
			return false
		}
		if sourceScope != nil {
			if !a.publicSources(source, sourceScope, locals, policy) {
				return false
			}
			continue
		}
		key := source.Range().String()
		if _, seen := locals[key]; !seen {
			locals[key] = false
			locals[key] = a.publicSources(source, nil, locals, policy)
		}
		if !locals[key] {
			return false
		}
	}
	return true
}

// These additional core functions in TFLint's Terraform function registry
// cannot introduce a mark independently of their arguments. The host still
// evaluates the call. Templates and extension functions have no such proof.
type hostFunctionEffects uint8

const (
	unauditedHost hostFunctionEffects = iota
	stableHost
	volatileHost
)

// TFLint registers these functions and keeps its impureFunctions list private.
// https://github.com/terraform-linters/tflint/blob/v0.66.0/terraform/lang/functions.go#L18-L224
func hostFunctionClass(name string) hostFunctionEffects {
	switch strings.TrimPrefix(name, "core::") {
	case "bcrypt", "timestamp", "uuid":
		return volatileHost
	case "abspath", "alltrue", "anytrue", "base64decode", "base64encode", "base64gzip", "base64sha256", "base64sha512",
		"basename", "cidrhost", "cidrnetmask", "cidrsubnet", "cidrsubnets", "coalesce", "convert", "dirname",
		"endswith", "ephemeralasnull", "index", "issensitive", "list", "log", "lookup", "map", "matchkeys", "md5",
		"one", "pathexpand", "plantimestamp", "pow", "rsadecrypt", "sha1", "sha256", "sha512", "strcontains",
		"sum", "textdecodebase64", "textencodebase64", "timecmp", "transpose", "urlencode", "uuidv5",
		"yamldecode", "yamlencode":
		return stableHost
	}
	return unauditedHost
}

// TFLint evaluates separate expressions through separate host requests. Its
// three impure functions can return different values within the same lint run.
// A public result remains public even when it cannot establish equality.
func (a *expressionReader) repeatableInputs(e hcl.Expression) bool {
	seen := map[hcl.Expression]bool{}
	constructors := staticConstructors{}
	var stable func(hcl.Expression, iterationScope) bool
	stable = func(expr hcl.Expression, scope iterationScope) bool {
		if scope == nil {
			if seen[expr] {
				return true
			}
			seen[expr] = true
		}
		volatile := false
		visitFunctionCalls(expr, func(call *hclsyntax.FunctionCallExpr) {
			volatile = volatile || hostFunctionClass(call.Name) == volatileHost
		})
		if volatile {
			return false
		}
		for _, ref := range expr.Variables() {
			source, sourceScope := a.referenceSource(ref, scope, constructors)
			if source != nil && !stable(source, sourceScope) {
				return false
			}
		}
		return true
	}
	return stable(e, a.scope)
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
	var input hcl.Expression = call.Args[0]
	if result.Type().IsPrimitiveType() {
		return a.publicSources(input, scope, map[string]bool{}, releasedPrimitive)
	}
	// Only the outer mark of a container is removed. Follow aliases and
	// outer sensitive wrappers, then require public contents. A root variable
	// takes its value from literal input and its protection from its declaration.
	seen := map[string]bool{}
	for {
		input = unwrapExpression(input)
		if wrapped := nativeCall(input, "sensitive"); wrapped != nil && len(wrapped.Args) == 1 {
			input = wrapped.Args[0]
			continue
		}
		tr, d := hcl.AbsTraversalForExpr(input)
		if d.HasErrors() || len(tr) != 2 {
			return a.publicSources(input, scope, locals, collectionInput)
		}
		attr, ok := tr[1].(hcl.TraverseAttr)
		if !ok {
			return false
		}
		if _, shadowed := scope[tr.RootName()]; shadowed {
			return a.publicSources(input, scope, locals, collectionInput)
		}
		switch tr.RootName() {
		case "var":
			return a.rootVars[attr.Name] != opaqueInput
		case "local":
			if seen[attr.Name] || a.locals[attr.Name] == nil {
				return false
			}
			seen[attr.Name] = true
			input, scope = a.locals[attr.Name], nil
		default:
			return false
		}
	}
}
