package main

import (
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

func TestExpandedSetPredicateCache(t *testing.T) {
	reader := expressionReader{rootVars: map[string]rootVariable{"pick": {protection: publicInput}}}
	// Two decoded templates can have identical source ranges and distinct sets.
	for i, tc := range []struct {
		expr string
		want cty.Value
	}{
		{`contains(setunion([["a"], var.pick ? ["b"] : []]...), "a")`, cty.True},
		{`contains(setunion([["c"], var.pick ? ["b"] : []]...), "a")`, cty.False},
	} {
		expr, diags := hclsyntax.ParseExpression([]byte(tc.expr), decodedTemplateFile, hcl.InitialPos)
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		for range 2 {
			budget := maxFilterTerms
			if got := reader.setScalar(expr, &budget); !got.RawEquals(tc.want) {
				t.Fatalf("predicate %d: got %#v, want %#v", i, got, tc.want)
			}
		}
		if entries := len(reader.moduleSetMembers); entries != i+1 {
			t.Fatalf("got %d cached sets for %d authored calls", entries, i+1)
		}
	}
}
