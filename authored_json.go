package main

import (
	"encoding/json/jsontext"
	"strconv"

	"github.com/zclconf/go-cty/cty"
)

// Decode the authored JSON directly into the same validation shape as HCL,
// retaining each number's original decimal digits and each member's origin.
func (v *value) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	t, err := d.ReadToken()
	if err != nil {
		return err
	}
	switch t.Kind() {
	case 'n':
		v.kind = "null"
	case 't', 'f':
		v.kind = "boolean"
	case '"':
		v.kind = "string"
		v.str = cty.NormalizeString(t.String())
	case '0':
		v.kind = "number"
		v.literal = parseDecimal(t.String())
	case '{':
		v.kind = "object"
		v.members = map[string]value{}
		for d.PeekKind() != '}' {
			name, err := d.ReadToken()
			if err != nil {
				return err
			}
			key := cty.NormalizeString(name.String())
			at := v.at.child(key)
			child := value{at: at, keyAt: at}
			if err := child.UnmarshalJSONFrom(d); err != nil {
				return err
			}
			v.members[key] = child
		}
		_, err = d.ReadToken()
	case '[':
		v.kind = "array"
		for d.PeekKind() != ']' {
			child := value{at: v.at.child(strconv.Itoa(len(v.elements)))}
			if err := child.UnmarshalJSONFrom(d); err != nil {
				return err
			}
			v.elements = append(v.elements, child)
		}
		_, err = d.ReadToken()
	}
	return err
}
