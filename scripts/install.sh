#!/usr/bin/env bash
# Installs the latest NusaShell release on Linux or macOS:
#
#   curl -fsSL https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.sh | bash
#
# The release binary is checked against SHA256SUMS, then run with
# `serve install`, which copies it to ~/.local/bin/nusashell and registers
# the WebUI service with the host's service manager — a systemd user unit
# on Linux, a launchd LaunchAgent on macOS. Arguments are passed on to
# `serve install`:
#
#   ... | bash -s -- --no-service      # CLI only
#
# Remove it again with `nusashell uninstall`.
set -eo pipefail

RELEASE_URL="https://github.com/jahrulnr/NusaShell/releases/latest/download"

die() {
  echo "nusashell install: $*" >&2
  exit 1
}

case "$(uname -s)" in
  Linux) os_name=linux ;;
  Darwin) os_name=darwin ;;
  *) die "unsupported platform; on Windows run: irm https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.ps1 | iex" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) die "unsupported architecture: $(uname -m)" ;;
esac
command -v curl >/dev/null 2>&1 || die "curl is required"
if command -v sha256sum >/dev/null 2>&1; then
  checksum_file() { sha256sum "$1" | awk '{ print $1 }'; }
elif command -v shasum >/dev/null 2>&1; then
  checksum_file() { shasum -a 256 "$1" | awk '{ print $1 }'; }
else
  die "sha256sum or shasum is required"
fi

asset="nusashell-${os_name}-$arch"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "nusashell install: downloading $asset"
curl -fsSL -o "$tmp/$asset" "$RELEASE_URL/$asset" || die "download failed: $RELEASE_URL/$asset"
curl -fsSL -o "$tmp/SHA256SUMS" "$RELEASE_URL/SHA256SUMS" || die "download failed: $RELEASE_URL/SHA256SUMS"

expected=$(awk -v name="$asset" '$2 == name { print $1 }' "$tmp/SHA256SUMS")
actual=$(checksum_file "$tmp/$asset")
[ -n "$expected" ] || die "$asset is not listed in SHA256SUMS"
[ "$expected" = "$actual" ] || die "checksum mismatch for $asset"

chmod +x "$tmp/$asset"
# stdin belongs to the piped script; keep the binary away from it.
if [ -r /dev/tty ]; then
  "$tmp/$asset" serve install "$@" </dev/tty
else
  "$tmp/$asset" serve install "$@" </dev/null
fi
