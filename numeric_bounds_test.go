package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"
)

func TestRawJSONBounds(t *testing.T) {
	aboveOne := "1." + strings.Repeat("0", 199) + "1"
	// Exponent magnitude must not determine how much memory a bound needs.
	huge := "1e100000000000000000000"
	for _, tc := range []struct{ name, typ, rule, want string }{
		{"reversed", "Number", fmt.Sprintf(`{"range":{"min":%s,"max":1}}`, aboveOne), "range.max must be at least min"},
		{"ordered", "Number", fmt.Sprintf(`{"range":{"min":1,"max":%s}}`, aboveOne), ""},
		{"fractional count", "Symbol", fmt.Sprintf(`{"size":{"min":%s}}`, aboveOne), "size.min must be a nonnegative integer"},
		{"whole count", "Symbol", `{"size":{"min":1.000}}`, ""},
		{"equal exponent", "Number", `{"range":{"min":123.400e-3,"max":0.1234}}`, ""},
		{"negative reversed", "Number", `{"range":{"min":-1.23,"max":-1.231}}`, "range.max must be at least min"},
		{"huge integer", "Symbol", fmt.Sprintf(`{"size":{"min":%s}}`, huge), ""},
		{"equal huge", "Number", fmt.Sprintf(`{"range":{"min":%s,"max":10e99999999999999999999}}`, huge), ""},
		{"tiny negative", "Symbol", `{"size":{"min":-1e-100000000000000000000}}`, "size.min must be a nonnegative integer"},
		{"negative zero", "Symbol", `{"size":{"min":-0.00e-100000000000000000000}}`, ""},
		{"malformed exponent", "Number", `{"range":{"min":1e+}}`, "validation must contain valid JSON"},
		{"trailing content", "Number", `{"range":{"min":1}} 2`, "validation must contain valid JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var issues diagnostics
			issues.validation(fromValue(cty.StringVal(tc.rule), origin{}, encodedRule), fieldContext{typ: tc.typ}, "")
			checkIssue(t, issues, tc.want)
		})
	}
}

func TestNumericPlacementAcrossRepresentations(t *testing.T) {
	// Placement can compare a Terraform projection with a serialized host
	// value. Terraform's encoding of 0.1 is exactly the JSON token 0.1.
	native := fromValue(cty.MustParseNumberVal("0.1"), origin{}, jsonValue)
	for _, tc := range []struct {
		raw      string
		conflict bool
	}{
		{"10e-2", false},
		{"0.1" + strings.Repeat("0", 200) + "1", true},
	} {
		raw := fromValue(cty.StringVal(tc.raw), origin{}, encodedRule)
		if conflictsWith(native, raw) != tc.conflict || conflictsWith(raw, native) != tc.conflict {
			t.Errorf("unexpected placement comparison for %s", tc.raw)
		}
	}
}
