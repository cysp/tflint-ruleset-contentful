# TFLint ruleset for Contentful

Find mistakes in Content Type field and Array item validations before Terraform writes a model to Contentful. For example, `terraform validate` accepts `jsonencode({ enabledMarks = ["itlaic"] })` as a string. The `contentful_content_type_field_validation` rule points to the misspelling and suggests `italic`. [Validation contract](docs/validations.md)

## Use

The ruleset requires **TFLint 0.62.0 or later**. Version 0.62.0 introduced enforcement of `signature = "attestation"` during plugin installation. To match your project's Terraform language semantics, use TFLint 0.65 for Terraform 1.16 and TFLint 0.66 for Terraform 1.17. Evaluated provider sources such as `source = var.provider_source` require TFLint 0.66 or later with the default Terraform rules enabled. [TFLint signature modes](https://github.com/terraform-linters/tflint/pull/2483) · [Terraform 1.16 support](https://github.com/terraform-linters/tflint/blob/v0.65.0/docs/user-guide/compatibility.md) · [Terraform 1.17 support](https://github.com/terraform-linters/tflint/pull/2687)

The rule checks authored `fields[*].validations` and `fields[*].items.validations` on `contentful_content_type` resources bound to `cysp/contentful`, regardless of provider version. With the plugin and referenced modules available locally, TFLint can lint offline without Terraform CLI, a dependency lock file, an installed provider or Contentful credentials.

To install the ruleset, add the following to `.tflint.hcl`, then run `tflint --init` and `tflint`.

```hcl
plugin "contentful" {
  enabled   = true
  source    = "github.com/cysp/tflint-ruleset-contentful"
  version   = "0.2.9" # x-release-please-version
  signature = "attestation"
}
```

Release archives cover macOS on amd64 and arm64, Linux on 386, amd64, arm and arm64, and Windows on 386 and amd64. These are the [official TFLint 0.66 targets](https://github.com/terraform-linters/tflint/blob/v0.66.0/.goreleaser.yml).

The rule is enabled by default. Use `tflint --only=contentful_content_type_field_validation` to run it alone. The resource's effective provider binding determines whether it is checked, including aliases, evaluated provider sources and per-provider replacements in Terraform override files.

If a constant input such as `var.provider_source` selects the provider source, give TFLint the value you used for that root. For example, set `TF_VAR_provider_source=cysp/contentful` or pass the variable file to TFLint.

Put one JSON string in each validation list element. On an Array of Asset links, `size` limits the number of links and the item validation restricts their targets.

```hcl
validations = [jsonencode({ size = { max = 5 } })]
items = {
  type        = "Link"
  link_type   = "Asset"
  validations = [jsonencode({ linkMimetypeGroup = ["image", "message"] })]
}
```

### Reading a finding

For direct local references in native Terraform syntax, a typo in a shared value points to its definition once. If a shared rule works for an Entry link and fails for two independently authored Asset links, each incompatible use gets a finding. For a serialized string or a computed collection, the range covers the supplying expression. A path such as `/enabledMarks/1` identifies the value inside it. Tools can rely on the rule ID, severity, location and reported mistake. The English wording can change.

### Conditional expressions

When a public root input selects between two known values, the ruleset can report a mistake shared by both. For example, `jsonencode(var.pick ? {size={min=9,max=2}} : {size={min=8,max=1}})` points to the conditional and identifies `/size/max`. A selector is misplaced when every possible field or Array item context rejects it. For example, both `Integer` and `Number` reject `regexp`. Terraform's type conversions apply before the comparison. If one choice is valid, binding the input can reveal which choice applies. The comparison covers public root inputs, local aliases and operators on those inputs. In a known resource instance, the arms can also use `each.value`, `each.key` or `count.index` when the repetition expression has public inputs. In a `for_each` object with static keys, a public member such as `each.value.cap` can participate even if a sibling is sensitive. A computed key that could select a protected value defers the comparison. Within one validation the ruleset compares up to five unresolved conditionals together. It considers separately authored conditionals independently, even when they use the same unresolved input.

For the behavior of unknown or protected values, collection functions, resource instances and module inputs, see [Terraform expression evaluation](docs/evaluation.md).

## Development

Use the Go version in `go.mod`, the official golangci-lint binary pinned in `.golangci-lint-version`, and the tools in `.tool-versions`. Run the executable tests with Terraform and TFLint on PATH:

```sh
go test -race -shuffle=on ./...
go test -tags=integration -run '^TestTFLint$' -count=1 .
```

The executable suite installs the locked `cysp/contentful` 0.3.1 release in a temporary Terraform root, checks both validation paths against `terraform providers schema -json`, and runs the plugin through TFLint. Set `PROVIDER_SCHEMA_PLUGIN` to a built `tflint-ruleset-provider-schema` executable to include the two-plugin test. [Released provider schema](https://github.com/cysp/terraform-provider-contentful/blob/ae092da4042ccd0291562135467ef8f875f973fd/docs/resources/content_type.md#schema)

Run `golangci-lint run` and `golangci-lint fmt --diff` for static analysis and formatting.

To try an unreleased checkout in another root, build with `go build -o /path/to/plugins/tflint-ruleset-contentful .`. Enable `plugin "contentful" { enabled = true }` in that root’s `.tflint.hcl` and run `TFLINT_PLUGIN_DIR=/path/to/plugins tflint`.

CI runs the executable suite on the latest patches of Terraform 1.14, 1.16 and 1.17, paired respectively with TFLint 0.62.0, 0.65.0 and the development pin in `.tool-versions`. The Terraform 1.17 job also exercises evaluated provider sources.

Run `goreleaser release --snapshot --clean` followed by `bash scripts/verify-release.sh` to check the release archives and load the host binary with TFLint. For release PRs, publication and recovery, see [Releasing the ruleset](docs/releasing.md).
