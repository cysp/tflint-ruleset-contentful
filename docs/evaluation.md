# Terraform expression evaluation

## Unknown, sensitive and ephemeral values

In native Terraform syntax, `jsonencode(value)` preserves known siblings of unknown or sensitive terms. Direct local references do too, including `local.rules.body` and `local.rules[0]` through a local alias. A public validation passed through `nonsensitive(sensitive(local.rule))` retains its authored bounds when a message is unknown, including through a statically selected local or iterator. Releasing a container preserves protection on its stored members. Expanding a tuple constructor such as `jsonencode([value]...)` preserves its authored arguments. Wholly unknown, sensitive and ephemeral values are skipped. A sensitive object key makes the entire object sensitive.

In native HCL and Terraform JSON, the rule withholds findings that depend on whether `can` or `try` caught an error converting a sensitive or ephemeral input. This applies through locals, templates and collections. Independently known public terms remain eligible for checks. Explicit `nonsensitive` releases sensitivity for its result and preserves ephemeral protection.

For a conditional whose input is unknown, see [Conditional expressions](../README.md#conditional-expressions).

## Resource instances

The rule checks field and Array item validations in each known resource instance. It follows `each.key`, `each.value` and `count.index` in the effective declaration, including Terraform override files and provider arguments written inside a resource’s `_` block. For example, if `fields = local.models[count.index].fields`, only the selected models are checked. A known zero count or empty collection skips the body. An unknown instance set still permits checks on independently authored terms.

TFLint supplies evaluated instance attributes for computed expressions. For overridden resources and attributes containing sensitive or ephemeral values, the rule follows the effective authored expression. It can evaluate HCL operators, cty functions and file templates in that scope. A Terraform function unavailable in that scope can leave its result unknown. An unresolved function inside `try` or `can` does not establish that its argument failed.

If an instance-scoped condition catches an error, TFLint’s expanded resource can identify the selected arm. For example, when `try(length([file(each.value)]) == 1, false)` catches a missing file and selects an empty list, the rule skips the unreachable bounds. This check requires a fully known public result, stable guard inputs and arms that TFLint can evaluate in module scope. With an unresolved filename or a public unknown message in both arms, the rule can still report an unreachable bound.

### Differences from a Terraform plan

A managed resource attribute such as `terraform_data.example.input` can be known to Terraform during planning and unknown to TFLint. Bounds read through that attribute can go unchecked. If the attribute controls `count`, a literal mistake in the body can produce a finding even when the plan has zero instances. Share a local when both consumers need the configured value. When they need the resource’s planned value, inspect the plan. For example, `ignore_changes` can preserve an earlier input. [TFLint resource evaluation](https://github.com/terraform-linters/tflint/blob/v0.66.0/terraform/lang/eval.go#L153-L164) · [Terraform lifecycle](https://developer.hashicorp.com/terraform/language/meta-arguments/lifecycle#ignore_changes)

TFLint evaluates `timestamp()` during inspection, so a validation that depends on the current time can produce different findings across runs.

## Collection functions

### Maps, keys and source locations

In native HCL, the rule can trace a selected member through locals, indexes, comprehensions, conditionals and shallow `merge` calls. When several `merge` arguments set `validations`, the last one wins. With known `zipmap` keys, the last occurrence of a key supplies its value, including when a validation message in that value is unknown. A collection conversion or `concat` can preserve source locations when the selected elements retain their types and can be identified in the input. For example, typos in two independently authored keys used through `each.key` point to their respective keys. A collection whose membership is unknown can defer those checks. Multiple instances using the same erroneous value at the same source and path produce one finding.

An unknown public string key can still yield a definite value through `lookup(mapping, key, fallback)` or `try(mapping[key], fallback)` when every mapping member and the fallback have the same known value. For `lookup`, the key must be non-null and the map's element type determines any fallback conversion. Equal values from independently authored definitions point to the call. This also applies when one comprehension produces the same rule from different input rows.

### Lists with optional or unknown elements

In `concat(var.optional_rules, [local.required_rule])`, the required rule is present even when the length of the optional list is unknown. The ruleset can report a mistake at its source. Reversing that sequence puts the required rule first. For a list of validation strings, `flatten([[local.required_rule], var.optional_rules])` also retains the required rule. A stored list or tuple with known nested positions retains the same public validations. A sensitive nested collection protects the flattened result, and an unknown nested collection can defer flattening.

For `compact` and `distinct`, the ruleset checks mandatory validation strings when it can establish the type and protection of every possible input. For `compact([var.pick ? local.good : null, local.bad])`, an unknown message inside `local.bad = jsonencode({size={min=12,max=3}, message=var.note})` still leaves a nonempty string, so its reversed bounds can be checked. Matching initial members of two public conditional arms are also mandatory. For example, both `compact` and `distinct` retain `local.bad` from `var.pick ? [local.bad, local.good] : [local.bad]`. A public optional prefix can change which occurrence of a duplicate survives. When all occurrences refer to the same local, its definition identifies the repair. Otherwise the finding points to `distinct` and identifies the value within it. An optional sensitive member can protect the entire result and defer checks on the list.

Expanding a known list or tuple with `concat(local.parts...)` can retain a mandatory rule even when an earlier argument has unknown length. For `values({caption = jsonencode({size = {min = 8, max = 2}, message = var.note})})`, the ruleset reports the reversed bounds while the message is unknown. When the keys are known, `values` returns members in key order. If a sensitive message protects the whole encoded string, its bounds can go unchecked through `values`.

With public inputs, `coalescelist` can trace the first argument that must contain a member after any known empty lists. When one public conditional can win or fall through, the ruleset also checks a result whose members have identical values, types and positions on both routes. For `chunklist`, known chunk boundaries identify which source validations belong to the selected chunk. A conversion such as `tolist(toset([local.rule]))` can trace a single public member when its type is preserved.

Indexing and slicing can still identify a rule before the first optional segment. For example, `concat([local.rule], var.optional_rules)[0]` and `slice(concat([local.rule], var.optional_rules), 0, 1)` both select `local.rule`. At the other end, `element(concat(var.optional_rules, [local.rule]), -1)` always selects the last rule. Index `[0]` on that same sequence depends on the optional prefix.

When TFLint supplies part of a collection, the ruleset preserves its known members. With `concat`, the observed length and known values can identify where an authored operand belongs. With `reverse` and `flatten`, the same check can recover a validation inside a known field even when its encoded message is unknown. If several positions fit and every observed slot is unknown and public, a definite rule can still be reported at its source. A mixture of known and unknown slots can leave its position unresolved.

### String sets and membership

For `sort` on public strings, a mark such as `"itlaic"` can be diagnosed wherever it lands in the output. A possibly null element can defer that check. For `setunion`, `setsubtract`, and `setintersection`, the ruleset can track which public strings must survive when optional operands have known possible members. For example, `setsubtract(toset(concat(["itlaic"], var.pick ? ["bold"] : [])), ["bold"])` always contains the typo. Multiple possible members leave positions unresolved through `tolist`. An explicit `sort` can establish positions from the possible strings. A public `contains` check can resolve a required or excluded member. Comparisons against `length` can resolve when every possible cardinality gives the same answer. For example, a required member proves the set is nonempty even when another member is optional. The ruleset defers membership comparisons that would need separate readings of the clock or a randomly generated value.

## Comprehensions and splats

In a tuple comprehension over a known collection, the ruleset checks rows whose filter is known to be true. An optional prefix can leave a later rule's output index unknown. When a concatenation or sorted string-set expression has a finite set of public possible IDs, a tuple comprehension can also map its required IDs to validations. For example, `[for id in concat(var.pick ? ["HELP"] : [], ["SITE"]) : local.rules_by_id[id]]` checks the rule for `SITE` when both keys exist. Each `concat` applies its list element conversion before an outer tuple receives its members. An optional ID that could make the lookup fail defers this check.

A splat such as `[for r in local.rows : r if r.keep][*].rule` retains required rows when each possible row supports the attribute traversal. A whole-row sensitivity mark on a possible row can defer the splat because the ruleset withholds that row’s shape. A grouped comprehension can preserve them in a selected group and through `flatten(values(local.grouped))` when its possible values are leaves and its keys are known. If several public unknown slots in a group could hold a required row, a whole-group check can report the row without assigning it an output index. When an iterator selects a stored validation string or a collection of them, the ruleset skips each wholly sensitive or ephemeral string and can still check its public siblings.

### Boolean results

For `anytrue` and `alltrue` over a finite public comprehension, the ruleset checks every possible row and its conversion to a Boolean. When a row depends on one unresolved public Boolean, the ruleset can check each binding, including through local aliases. For an enclosing iterator or resource instance, it checks that the selected key or index exists and the referenced value agrees across possible inputs. Other instances can vary. It defers if an operand could conceal a failed conversion or the host must evaluate a row function. A required true row proves `anytrue`. If every possible row is true, even an empty result satisfies `alltrue`.

## Terraform JSON templates

Terraform JSON interpolation-only templates use the same field and item checks. For example, `${jsonencode({enabledMarks = [var.mark, "itlaic"]})}` reports the literal typo even if `var.mark` is unknown. A finding inside an escaped template points to its JSON string. When the output index is known, the message includes the path to the error. After an optional prefix, the message gives the line and column in the decoded template and, when needed, the path within the value produced by that expression.

For partial template evaluation the SDK cannot separately evaluate a variable reference inside that string. A CLI or module input that only occurs there can remain unknown. An unbound public root input can leave the prefix length unknown while still allowing checks on definite siblings. An unobserved child-module input can carry protection from its caller and defer those checks.

## Module calls

When linting a module call, TFLint reports findings it can trace to a caller input. If a child combines validation lists with a native expression such as `concat(var.base, var.extra)`, the finding points to the argument that supplied the validation. Inside a native comprehension, a computed validation can point back to a caller argument through a direct local alias. If several inputs supply the computation, TFLint can report the finding on each of them. An opaque local expression can leave the caller location unresolved. To check the child’s own definitions, lint it as a root with representative inputs. For a child at `modules/model`, run the following from the parent directory. [TFLint module call caveats](https://github.com/terraform-linters/tflint/blob/v0.66.0/docs/user-guide/calling-modules.md#caveats)

```sh
tflint --chdir=modules/model --config="$PWD/.tflint.hcl" --var-file=example.tfvars
```
