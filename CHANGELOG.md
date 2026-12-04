# Changelog

## [0.2.9](https://github.com/cysp/tflint-ruleset-contentful/compare/v0.2.8...v0.2.9) (2026-12-04)


### Bug fixes

* honor the observed arm of a scoped conditional ([31815e9](https://github.com/cysp/tflint-ruleset-contentful/commit/31815e9c3c87bf9b532194c5d42bd895c6c034fe))

## [0.2.8](https://github.com/cysp/tflint-ruleset-contentful/compare/v0.2.7...v0.2.8) (2026-12-04)


### Bug fixes

* agree on selector applicability across field contexts ([996f9ac](https://github.com/cysp/tflint-ruleset-contentful/commit/996f9acde84d5a6f615b9581c4b8d7a958be3b4d))
* evaluate Boolean folds over finite public collections ([b5e246d](https://github.com/cysp/tflint-ruleset-contentful/commit/b5e246dac3efe5860b4feb2cf6e20ef2fe58c77f))
* respect decisive public operands in logical expressions ([acf5d0e](https://github.com/cysp/tflint-ruleset-contentful/commit/acf5d0eacd1344a91caf9f04c2dca318cec9541c))
* verify enclosing bindings before using finite row evidence ([71e2620](https://github.com/cysp/tflint-ruleset-contentful/commit/71e2620ec3ded66c7bb0ae7397e751e317c1286f))
* verify row and member decisions against public input completions ([f51544e](https://github.com/cysp/tflint-ruleset-contentful/commit/f51544eaead7da7dd157818465e3639157a317db))


### Tests

* exercise discarded operand type and protection directly ([017f2ab](https://github.com/cysp/tflint-ruleset-contentful/commit/017f2abbe2e3eb6d98f52854b35157e788a55e83))

## [0.2.7](https://github.com/cysp/tflint-ruleset-contentful/compare/v0.2.6...v0.2.7) (2026-12-04)


### Bug fixes

* evaluate predicates from finite set membership and cardinality ([841e58e](https://github.com/cysp/tflint-ruleset-contentful/commit/841e58eeec4b974adb2c84d9abc97cc158aaaae6))
* map mandatory members of partially known sequences ([98ccaaf](https://github.com/cysp/tflint-ruleset-contentful/commit/98ccaafe7c447460123702620e14c65449f3973d))
* retain nested tuple shape when mapping concat members ([7be3bc3](https://github.com/cysp/tflint-ruleset-contentful/commit/7be3bc35f5cb2cb4c36e93205375eb6dc042d231))
* reuse membership proofs for expanded set operations ([51bc591](https://github.com/cysp/tflint-ruleset-contentful/commit/51bc5918c31aefa37e1246122735a89ab4daea55))
* reuse static object member indexes across released rows ([6091731](https://github.com/cysp/tflint-ruleset-contentful/commit/6091731d89a9e39cd42b6c125b20b975c55e1080))
* trace public validation sources through a sensitivity round trip ([66b41e0](https://github.com/cysp/tflint-ruleset-contentful/commit/66b41e0523b090a89f26cb709eef01366640f5e2))
* trace validation leaves in stored nested sequences ([de89c37](https://github.com/cysp/tflint-ruleset-contentful/commit/de89c370b7b7c424d01a4d3e67c8bc2758bc8d51))


### Performance

* reuse projections for nested sequence indexes ([3eed327](https://github.com/cysp/tflint-ruleset-contentful/commit/3eed327e4e51e4768f3ea626d3073ad45ca45363))


### Tests

* check the shared module set cache after integration ([cfe9e8f](https://github.com/cysp/tflint-ruleset-contentful/commit/cfe9e8fe95a2abb70e4009611c8d9fec78fc7b81))


### Refactoring

* share finite set sources across collection conversions ([5ee6d79](https://github.com/cysp/tflint-ruleset-contentful/commit/5ee6d7964cc76890c6b48ff260c3a7bae40ad025))

## [0.2.6](https://github.com/cysp/tflint-ruleset-contentful/compare/v0.2.5...v0.2.6) (2026-12-04)


### Bug fixes

* evaluate string prefixes in Terraform iteration scope ([e35278a](https://github.com/cysp/tflint-ruleset-contentful/commit/e35278ab23406e23c38e0152bf41206dc91a7a46))
* preserve protection on iterated validation strings ([36b9686](https://github.com/cysp/tflint-ruleset-contentful/commit/36b968622b493ab8a259739546d98045ae63316a))
* preserve public collection operands through host functions ([b8e772b](https://github.com/cysp/tflint-ruleset-contentful/commit/b8e772b0090543f719bb919572a5c99283d557f6))
* retain guaranteed members of public string set operations ([da1eeda](https://github.com/cysp/tflint-ruleset-contentful/commit/da1eeda0460cb99523ecab9e5b4d7968d1328546))

## [0.2.5](https://github.com/cysp/tflint-ruleset-contentful/compare/v0.2.4...v0.2.5) (2026-12-04)


### Bug fixes

* attribute compact validation placements to each consumer ([948e3d2](https://github.com/cysp/tflint-ruleset-contentful/commit/948e3d2639e2dc26529d92c6ce4b5b60df6db421))
* compare serialized numeric bounds at their authored precision ([187172a](https://github.com/cysp/tflint-ruleset-contentful/commit/187172a412b6b3c922567d3bfafb69e483aec563))
* preserve exact member names in serialized JSON pointers ([2bfde14](https://github.com/cysp/tflint-ruleset-contentful/commit/2bfde1444fd6593cf7a00f078370011b52d60b08))
* report scoped validation placement at each field use ([6f93592](https://github.com/cysp/tflint-ruleset-contentful/commit/6f93592ff63a7b550bb4c0fb78c6d9d1eaf71ff9))
* retain host group results and flattened validation placements ([4dae764](https://github.com/cysp/tflint-ruleset-contentful/commit/4dae76473f0dc3bced4000a9e58ef0bac1e52c71))
* retain nonempty validation strings through compact ([524d0b8](https://github.com/cysp/tflint-ruleset-contentful/commit/524d0b83d04f2e313d5f5d1ebdae8b189a5b2710))
* retain required group rows between optional slots ([669047a](https://github.com/cysp/tflint-ruleset-contentful/commit/669047a01ae60b5097c2d9a7b9fd001edf7e08a2))
* retain required validation rows through splats and grouped comprehensions ([f056ad9](https://github.com/cysp/tflint-ruleset-contentful/commit/f056ad92fdba9217551e2fcf95654e6de0bf5dd4))
* trace shared fallback results to their proven sources ([65947a6](https://github.com/cysp/tflint-ruleset-contentful/commit/65947a6853f052445c4037f09d60f26ff4db1dda))
* trace zipmap winners through aliased and expanded operands ([edb55c1](https://github.com/cysp/tflint-ruleset-contentful/commit/edb55c1e17f8fa1689b49568d253da4388e35379))

## [0.2.4](https://github.com/cysp/tflint-ruleset-contentful/compare/v0.2.3...v0.2.4) (2026-12-04)


### Bug fixes

* follow released container sources through local aliases ([f9ee315](https://github.com/cysp/tflint-ruleset-contentful/commit/f9ee315cc174caf4256e9b66a9211d216bc28f3a))
* honor explicit sensitivity releases in collection sources ([0bb1733](https://github.com/cysp/tflint-ruleset-contentful/commit/0bb17332ea744b32df11802ac8747e1bdbad8478))
* retain the single unchanged member of a set conversion ([ff0ff98](https://github.com/cysp/tflint-ruleset-contentful/commit/ff0ff98be4d6af69a17a88a7238370b275762a9f))
* trace the first guaranteed nonempty coalescelist argument ([c3b5f7f](https://github.com/cysp/tflint-ruleset-contentful/commit/c3b5f7fe267266b8128cda2dd470a2bce9714eca))
* trace validation sources through known chunklist boundaries ([e55880d](https://github.com/cysp/tflint-ruleset-contentful/commit/e55880db5fe8cdb4e2510aa17e32bd0ae76e3e51))


### Documentation

* describe validation coverage through collection operations ([04fd51c](https://github.com/cysp/tflint-ruleset-contentful/commit/04fd51cd7bb38e8f2b4369a08dad54052097ef5a))

## [0.2.3](https://github.com/cysp/tflint-ruleset-contentful/compare/v0.2.2...v0.2.3) (2026-12-04)


### Bug fixes

* compare dateRange timestamps at their authored precision ([f711746](https://github.com/cysp/tflint-ruleset-contentful/commit/f711746e7ef663fc2e3a365633dfe18e5b371fbe))
* distinguish contextual findings at expanded argument uses ([bd9d8d0](https://github.com/cysp/tflint-ruleset-contentful/commit/bd9d8d019dd1b756dde8acf6c0ea221779399d1b))
* distinguish independent uses of instance-supplied values ([40051ae](https://github.com/cysp/tflint-ruleset-contentful/commit/40051ae8efb1f7582a188d69158dd125c7f41eba))
* preserve known validation operands in expanded concat calls ([88acdef](https://github.com/cysp/tflint-ruleset-contentful/commit/88acdeffbaf5aa4df80bbf01f6bf133b61791530))
* preserve public siblings and protection through partial sort results ([8081a78](https://github.com/cysp/tflint-ruleset-contentful/commit/8081a784c54a082b8f2598ef3b38b08bda2033d3))
* prove public conditional outcomes in resource instance scope ([5ac8d7b](https://github.com/cysp/tflint-ruleset-contentful/commit/5ac8d7b2501840168b8e55e2f265ee73444371f1))
* retain mandatory strings through partial sort results ([47f9e19](https://github.com/cysp/tflint-ruleset-contentful/commit/47f9e19804581e7ebf84d129e928f352ab076ad5))
* trace public instance members beside protected siblings ([0502c9a](https://github.com/cysp/tflint-ruleset-contentful/commit/0502c9ac49edc2d1e74c051d3459ad5672ac6ede))
* trace validation strings through values in key order ([e896ce7](https://github.com/cysp/tflint-ruleset-contentful/commit/e896ce7e36b6cbc74ee889b37d2dc4da02573398))


### Documentation

* explain when partial collection and instance inputs can be checked ([9532a1c](https://github.com/cysp/tflint-ruleset-contentful/commit/9532a1c6176e3963cd47623d12b20a67543ab015))

## [0.2.2](https://github.com/cysp/tflint-ruleset-contentful/compare/v0.2.1...v0.2.2) (2026-12-04)


### Features

* report validation errors shared by public conditional outcomes ([c452006](https://github.com/cysp/tflint-ruleset-contentful/commit/c4520061421d7b5971ea9e5a0c998df35a5f2a6b))
* retain mandatory public strings through compact and distinct ([5aa4340](https://github.com/cysp/tflint-ruleset-contentful/commit/5aa4340769a276ad6637298cf7113aa2767b24f8))


### Bug fixes

* compare resource sources with the converted space ID ([4c54b55](https://github.com/cysp/tflint-ruleset-contentful/commit/4c54b550690b7b9733d0698b8fd1c1c0dec1ceb3))
* distinguish authored validation errors in Terraform JSON ([4e289f5](https://github.com/cysp/tflint-ruleset-contentful/commit/4e289f5719336a7f36c952fd41f6384a14d0d807))
* distinguish contextual findings at a shared sequence use ([57305ba](https://github.com/cysp/tflint-ruleset-contentful/commit/57305ba44a60a03ada7ca601374fbcf79dc09619))
* include the updated oklog/run attribution in release archives ([3a3e555](https://github.com/cysp/tflint-ruleset-contentful/commit/3a3e55561032de44ffa91b680165bd8b4b9e8ca9))
* reconcile authored validations with partially known host collections ([4e8a2c0](https://github.com/cysp/tflint-ruleset-contentful/commit/4e8a2c057602264f6f9a3d508dcd6a7649089afd))
* reconcile partial concat results with observed sequence lengths ([07340b0](https://github.com/cysp/tflint-ruleset-contentful/commit/07340b0fdd42edecf892f8dd85e6561f2b6273eb))
* resolve fixed positions in partially known sequences ([70cc06d](https://github.com/cysp/tflint-ruleset-contentful/commit/70cc06d2b0d73ec2ae4ba38b4e55b3ab68dade7f))
* retain definite members of partially known sequences ([17058f2](https://github.com/cysp/tflint-ruleset-contentful/commit/17058f28bd81c9aa2a266c3d3ea630a0150a9c7c))
* trace definite validations through reverse and flatten ([41b4034](https://github.com/cysp/tflint-ruleset-contentful/commit/41b4034bcd01066ee9fd2631dffbc95f2278b7fe))
* withhold validation decisions derived from protected inputs ([9d827ae](https://github.com/cysp/tflint-ruleset-contentful/commit/9d827ae3c3397bc25ca20ef5e5731cf34a6eeb72))


### Documentation

* clarify field validation feasibility limits ([0447023](https://github.com/cysp/tflint-ruleset-contentful/commit/04470238f65990b78eb14a3f5e69cebbc891a482))


### Build

* **deps:** bump github.com/agext/levenshtein from 1.2.1 to 1.2.3 ([0a4c02d](https://github.com/cysp/tflint-ruleset-contentful/commit/0a4c02df5bc2d42c1d368e998d52fdc63a4028c0))
* **deps:** bump github.com/fatih/color from 1.13.0 to 1.19.0 ([f8c323f](https://github.com/cysp/tflint-ruleset-contentful/commit/f8c323fb384c417f64afe6acfca70c26e6675b8f))
* **deps:** bump github.com/oklog/run from 1.1.0 to 1.2.0 ([f9e0ff9](https://github.com/cysp/tflint-ruleset-contentful/commit/f9e0ff9210e49c19808b3c9dba9bdde34b6ae6bd))
* **deps:** bump golang.org/x/mod from 0.41.0 to 0.43.0 ([0f0e68b](https://github.com/cysp/tflint-ruleset-contentful/commit/0f0e68b23a0ff8fce3842ef18e42f687135024ee))
* **deps:** bump golang.org/x/sys from 0.48.0 to 0.50.0 ([3e2c52f](https://github.com/cysp/tflint-ruleset-contentful/commit/3e2c52fc87646750d9a3894172e5ecfe5e20edf3))
* update the documented plugin version in release PRs ([8b65b62](https://github.com/cysp/tflint-ruleset-contentful/commit/8b65b6223b8399a732e8ad3ef09a1739707d0e3d))


### Continuous integration

* install GoReleaser once and drop unused coverage ([064e4bb](https://github.com/cysp/tflint-ruleset-contentful/commit/064e4bb8350ae7badb00170d8d8ebe16f823b46a))
* reuse build caches for release and race checks ([028bee5](https://github.com/cysp/tflint-ruleset-contentful/commit/028bee5a274ff37a18ea6db7d65377b14b451a34))


### Tests

* distinguish managed resource inputs from shared locals ([32d9ae4](https://github.com/cysp/tflint-ruleset-contentful/commit/32d9ae4f687838c8893bc71591393336e922df18))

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
