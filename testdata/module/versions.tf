terraform {
  required_providers {
    cms = {
      source  = "cysp/contentful"
      version = "= 0.3.1"
    }
  }
}

provider "cms" {
  alias = "editor"
}
