#!/bin/sh
# Installs KamehaDB on macOS (Apple Silicon or Intel) or Linux (x86_64):
#
#   curl -fsSL https://github.com/asta-nguyen/kamehadb/releases/latest/download/install.sh | sh
#
# Downloads the latest release, checks its sha256 (and, on macOS, its ad hoc
# signature), and installs it: KamehaDB.app in ~/Applications, or on Linux the
# `kamehadb` command in ~/.local/bin and a launcher entry. Running it again
# updates the install in place.
#
# A file that curl downloads is not quarantined, so Gatekeeper does not block
# the ad hoc signed app the way it blocks a copy downloaded in a browser.
#
# KAMEHADB_APP_DIR names the folder that holds KamehaDB.app on macOS (default
# ~/Applications). KAMEHADB_RELEASES_URL points the script at another release
# (default: the latest GitHub release).
set -eu

releases=${KAMEHADB_RELEASES_URL:-https://github.com/asta-nguyen/kamehadb/releases/latest/download}
source_url="https://github.com/asta-nguyen/kamehadb#build-for-local-machine"
bin="$HOME/.local/bin"

say() { printf '%s\n' "$*"; }
fail() { say "kamehadb: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || fail "needs $1"; }
sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
  else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

need curl
case "$(uname -s)" in
  Darwin) os=macos ;;
  Linux) os=linux ;;
  *) fail "no build for $(uname -s); build from source: $source_url" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=x86_64 ;;
  arm64 | aarch64) arch=aarch64 ;;
  *) fail "no build for $(uname -m); build from source: $source_url" ;;
esac
if [ "$os" = macos ]; then
  # One universal build runs on both Apple Silicon and Intel Macs.
  need ditto
  target=macos-universal
else
  need tar
  [ "$arch" = x86_64 ] || fail "no Linux build for $arch yet; build from source: $source_url"
  target=linux-x86_64
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

curl -fsSL "$releases/latest.json" -o "$tmp/latest.json" || fail "cannot reach $releases"
# Read without jq: the manifest is flat enough for sed once whitespace is gone.
flat=$(tr -d '\n\r\t ' < "$tmp/latest.json")
entry=$(printf '%s' "$flat" | sed -n "s/.*\"$target\":{\([^}]*\)}.*/\1/p")
url=$(printf '%s' "$entry" | sed -n 's/.*"url":"\([^"]*\)".*/\1/p')
want=$(printf '%s' "$entry" | sed -n 's/.*"sha256":"\([^"]*\)".*/\1/p')
version=$(printf '%s' "$flat" | sed -n 's/^{"version":"\([^"]*\)".*/\1/p')
if [ -z "$url" ] || [ -z "$want" ]; then fail "the release has no $target build yet"; fi

say "Installing KamehaDB ${version:-} for $target ..."
curl -fsSL "$url" -o "$tmp/kamehadb.pkg" || fail "download failed"
[ "$(sha256 "$tmp/kamehadb.pkg")" = "$want" ] || fail "download is damaged (checksum mismatch); try again"
mkdir "$tmp/x"

if [ "$os" = macos ]; then
  ditto -x -k "$tmp/kamehadb.pkg" "$tmp/x" || fail "cannot unpack the download"
  new="$tmp/x/kamehadb.app"
  [ -d "$new" ] || fail "the archive has no kamehadb.app"
  [ -x "$new/Contents/MacOS/kamehadb" ] || fail "the app has no kamehadb executable"
  /usr/bin/codesign --verify --deep --strict "$new" || fail "invalid app signature"
  apps=${KAMEHADB_APP_DIR:-$HOME/Applications}
  app="$apps/KamehaDB.app"
  mkdir -p "$apps"
  rm -rf "$app.new"
  mv "$new" "$app.new"
  rm -rf "$app"
  mv "$app.new" "$app"
  /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$app" 2>/dev/null || true
  say "KamehaDB is installed in $app."
  for other in /Applications/KamehaDB.app /Applications/kamehadb.app; do
    if [ -d "$other" ] && [ "$other" != "$app" ]; then
      say "Note: another copy exists at $other; open the one in $apps."
    fi
  done
  running="$app/Contents/MacOS/kamehadb"
else
  tar -xzf "$tmp/kamehadb.pkg" -C "$tmp/x" || fail "cannot unpack the download"
  [ -f "$tmp/x/kamehadb" ] || fail "the archive has no kamehadb binary"
  chmod 755 "$tmp/x/kamehadb"
  data=${XDG_DATA_HOME:-$HOME/.local/share}
  home="$data/kamehadb"
  mkdir -p "$data" "$bin" "$data/applications"
  rm -rf "$home.new"
  mv "$tmp/x" "$home.new"
  rm -rf "$home"
  mv "$home.new" "$home"
  ln -sfn "$home/kamehadb" "$bin/kamehadb"
  icon=applications-development
  [ ! -f "$home/kamehadb.png" ] || icon="$home/kamehadb.png"
  # A desktop entry's Exec takes a quoted argument: \, ", ` and $ get a
  # backslash, the entry's own string escaping doubles every backslash, and
  # % is doubled because Exec treats it as a field code.
  exec_arg=$(printf '%s' "$home/kamehadb" | sed -e 's/[\\"`$]/\\&/g' -e 's/\\/\\\\/g' -e 's/%/%%/g')
  cat > "$data/applications/kamehadb.desktop" <<DESKTOP
[Desktop Entry]
Type=Application
Name=KamehaDB
Comment=Local-first database GUI
Exec="$exec_arg"
Icon=$icon
Terminal=false
Categories=Development;Database;
StartupWMClass=kamehadb
DESKTOP
  if command -v update-desktop-database >/dev/null 2>&1; then
    update-desktop-database "$data/applications" 2>/dev/null || true
  fi
  say "KamehaDB is installed in $home; run it with: kamehadb"
  case ":$PATH:" in
    *":$bin:"*) ;;
    *) say "Add $bin to your PATH to run kamehadb from a terminal." ;;
  esac
  if command -v ldconfig >/dev/null 2>&1 && ! ldconfig -p 2>/dev/null | grep -q 'libwebkit2gtk-4\.1'; then
    say "KamehaDB needs GTK 3 and WebKit2GTK 4.1, which this system does not seem to have:"
    say "  Debian/Ubuntu: sudo apt install libwebkit2gtk-4.1-0"
    say "  Fedora:        sudo dnf install webkit2gtk4.1"
  fi
  running="$home/kamehadb"
fi

if command -v pgrep >/dev/null 2>&1 && pgrep -f "$running" >/dev/null 2>&1; then
  say "Quit and reopen KamehaDB to use the new version."
fi
