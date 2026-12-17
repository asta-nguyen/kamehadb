#!/usr/bin/env bash
# Write latest.json, the manifest that distribution/install.sh and
# distribution/install.ps1 read to find this release's download for each
# platform and its sha256.
#
# Usage: write-latest-json.sh <tag> <download-base-url> <assets-dir> > latest.json
#
# The version comes first: install.sh reads the manifest with sed, not jq.
set -euo pipefail

tag="${1:?release tag, for example v2.2.0}"
base="${2:?base url the assets are served from}"
dir="${3:?folder that holds the release assets}"

entry() {
  local target="$1" name="$2" file sha
  file="$(find "$dir" -type f -name "$name" | head -n 1)"
  [ -n "$file" ] || { echo "write-latest-json: missing $name" >&2; exit 1; }
  sha="$(sha256sum "$file" | cut -d' ' -f1)"
  jq -n --arg target "$target" --arg url "$base/$name" --arg sha "$sha" \
    '{($target): {url: $url, sha256: $sha}}'
}

# Collect every entry first, so a missing asset prints no partial manifest.
entries="$(entry macos-universal kamehadb-macos-universal.zip)"
entries+="$(entry linux-x86_64 kamehadb-linux-amd64.tar.gz)"
entries+="$(entry windows-x86_64 kamehadb-windows-amd64.exe)"
printf '%s' "$entries" | jq -cs --arg version "${tag#v}" '{version: $version, targets: add}'
