# Field validation JSON

Each validation string encodes an object with one selector and an optional `message` (any string or null). Separate objects may repeat a selector. The tables define the closed contract this plugin checks. Contentful can store some values that have no documented meaning, including arbitrary Rich Text marks and MIME groups. This contract uses the recognized vocabulary and permits open-ended values where users define their own data. [CMA validations](https://www.contentful.com/developers/docs/references/content-management-api/content-types/#validations) · [Management SDK field types](https://github.com/contentful/contentful-management.js/blob/722a8efde640ac74571a0730e3f56e339a2d7a69/lib/entities/content-type-fields.ts#L4-L98) · [PHP SDK recorded write and read](https://github.com/contentful/contentful-management.php/blob/d507181a6d525ceebc790435753b33414ae0b8b8/tests/Recordings/e2e_content_type_full_fields.json)

Each member name must be unique within its JSON object, including inside nested arrays of objects. The plugin reports the first duplicate in a serialized validation string. This makes the authored contract unambiguous across JSON readers. [JSON object names](https://www.rfc-editor.org/rfc/rfc8259#section-4)

## Field and item contexts

On an Array, use `size` for the collection. At `items.validations`, Symbol items accept `in`, `size`, `regexp`, `prohibitRegexp` and `unique`. Link items accept the selectors for their Entry or Asset target in the table. ResourceLink items have no ordinary validation selector. Even when the item type is unknown, the item position rules out `range`, `dateRange` and all three Rich Text selectors. [Contentful Array fields](https://www.contentful.com/developers/docs/concepts/data-model/#array-fields) · [Cross-space ResourceLink Arrays](https://www.contentful.com/developers/docs/references/content-management-api/cross-space-references/#update-a-content-type-with-a-resourcelink-field)

Boolean, Location and ResourceLink fields have no ordinary validation selector. Field-level `allowed_resources` belongs to the provider schema. Inside a Rich Text resource node, Contentful spells its JSON member `allowedResources`.

| Selector | Context | Accepted argument |
| --- | --- | --- |
| `in` | Symbol, Text, Integer, Number | Nonempty array of user choices. Strings, numbers and null can coexist. |
| `size` | Symbol, Text, Object, Array, RichText | Whole, nonnegative count bounds. On Object the count applies to properties. |
| `range` | Integer, Number | Signed numeric bounds, including fractional cutoffs on Integer. |
| `dateRange` | Date | Date or timestamp strings, or numeric bounds as observed in CMA trials. Year and year-month strings are supported. Only `min` and `max` supply bounds. The portal also writes `before` and `after` placeholders. These accept strings, numbers or null. |
| `regexp`, `prohibitRegexp` | Symbol, Text | Object with a nonempty string `pattern` and optional `flags` (string or null). Flags are drawn from `imsug`, in any order. Flags may repeat. Contentful ignores `g`. Compilation and matching use Contentful's RE2JS engine at the service. The plugin checks shape and flags. |
| `unique` | Symbol, Integer, Number | Boolean. |
| `linkContentType` | Link to Entry | A user-defined ID, or a nonempty array of string IDs. |
| `linkMimetypeGroup` | Link to Asset | A MIME group or nonempty array of groups from the vocabulary below. |
| `assetFileSize` | Link to Asset | Numeric thresholds in bytes, including signed and fractional values. |
| `assetImageDimensions` | Link to Asset | Object with `width` and/or `height`, each with whole, nonnegative pixel bounds. At least one axis must constrain a dimension. The other axis may be empty or have null endpoints. |
| `enabledMarks`, `enabledNodeTypes` | RichText | Arrays of recognized names. Empty arrays are valid. |
| `nodes` | RichText | Object with the per-node forms below. An empty object is valid. |

Bounds use `min` and/or `max`. At least one endpoint must be non-null, with the exception for an unused image axis above. The rule checks the order of comparable endpoints within each bounds object. Messages, choices and content type IDs carry no spelling or existence checks. [Available validations](https://www.contentful.com/help/fields/available-validations/) · [Regex and flag semantics](https://www.contentful.com/help/fields/available-validations/regular-expression/)

Numeric bounds in a serialized validation use all digits of the authored JSON number, including its exponent. For `jsonencode`, the rule uses the numeric value Terraform evaluated.

A required field can pass these checks even when no value satisfies its validations. For example, neither Symbol choice in `["draft", "final"]` meets a separate minimum size of eight. An Integer range from 0.1 to 0.9 has ordered endpoints and contains no integer.

For `dateRange`, the plugin compares two timestamps as instants using all supplied fractional-second digits. Contentful defaults an omitted time zone to UTC. When a calendar year, month or day is involved and both endpoints omit the zone, the plugin reports a reversal only when the periods are disjoint and the minimum is later. For example, a minimum of `2024-02-29` overlaps a maximum of `2024-02`. A minimum of `2024-03-01` exceeds that maximum. The plugin defers ordering when a calendar date is paired with an explicitly zoned timestamp, or when one endpoint is numeric and the other is a string. [CMA date and time format](https://www.contentful.com/developers/docs/references/content-management-api/overview/#date-and-time-format)

The prior CMA experiments accepted scalar link filters, fractional numeric bounds on Integer, signed and fractional file-size thresholds, and an empty second dimension beside a constrained first axis. The lint contract retains those forms. The portal saved `dateRange` with null aliases beside a real endpoint and all four selectable regex flags in the order `sumi`. Representative after-save CMA readbacks are retained as test fixtures. [Portal field projections](../testdata/portal.json) · [.NET scalar and list MIME reader](https://github.com/contentful/contentful.net/blob/2ee397e208b32cb118e8027bf6162746eb702e7d/Contentful.Core/Configuration/ValidationsJsonConverter.cs#L59-L73)

Contentful’s migration schema accepts strings for `dateRange.before` and `dateRange.after` without parsing dates. The CMA trials preserved both `"before":"bad"` and `"before":123` alongside a valid `min`. The plugin checks calendar validity and ordering only on the endpoints. [Migration date-range schema](https://github.com/contentful/contentful-migration/blob/e0f2f80a1d8b0dcc6ce0730a230a096693ddf27a/src/lib/offline-api/validator/schema/field-validations-schema.ts#L15-L21)

`relationshipType: ["Composition"]` is a legacy Compose selector for Entry references. Prior trials found it in a portal-authored model when read with the `assembly-types` feature header. An ordinary CMA PUT rejected the same rule. The plugin checks validations for ordinary CMA writes and reports this selector. [Compose CLI feature header](https://www.contentful.com/developers/docs/compose/legacy/cli-tools/)

## Vocabularies

- **MIME groups** are `attachment`, `plaintext`, `image`, `audio`, `video`, `richtext`, `presentation`, `spreadsheet`, `pdfdocument`, `archive`, `code`, `markup` and `message`. The delivery reference lists the first twelve. Selecting Message in the portal produced the thirteenth. [Delivery API MIME groups](https://www.contentful.com/developers/docs/references/content-delivery-api/search-parameters/#filtering-assets-by-mime-type) · [Portal Asset item fixture](../testdata/portal.json)
- **Marks** are `bold`, `italic`, `underline`, `code`, `superscript`, `subscript` and `strikethrough`. [Rich Text marks](https://github.com/contentful/rich-text/blob/afe4b1bac51f649ba15a2bb9bf2dea8a7a54b966/packages/rich-text-types/src/marks.ts)
- **Enabled node types** include all link and embed names in the next table, `document`, `paragraph`, `text`, `heading-1` through `heading-6`, `ordered-list`, `unordered-list`, `list-item`, `hr`, `blockquote`, `table`, `table-row`, `table-cell` and `table-header-cell`. The CMA example also spells the quote node `quote`. Both forms passed the CMA trials. [Rich Text blocks](https://github.com/contentful/rich-text/blob/afe4b1bac51f649ba15a2bb9bf2dea8a7a54b966/packages/rich-text-types/src/blocks.ts) · [Rich Text configuration](https://www.contentful.com/developers/docs/tutorials/general/getting-started-with-rich-text-field-type/#customization-with-an-api-call)

## Rich Text node restrictions

| Keys under `nodes` | Value |
| --- | --- |
| `entry-hyperlink`, `embedded-entry-block`, `embedded-entry-inline` | Array of `size` and/or `linkContentType` rules |
| `asset-hyperlink`, `embedded-asset-block`, `hyperlink` | Array of `size` rules |
| `resource-hyperlink`, `embedded-resource-block`, `embedded-resource-inline` | Object with a `validations` rule array and a nonempty `allowedResources` array |

Child rules use the same single-selector and optional-message shape. CMA trials also stored extra child members and non-string messages, and accepted `linkContentType` on Asset and ordinary hyperlink nodes. The lint contract follows the documented shapes in the table. Resource-node validation lists accept `size` and `linkContentType`. The SDK declares `size` there. The independent CMA trials activated and read back both selectors for each enabled resource node with a foreign source. An enabled resource node requires its own configuration. An unknown sibling rule can defer the missing-configuration diagnosis. The portal also retained node restrictions after the corresponding formatting options were cleared. [CMA node restrictions](https://www.contentful.com/developers/docs/references/content-management-api/content-types/#rich-text-node-type-validations) · [Migration hyperlink fixture](https://github.com/contentful/contentful-migration/blob/e0f2f80a1d8b0dcc6ce0730a230a096693ddf27a/test/unit/lib/offline-api/validation/payload-validation-field-validations.spec.ts#L225-L251)

For `Contentful:Entry`, a descriptor contains `type`, a `source` and a nonempty `contentTypes` array of user-defined string IDs. Use a space CRN such as `crn:contentful:::content:spaces/otherSpace` or append `/environments/<environmentId>`. The space and environment segments follow Contentful’s resource ID syntax. Each source must be distinct within that node’s `allowedResources`. A space-only CRN and the same space with `/environments/master` identify the same source. When a Terraform set supplies the descriptors, unknown values can still make two elements equal. The rule can report a duplicate before every member is known. The number reported for a partially known set is a lower bound. When the node is explicitly enabled, its source must be in a different space from the owning Content Type, even if it names another environment. The plugin compares known space IDs and defers this check when enablement or either ID is unknown. The CMA trials accepted a stored same-space source with the node disabled. Contentful checks access to foreign sources. [Cross-space references](https://www.contentful.com/developers/docs/references/content-management-api/cross-space-references/#allowed-resources) · [CMA resource IDs](https://www.contentful.com/developers/docs/references/content-management-api/overview/#resource-ids) · [Contentful CLI guide for Rich Text sources](https://www.contentful.com/developers/docs/tutorials/cli/update-references-across-spaces/)

External descriptors contain their app-defined string `type`. Contentful checks whether the external provider is registered. [External reference tutorial](https://www.contentful.com/developers/docs/extensibility/app-framework/native-external-references-example-tutorial/#configure-your-content-model)
