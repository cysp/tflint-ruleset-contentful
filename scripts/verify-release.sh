#!/usr/bin/env bash
set -euo pipefail

cd dist
project=tflint-ruleset-contentful
targets=(darwin_{amd64,arm64} linux_{386,amd64,arm,arm64} windows_{386,amd64})
export LC_ALL=C
workdir=$(mktemp -d)
trap 'rm -rf "$workdir"' EXIT
version=$(jq -er .version metadata.json)
source=github.com/cysp/tflint-ruleset-contentful
install_dir="$workdir/plugins/$source/$version"
mkdir -p "$install_dir"
host="$(go env GOHOSTOS)_$(go env GOHOSTARCH)"

# TFLint selects the zip by host and looks for the ruleset at its root.
shasum -a 256 --check --strict checksums.txt
for target in "${targets[@]}"; do
  archive="${project}_$target.zip"
  diff -u <(echo "$archive") <(awk -v name="$archive" '$2 == name {print $2}' checksums.txt)
  for notice in LICENSE LICENSE-THIRD-PARTY.txt; do
    unzip -p "$archive" "$notice" | cmp - "../$notice"
  done
  binary=$project
  if [[ "$target" == windows_* ]]; then
    binary+=.exe
  fi
  diff -u <(echo "$binary") <(unzip -Z1 "$archive" "$binary")
  unzip -opq "$archive" "$binary" > "$workdir/binary"
  platform=$(go version -m -json "$workdir/binary" | jq -er '.Settings | from_entries | "\(.GOOS)_\(.GOARCH)"')
  test "$target" = "$platform"
  if [[ "$target" == "$host" ]]; then
    install -m 755 "$workdir/binary" "$install_dir/$binary"
  fi
done

# Exercise the same source/version lookup used after tflint --init.
cat > "$workdir/.tflint.hcl" <<HCL
plugin "contentful" {
  enabled   = true
  source    = "$source"
  version   = "$version"
  signature = "attestation"
}
HCL
TFLINT_DISABLE_VERSION_CHECK=1 TFLINT_PLUGIN_DIR="$workdir/plugins" tflint --chdir="$workdir" --version --format=json |
  jq -e --arg version "$version" 'any(.plugins[]?; .name == "ruleset.contentful" and .version == $version)'
