package main

import (
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/terraform-linters/tflint-plugin-sdk/hclext"
)

func resourceProvider(attr *hclext.Attribute) string {
	if attr == nil {
		return "contentful"
	}
	tr, diags := hcl.AbsTraversalForExpr(attr.Expr)
	if diags.HasErrors() {
		// Terraform parses legacy quoted references as native HCL traversals.
		r := attr.Expr.Range()
		tr, diags = hclsyntax.ParseTraversalAbs([]byte(literalString(attr.Expr)), r.Filename, r.Start)
	}
	if diags.HasErrors() {
		return ""
	}
	return tr.RootName()
}
