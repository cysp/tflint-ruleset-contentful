//go:build integration

package main

import (
	"encoding/json"
	"testing"

	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// Measure the validation checks on the recorded portal model after evaluation.
func BenchmarkPortalValidations(b *testing.B) {
	data, err := json.Marshal(portalFields(b))
	if err != nil {
		b.Fatal(err)
	}
	var model ctyjson.SimpleJSONValue
	if err := model.UnmarshalJSON(data); err != nil {
		b.Fatal(err)
	}
	projected := fromValue(model.Value, origin{}, fieldList)
	for b.Loop() {
		var findings diagnostics
		findings.checkFields(projected, func() string { return "example" })
		if len(findings) != 0 {
			b.Fatalf("unexpected findings: %v", findings)
		}
	}
}
