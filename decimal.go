package main

import (
	"cmp"
	"math/big"
	"strings"
)

// A JSON number in scientific notation. Keeping its decimal point position
// separate avoids expanding a short literal such as 1e100000000000000000000.
type decimal struct {
	digits string  // significant digits with no leading or trailing zeros
	order  big.Int // digits to the left of the decimal point
	sign   int
}

// The JSON decoder or Terraform has already validated the numeric syntax.
func parseDecimal(text string) *decimal {
	mantissa, negative := strings.CutPrefix(text, "-")
	exponent := ""
	if i := strings.IndexAny(mantissa, "eE"); i >= 0 {
		mantissa, exponent = mantissa[:i], mantissa[i+1:]
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	significant := strings.TrimLeft(whole+fraction, "0")
	if significant == "" {
		return &decimal{}
	}
	d := &decimal{digits: strings.TrimRight(significant, "0"), sign: 1}
	if negative {
		d.sign = -1
	}
	if exponent != "" {
		d.order.SetString(exponent, 10)
	}
	d.order.Add(&d.order, big.NewInt(int64(len(significant)-len(fraction))))
	return d
}

func (v value) nonnegativeInteger() bool {
	if v.number != nil {
		return v.number.Sign() >= 0 && v.number.IsInt()
	}
	d := v.literal
	return d.sign >= 0 && d.order.Cmp(big.NewInt(int64(len(d.digits)))) >= 0
}

// Native operands already have Terraform's precision. When comparing a native
// value with serialized JSON, use the shortest decimal jsonencode would emit.
func (v value) compareNumber(w value) int {
	if v.number != nil && w.number != nil {
		return v.number.Cmp(w.number)
	}
	if v.number != nil && v.number.IsInf() {
		return v.number.Sign()
	}
	if w.number != nil && w.number.IsInf() {
		return -w.number.Sign()
	}
	d, other := v.decimalValue(), w.decimalValue()
	if d.sign != other.sign {
		return cmp.Compare(d.sign, other.sign)
	}
	if order := d.order.Cmp(&other.order); order != 0 {
		return d.sign * order
	}
	return d.sign * strings.Compare(d.digits, other.digits)
}

func (v value) decimalValue() *decimal {
	if v.literal != nil {
		return v.literal
	}
	return parseDecimal(v.number.Text('g', -1))
}
