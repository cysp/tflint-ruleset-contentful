//go:build integration

package main

import (
	"path/filepath"
	"testing"
)

func testSensitiveObjectKeys(t *testing.T) {
	root := fixture(t)
	main := filepath.Join(root, "main.tf")
	base := readFile(t, main) + `
locals {
  private_first = { (var.secret) = null, bad = jsonencode({ enabledMarks = ["redacted-control-first"] }) }
  private_last  = { bad = jsonencode({ enabledMarks = ["redacted-control-last"] }), (var.secret) = null }
  alias         = local.private_first
}
`
	// A sensitive key marks the entire object, including every selected member.
	// A sensitive value leaves its siblings available for inspection.
	source := replaceOnce(t, base, "validations = local.rules", `validations = [
      local.alias.bad,
      local.private_last.bad,
      jsonencode({ (var.secret) = null, enabledMarks = ["redacted-control-direct-first"] }),
      jsonencode({ redacted-control-direct-last = true, (var.secret) = null }),
      jsonencode({ (var.key) = null, enabledMarks = [var.secret, "itlaic"] }),
    ]`)
	writeFile(t, main, source)
	command(t, root, 0, "terraform", "validate")
	lintSpans(t, root, "main.tf", source, map[string]string{
		`unknown enabledMarks value "itlaic"; did you mean "italic"?`: `"itlaic"`,
	})
	writeFile(t, main, replaceOnce(t, source, `"itlaic"`, `"italic"`))
	lint(t, root)
}
