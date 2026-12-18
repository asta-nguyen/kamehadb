#!/usr/bin/env bash
# Runs distribution/install.sh on Linux against a fake release in a temporary
# folder: the manifest comes from .github/scripts/write-latest-json.sh, the
# downloads are file:// URLs, and HOME points at a throwaway folder. Checks a
# fresh install, an update, and that a damaged download is refused.
set -euo pipefail

if [ "$(uname -s)" != Linux ] || [ "$(uname -m)" != x86_64 ]; then
  echo "install.test.sh runs on Linux x86_64 only" >&2
  exit 1
fi

root="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
failures=0
check() { if ! eval "$2"; then echo "FAIL: $1"; failures=$((failures + 1)); fi; }

release() {
  # $1: version printed by the fake app
  rm -rf "$work/assets" "$work/stage"
  mkdir -p "$work/assets" "$work/stage"
  printf '#!/bin/sh\necho kamehadb %s\n' "$1" > "$work/stage/kamehadb"
  chmod 755 "$work/stage/kamehadb"
  printf 'png' > "$work/stage/kamehadb.png"
  tar -czf "$work/assets/kamehadb-linux-amd64.tar.gz" -C "$work/stage" kamehadb kamehadb.png
  printf 'zip' > "$work/assets/kamehadb-macos-universal.zip"
  printf 'exe' > "$work/assets/kamehadb-windows-amd64.exe"
  bash "$root/.github/scripts/write-latest-json.sh" "v$1" "file://$work/assets" "$work/assets" \
    > "$work/assets/latest.json"
}

run_install() {
  env -i HOME="$work/home" PATH="/usr/bin:/bin" KAMEHADB_RELEASES_URL="file://$work/assets" \
    sh "$root/distribution/install.sh" > "$work/out.txt" 2>&1
}

release 9.9.0
check "fresh install succeeds" "run_install"
check "app is installed" "[ \"\$('$work/home/.local/bin/kamehadb')\" = 'kamehadb 9.9.0' ]"
check "icon is installed" "[ -f '$work/home/.local/share/kamehadb/kamehadb.png' ]"
check "launcher entry points at the app" \
  "grep -qxF 'Exec=\"$work/home/.local/share/kamehadb/kamehadb\"' '$work/home/.local/share/applications/kamehadb.desktop'"
check "launcher entry uses the icon" \
  "grep -qx 'Icon=$work/home/.local/share/kamehadb/kamehadb.png' '$work/home/.local/share/applications/kamehadb.desktop'"
check "PATH hint is shown" "grep -q 'Add $work/home/.local/bin to your PATH' '$work/out.txt'"

release 9.9.1
check "update succeeds" "run_install"
check "update replaces the app" "[ \"\$('$work/home/.local/bin/kamehadb')\" = 'kamehadb 9.9.1' ]"
check "no staging folder is left" "[ ! -e '$work/home/.local/share/kamehadb.new' ]"

# A data folder with a space and a $ still gives a working launcher: the
# path is quoted, the $ gets a backslash, and that backslash is doubled by
# the desktop entry's string escaping.
spaced="$work/App Data\$x"
if ! env -i HOME="$work/home" PATH="/usr/bin:/bin" XDG_DATA_HOME="$spaced" KAMEHADB_RELEASES_URL="file://$work/assets" \
  sh "$root/distribution/install.sh" > "$work/out.txt" 2>&1; then
  echo "FAIL: install with a spaced data folder"; failures=$((failures + 1))
fi
if ! grep -qxF "Exec=\"$work/App Data\\\\\$x/kamehadb/kamehadb\"" "$spaced/applications/kamehadb.desktop"; then
  echo "FAIL: launcher entry quotes and escapes a spaced path"; failures=$((failures + 1))
fi

printf 'tampered' >> "$work/assets/kamehadb-linux-amd64.tar.gz"
check "damaged download is refused" "! run_install"
check "refusal names the checksum" "grep -q 'checksum mismatch' '$work/out.txt'"
check "refused update keeps the installed app" "[ \"\$('$work/home/.local/bin/kamehadb')\" = 'kamehadb 9.9.1' ]"

printf '{"version":"1.0.0","targets":{}}' > "$work/assets/latest.json"
check "missing build is reported" "! run_install && grep -q 'no linux-x86_64 build' '$work/out.txt'"

if [ "$failures" -ne 0 ]; then
  cat "$work/out.txt"
  echo "$failures check(s) failed"
  exit 1
fi
echo "install.sh: all checks passed"
