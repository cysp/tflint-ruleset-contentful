package main

import (
	"github.com/terraform-linters/tflint-plugin-sdk/hclext"
	"github.com/terraform-linters/tflint-plugin-sdk/plugin"
	"github.com/terraform-linters/tflint-plugin-sdk/tflint"
)

var version = "dev"

type ruleset struct {
	tflint.BuiltinRuleSet
	validations validationRule
}

// TFLint applies configuration before checking the modules in a lint run.
// The language server repeats that lifecycle when an edited root changes.
func (s *ruleset) ApplyConfig(*hclext.BodyContent) error {
	s.validations = validationRule{}
	return nil
}

func main() {
	s := &ruleset{
		Name: "contentful", Version: version, Constraint: ">= 0.66.0",
	}
	s.Rules = []tflint.Rule{&s.validations}
	plugin.Serve(&plugin.ServeOpts{RuleSet: s})
}
