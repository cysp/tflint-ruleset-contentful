#!/usr/bin/env bash
set -euo pipefail

cd dist
project=tflint-ruleset-contentful
archives=(
  "${project}"_darwin_{amd64,arm64}.zip
  "${project}"_linux_{386,amd64,arm,arm64}.zip
  "${project}"_windows_{386,amd64}.zip
)
export LC_ALL=C
workdir=$(mktemp -d)
trap 'rm -rf "$workdir"' EXIT
version=$(jq -er .version metadata.json)
source=github.com/cysp/tflint-ruleset-contentful
install_dir="$workdir/plugins/$source/$version"
mkdir -p "$install_dir"
host="$(go env GOHOSTOS)_$(go env GOHOSTARCH)"

# TFLint selects the zip by host and looks for the ruleset at its root.
diff -u <(printf '%s\n' "${archives[@]}") <(printf '%s\n' *.zip)
shasum -a 256 "${archives[@]}" | diff -u - <(sort -k2 checksums.txt)
for archive in "${archives[@]}"; do
  for notice in LICENSE LICENSE-THIRD-PARTY.txt; do
    unzip -p "$archive" "$notice" | cmp - "../$notice"
  done
  binary=$project
  if [[ "$archive" == *_windows_* ]]; then
    binary+=.exe
  fi
  diff -u <(echo "$binary") <(unzip -Z1 "$archive" "$binary")
  unzip -opq "$archive" "$binary" > "$workdir/binary"
  platform=$(go version -m -json "$workdir/binary" | jq -er '.Settings | from_entries | "\(.GOOS)_\(.GOARCH)"')
  test "$archive" = "${project}_$platform.zip"
  if [[ "$platform" == "$host" ]]; then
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
