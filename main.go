package main

import (
	"github.com/terraform-linters/tflint-plugin-sdk/plugin"
	"github.com/terraform-linters/tflint-plugin-sdk/tflint"
)

var version = "dev"

func main() {
	s := &tflint.BuiltinRuleSet{
		Name: "contentful", Version: version, Constraint: ">= 0.66.0",
		Rules: []tflint.Rule{&validationRule{}},
	}
	plugin.Serve(&plugin.ServeOpts{RuleSet: s})
}
