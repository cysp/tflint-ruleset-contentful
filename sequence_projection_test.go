package main

import (
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

func TestFlattenReusesOrderedElementSchema(t *testing.T) {
	const source = `flatten(concat([[
		jsonencode({"message"=var.note,"size"={"max"=1}}),
		jsonencode({"message"=var.note,"size"={"max"=2}})
	]], []))`
	expr, diags := hclsyntax.ParseExpression([]byte(source), "main.tf", hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	ctx := &hcl.EvalContext{
		Variables: map[string]cty.Value{"var": cty.ObjectVal(map[string]cty.Value{"note": cty.UnknownVal(cty.String)})},
		Functions: map[string]function.Function{"concat": stdlib.ConcatFunc, "flatten": stdlib.FlattenFunc, "jsonencode": stdlib.JSONEncodeFunc},
	}
	reader := expressionReader{moduleValues: map[hcl.Range]cty.Value{}}
	diags = hclsyntax.VisitAll(expr, func(n hclsyntax.Node) hcl.Diagnostics {
		if e, ok := n.(hcl.Expression); ok {
			v, d := e.Value(ctx)
			reader.moduleValues[e.Range()] = v
			return d
		}
		return nil
	})
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	list := reader.read(expr, validationList)
	if len(list.elements) != 2 {
		t.Fatalf("expected two public leaves, got %d", len(list.elements))
	}
	for i, rule := range list.elements {
		n := rule.get("size").get("max").number
		if n == nil {
			t.Fatalf("leaf %d lost its bound", i)
		}
		if got, _ := n.Int64(); got != int64(i+1) {
			t.Fatalf("leaf %d received maximum %d", i, got)
		}
	}
	if count := len(reader.sequences); count != 1 {
		t.Fatalf("expected one projection of concat for both ordered slots, got %d", count)
	}
}
