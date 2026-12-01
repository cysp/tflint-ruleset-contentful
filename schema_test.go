//go:build integration

package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

func checkReleasedSchema(t *testing.T, root string) {
	t.Helper()
	type attributes map[string]struct {
		Type   json.RawMessage
		Nested struct {
			Mode       string `json:"nesting_mode"`
			Attributes attributes
		} `json:"nested_type"`
	}
	var schema struct {
		Format    string `json:"format_version"`
		Providers map[string]struct {
			Resources map[string]struct {
				Block struct{ Attributes attributes }
			} `json:"resource_schemas"`
		} `json:"provider_schemas"`
	}
	if err := json.Unmarshal(command(t, root, 0, "terraform", "providers", "schema", "-json"), &schema); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(schema.Format, "1.") {
		t.Fatalf("unexpected Terraform provider schema format %q", schema.Format)
	}
	fields := schema.Providers[providerAddress].Resources[resourceName].Block.Attributes["fields"].Nested
	items := fields.Attributes["items"].Nested
	if fields.Mode != "list" || items.Mode != "single" {
		t.Fatalf("expected fields list and single items object, got nesting modes %q and %q", fields.Mode, items.Mode)
	}
	for path, attrs := range map[string]attributes{"fields": fields.Attributes, "fields.items": items.Attributes} {
		raw := attrs["validations"].Type
		ty, err := ctyjson.UnmarshalType(raw)
		if err != nil || !ty.Equals(cty.List(cty.String)) {
			t.Errorf("%s.validations must be list(string) in cysp/contentful v0.3.1, got %s", path, raw)
		}
	}
}
