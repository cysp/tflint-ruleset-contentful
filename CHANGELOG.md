# Changelog

## [0.2.1](https://github.com/cysp/tflint-ruleset-contentful/compare/v0.2.0...v0.2.1) (2026-12-03)


### Features

* evaluate Contentful validations per resource instance ([3b0e28e](https://github.com/cysp/tflint-ruleset-contentful/commit/3b0e28e47fe5984cf004bd0ab7fcdb9ef60aa529))
* preserve sources and sensitivity across collection conversions ([f9b7243](https://github.com/cysp/tflint-ruleset-contentful/commit/f9b7243790faaf24540fabf1e6a85ad0623461ad))
* project comprehensions while preserving host-evaluated values ([f572d50](https://github.com/cysp/tflint-ruleset-contentful/commit/f572d50713a69a2e02430f0f9b3c991cc797aebc))
* retain known validations in Terraform JSON templates ([b4449f1](https://github.com/cysp/tflint-ruleset-contentful/commit/b4449f18d4017e79385ffb6b22ea2c9b1d400eb4))
* trace authored HCL values through locals, indexes, constructors, and native calls ([6e627c3](https://github.com/cysp/tflint-ruleset-contentful/commit/6e627c39d29aec305b258a8a4354ba583c53795a))


### Bug fixes

* attribute computed child-module findings to contributing caller arguments ([6ee1f1d](https://github.com/cysp/tflint-ruleset-contentful/commit/6ee1f1d9f7622e78d8be3b6ce22fb2c7323bdce3))
* resolve effective resource arguments across Terraform overrides ([cc69fb9](https://github.com/cysp/tflint-ruleset-contentful/commit/cc69fb9fc9612e958f27cad0b8230116c0189160))


### Performance

* index native tuple constructors directly ([39f84eb](https://github.com/cysp/tflint-ruleset-contentful/commit/39f84eb0876c9d285f8a83a601027e4f8cda8cbd))

## [0.2.0](https://github.com/cysp/tflint-ruleset-contentful/compare/v0.1.0...v0.2.0) (2026-12-02)


### ⚠ BREAKING CHANGES

* The enabled-by-default rule can now report findings and exit 2 in roots whose selected cysp/contentful version was previously skipped.

### Features

* lint Contentful validations regardless of provider version ([a6f996a](https://github.com/cysp/tflint-ruleset-contentful/commit/a6f996adbe515357dcd3ea6840177827e89460be))
* support TFLint 0.62 and later ([7019580](https://github.com/cysp/tflint-ruleset-contentful/commit/7019580b10046d6aec0fa01fe342f9fe7d5c043e))

## 0.1.0 (2026-12-02)


### Features

* lint Contentful field and item validations for provider v0.3.1 ([51d59b6](https://github.com/cysp/tflint-ruleset-contentful/commit/51d59b68df7851a49170491b64e58ca7d8441df9))


### Documentation

* define the Contentful field validation contract ([ed53019](https://github.com/cysp/tflint-ruleset-contentful/commit/ed53019a2b88965d795b20b91e896a37cf6c7364))


### Build

* package licensed ruleset binaries for the official TFLint targets ([6e94b40](https://github.com/cysp/tflint-ruleset-contentful/commit/6e94b4012580716b189668b9213c32297b7fd44e))


### Continuous integration

* verify the ruleset and publish reviewed releases ([23db5f8](https://github.com/cysp/tflint-ruleset-contentful/commit/23db5f840dd5f3c6b8b68f23d6d4e0d8bbbcef69))


### Tests

* exercise the ruleset through Terraform and TFLint ([6ff73fd](https://github.com/cysp/tflint-ruleset-contentful/commit/6ff73fdc86f83308b9006e4e2960b6d00558dda9))


### Maintenance

* create repository ([d7de6d8](https://github.com/cysp/tflint-ruleset-contentful/commit/d7de6d815df69d0fe6cbbb3429b77f828b1759c2))
