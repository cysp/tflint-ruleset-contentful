package main

import (
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

type countedKey struct {
	hclsyntax.Expression
	reads int
}

func (k *countedKey) Value(ctx *hcl.EvalContext) (cty.Value, hcl.Diagnostics) {
	k.reads++
	return k.Expression.Value(ctx)
}

func TestRepeatedReleasedMemberLookups(t *testing.T) {
	parse := func(src string) hclsyntax.Expression {
		t.Helper()
		e, d := hclsyntax.ParseExpression([]byte(src), "main.tf", hcl.InitialPos)
		if d.HasErrors() {
			t.Fatal(d)
		}
		return e
	}
	obj := parse(`{first=sensitive("a"),second=sensitive("b")}`).(*hclsyntax.ObjectConsExpr)
	var keys []*countedKey
	for i := range obj.Items {
		key := &countedKey{Expression: obj.Items[i].KeyExpr}
		keys = append(keys, key)
		obj.Items[i].KeyExpr = key
	}
	reader := expressionReader{locals: map[string]hcl.Expression{"entries": obj}}
	for range 4 {
		for _, tc := range []struct{ key, want string }{{"first", "a"}, {"second", "b"}} {
			v := reader.read(parse("nonsensitive(local.entries."+tc.key+")"), jsonValue)
			if v.kind != "string" || v.str != tc.want {
				t.Fatalf("key %s: got %q, want %q", tc.key, v.str, tc.want)
			}
		}
	}
	for _, key := range keys {
		if key.reads != 1 {
			t.Errorf("read static constructor key %d times, want 1", key.reads)
		}
	}
}
