#!/usr/bin/env bash
set -euo pipefail

version=${1:?expected plugin version}
workdir=$(mktemp -d)
trap 'rm -rf "$workdir"' EXIT
cd "$workdir"
export TFLINT_PLUGIN_DIR="$PWD/plugins"
cat > .tflint.hcl <<HCL
plugin "contentful" {
  enabled   = true
  source    = "github.com/cysp/tflint-ruleset-contentful"
  version   = "$version"
  signature = "attestation"
}
HCL
tflint --init
TFLINT_DISABLE_VERSION_CHECK=1 tflint --version --format=json |
  jq -e --arg version "$version" 'any(.plugins[]?; .name == "ruleset.contentful" and .version == $version)'
