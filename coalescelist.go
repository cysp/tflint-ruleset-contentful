package main

import (
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// coalescelist returns the selected argument unchanged. Even an argument
// after the winner must be a sequence and can protect the entire result.
func (a *expressionReader) readCoalescelist(call *hclsyntax.FunctionCallExpr, p position, bound boundValue) (value, bool) {
	host := a.effective(call, bound)
	at := origin{Range: call.Range()}
	if host.IsMarked() {
		return fromValue(host, at, p), true
	}
	args := make([]cty.Value, len(call.Args))
	partial := false
	for i, expr := range call.Args {
		v := a.evaluate(expr)
		if v.ContainsMarked() {
			return value{at: at, marked: true}, true
		}
		args[i] = v
		partial = partial || !v.IsWhollyKnown()
	}
	if !partial {
		return value{}, false
	}
	locals := map[string]bool{}
	for i, expr := range call.Args {
		// A closed, fully evaluated argument already has its final marks,
		// including the effect of an explicit nonsensitive call.
		if args[i].IsWhollyKnown() && len(expr.Variables()) == 0 {
			continue
		}
		if !a.publicSources(expr, a.scope, locals, true) {
			return value{at: at, marked: true}, true
		}
	}
	if host.IsWhollyKnown() {
		return value{}, false
	}
	var winner value
	for i, arg := range args {
		ty := arg.Type()
		sequence := ty.IsListType() || ty.IsTupleType()
		if !sequence && (ty != cty.DynamicPseudoType || arg.IsNull() || winner.kind != "") {
			return value{}, false
		}
		if winner.kind != "" {
			continue
		}
		if arg.IsNull() || arg.IsKnown() && arg.LengthInt() == 0 {
			continue
		}
		input := a.read(call.Args[i], p)
		if input.marked {
			return value{at: at, marked: true}, true
		}
		if input.kind != "array" || input.set || len(input.elements) == 0 {
			// An earlier sequence of unknown length can win or fall through.
			return value{}, false
		}
		winner = input
	}
	return winner, winner.kind != ""
}
