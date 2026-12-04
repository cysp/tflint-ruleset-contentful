package main

import (
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	tfmarks "github.com/terraform-linters/tflint-plugin-sdk/terraform/lang/marks"
	"github.com/zclconf/go-cty/cty"
)

func TestScopedStartsWith(t *testing.T) {
	expr, diags := hclsyntax.ParseExpression([]byte("core::startswith(word, prefix)"), "main.tf", hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	str := cty.StringVal
	unknown := cty.UnknownVal(cty.String)
	refined := unknown.Refine().StringPrefixFull("vis").NewValue()
	undecided := cty.UnknownVal(cty.Bool).RefineNotNull()
	for _, tc := range []struct {
		name               string
		word, prefix, want cty.Value
	}{
		{"word converted", cty.NumberIntVal(123), str("12"), cty.True},
		{"prefix converted", str("trueblue"), cty.True, cty.True},
		{"known shorter word", str("vi"), str("visible"), cty.False},
		{"case sensitive", str("Visible"), str("vis"), cty.False},
		{"empty prefix", unknown, str(""), cty.True},
		{"known matching prefix", refined, str("vi"), cty.True},
		{"known different prefix", refined, str("hi"), cty.False},
		{"longer prefix", refined, str("visible"), undecided},
		{"unknown prefix", str("visible"), unknown, undecided},
		{"sensitive word", str("visible").Mark(tfmarks.Sensitive), str("vi"), cty.True.Mark(tfmarks.Sensitive)},
		{"ephemeral prefix", str("visible"), str("hi").Mark(tfmarks.Ephemeral), cty.False.Mark(tfmarks.Ephemeral)},
		{"invalid null word", cty.NullVal(cty.String), str(""), cty.NilVal},
		{"invalid collection prefix", str("visible"), cty.EmptyTupleVal, cty.NilVal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &hcl.EvalContext{Functions: pureFunctions, Variables: map[string]cty.Value{"word": tc.word, "prefix": tc.prefix}}
			got, ds := expr.Value(ctx)
			if tc.want == cty.NilVal {
				if !ds.HasErrors() {
					t.Fatal("expected invalid argument")
				}
				return
			}
			if ds.HasErrors() || !got.RawEquals(tc.want) {
				t.Fatalf("got %#v (%s), want %#v", got, ds, tc.want)
			}
		})
	}
}

func TestHostFunctionClass(t *testing.T) {
	for _, tc := range []struct {
		name string
		want hostFunctionEffects
	}{
		{"core::uuid", volatileHost},
		{"core::uuidv5", stableHost},
		{"templatefile", unauditedHost},
		{"templatestring", unauditedHost},
		{"core::future", unauditedHost},
		{"provider::example::uuid", unauditedHost},
	} {
		if got := hostFunctionClass(tc.name); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
