variable "mark" {
  type = string
}

variable "key" {
  type = string
}

variable "secret" {
  type      = string
  sensitive = true
  default   = "redacted-control"
}

variable "serialized" {
  type = string
}

locals {
  formatting = {
    enabledMarks = ["italic", var.mark, "bold", var.secret]
  }
  encoded = { body = jsonencode(local.formatting) }
  rules = [
    local.encoded.body,
    jsonencode([{ enabledMarks = ["underline"] }]...),
    var.serialized,
    jsonencode({ (var.key) = true, enabledNodeTypes = ["table"] }),
    sensitive(jsonencode({ private_selector = true })),
  ]
  rich_field = {
    id          = "body"
    name        = "Body"
    type        = "RichText"
    localized   = false
    required    = false
    validations = local.rules
  }
}

resource "contentful_content_type" "article" {
  provider        = cms.editor
  content_type_id = "article"
  space_id        = "example"
  environment_id  = "master"
  name            = "Article"
  description     = "Lint fixture"
  display_field   = "title"
  fields = [
    {
      id          = "title"
      name        = "Title"
      type        = "Symbol"
      localized   = false
      required    = true
      validations = [jsonencode({ regexp = { pattern = "^abc$", flags = "sumi" } })]
    },
    local.rich_field,
    {
      id          = "media"
      name        = "Media"
      type        = "Array"
      required    = false
      localized   = false
      validations = [jsonencode({ size = { min = 1 } })]
      items = {
        type        = "Link"
        link_type   = "Asset"
        validations = ["{\"linkMimetypeGroup\":[\"message\"]}"]
      }
    }
  ]
}
