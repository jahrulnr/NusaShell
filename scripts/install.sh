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
#   ... | bash -s -- --desktop         # also install NusaShell Desktop
#   ... | bash -s -- --no-desktop      # never offer NusaShell Desktop
#
# After Core finishes, the installer offers NusaShell Desktop when this
# machine can run it: on Linux amd64 with a graphical session it comes from
# the NusaShell APT repository, so `apt update && apt upgrade` keeps it
# current; on macOS in a login session it is unpacked from the newest
# Desktop release into ~/Applications, and Settings → About updates it.
# --desktop and --no-desktop choose explicitly and are not forwarded to
# `serve install`.
#
# NUSASHELL_RELEASE_MIRROR=<base URL> points every download, the release
# API, and the APT repository URL (<mirror>/apt) at a server laid out like
# github.com, for testing with scripts/release-mirror.ps1.
#
# Remove it again with `nusashell uninstall`.
set -eo pipefail

GITHUB_URL="${NUSASHELL_RELEASE_MIRROR:-https://github.com}"
RELEASE_URL="$GITHUB_URL/jahrulnr/NusaShell/releases/latest/download"
APT_URL="${NUSASHELL_RELEASE_MIRROR:-https://jahrulnr.github.io/NusaShell}/apt"
GITHUB_API_URL="${NUSASHELL_RELEASE_MIRROR:-https://api.github.com}"

die() {
  echo "nusashell install: $*" >&2
  exit 1
}

# --desktop/--no-desktop steer the Desktop offer below; every other
# argument is forwarded to `serve install` unchanged.
desktop_choice=""
forward_args=()
for arg in "$@"; do
  case "$arg" in
    --desktop | --no-desktop)
      [ -z "$desktop_choice" ] || die "use only one of --desktop or --no-desktop"
      if [ "$arg" = --desktop ]; then desktop_choice=yes; else desktop_choice=no; fi
      ;;
    *) forward_args+=("$arg") ;;
  esac
done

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

# verify_checksum FILE NAME SUMS — silent on success; prints the reason and
# returns 1 on failure so callers pick their own error path.
verify_checksum() {
  local expected actual
  expected=$(awk -v name="$2" '$2 == name { print $1 }' "$3")
  actual=$(checksum_file "$1")
  if [ -z "$expected" ]; then
    echo "$2 is not listed in SHA256SUMS"
    return 1
  fi
  if [ "$expected" != "$actual" ]; then
    echo "checksum mismatch for $2"
    return 1
  fi
}

# desktop_repo_ready returns 0 when the signed APT repository's Release file
# is reachable — the Desktop availability gate on Linux.
desktop_repo_ready() {
  curl -fsSL -o /dev/null "$APT_URL/dists/stable/Release" 2>/dev/null
}

# desktop_mac_version prints the newest published desktop-vX.Y.Z version,
# or nothing — the Desktop availability gate on macOS.
desktop_mac_version() {
  curl -fsSL "$GITHUB_API_URL/repos/jahrulnr/NusaShell/releases?per_page=100" 2>/dev/null |
    grep -oE '"tag_name": *"desktop-v[0-9]+\.[0-9]+\.[0-9]+"' |
    grep -oE '[0-9]+\.[0-9]+\.[0-9]+' |
    sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1
}

# --desktop is an explicit request: every precondition is checked up front
# so an impossible install fails before Core is touched.
if [ "$desktop_choice" = yes ]; then
  case "$os_name" in
    linux)
      [ "$arch" = amd64 ] ||
        die "--desktop: Desktop has no Linux amd64 build for this machine"
      { [ -n "${DISPLAY:-}" ] || [ -n "${WAYLAND_DISPLAY:-}" ]; } ||
        die "--desktop needs a graphical session (DISPLAY or WAYLAND_DISPLAY is not set)"
      { command -v dpkg >/dev/null 2>&1 && command -v apt-get >/dev/null 2>&1 &&
        { [ "$(id -u)" -eq 0 ] || command -v sudo >/dev/null 2>&1; }; } ||
        die "--desktop needs apt-get and root or sudo"
      desktop_repo_ready || die "--desktop: no NusaShell Desktop release is published"
      ;;
    darwin)
      [ "$(launchctl managername 2>/dev/null)" = Aqua ] ||
        die "--desktop needs a macOS login session (launchctl managername is not Aqua)"
      desktop_version=$(desktop_mac_version || true)
      [ -n "$desktop_version" ] || die "--desktop: no NusaShell Desktop release is published"
      ;;
  esac
fi

asset="nusashell-${os_name}-$arch"
tmp=$(mktemp -d)
chmod 755 "$tmp"
trap 'rm -rf "$tmp"' EXIT

echo "nusashell install: downloading $asset"
curl -fsSL -o "$tmp/$asset" "$RELEASE_URL/$asset" || die "download failed: $RELEASE_URL/$asset"
curl -fsSL -o "$tmp/SHA256SUMS" "$RELEASE_URL/SHA256SUMS" || die "download failed: $RELEASE_URL/SHA256SUMS"

if ! reason=$(verify_checksum "$tmp/$asset" "$asset" "$tmp/SHA256SUMS"); then
  die "$reason"
fi

chmod +x "$tmp/$asset"
# stdin belongs to the piped script; keep the binary away from it. -r lies:
# /dev/tty is world-readable even with no controlling terminal, so probe by
# actually opening it.
if ( : < /dev/tty ) 2>/dev/null; then
  "$tmp/$asset" serve install "${forward_args[@]}" </dev/tty
else
  "$tmp/$asset" serve install "${forward_args[@]}" </dev/null
fi

# Desktop failures after Core are installed keep Core and say so.
desktop_fail() {
  echo "nusashell install: Desktop install failed: $1" >&2
  echo "NusaShell Core is installed; Desktop was not. Re-run with --no-desktop to skip it." >&2
  exit 1
}

desktop_install=0
desktop_offer=0
case "$desktop_choice" in
  no) ;;
  yes) desktop_install=1 ;;
  *)
    # No flag: offer Desktop only when this platform can run it and a
    # readable terminal exists. Headless or non-interactive runs stay
    # Core-only.
    case "$os_name" in
      linux)
        # On Linux the gates are a graphical session, apt, root or sudo,
        # and a reachable APT repository.
        if [ "$arch" = amd64 ] && desktop_repo_ready; then
          desktop_gui=0
          { [ -n "${DISPLAY:-}" ] || [ -n "${WAYLAND_DISPLAY:-}" ]; } && desktop_gui=1
          desktop_tty=0
          ( : < /dev/tty ) 2>/dev/null && desktop_tty=1
          if [ "$desktop_gui" = 1 ] && [ "$desktop_tty" = 1 ] &&
            command -v dpkg >/dev/null 2>&1 && command -v apt-get >/dev/null 2>&1 &&
            { [ "$(id -u)" -eq 0 ] || command -v sudo >/dev/null 2>&1; }; then
            desktop_offer=1
          elif [ "$desktop_gui" = 0 ] || [ "$desktop_tty" = 0 ]; then
            echo "NusaShell Desktop skipped (no graphical session or no terminal). Re-run with --desktop when one is available." >&2
          fi
        fi
        ;;
      darwin)
        # On macOS the gate is a published Desktop release, a login
        # session, and a readable terminal.
        desktop_version=$(desktop_mac_version || true)
        if [ -n "$desktop_version" ]; then
          desktop_gui=0
          [ "$(launchctl managername 2>/dev/null)" = Aqua ] && desktop_gui=1
          desktop_tty=0
          ( : < /dev/tty ) 2>/dev/null && desktop_tty=1
          if [ "$desktop_gui" = 1 ] && [ "$desktop_tty" = 1 ]; then
            desktop_offer=1
          else
            echo "NusaShell Desktop skipped (no graphical session or no terminal). Re-run with --desktop when one is available." >&2
          fi
        fi
        ;;
    esac
    if [ "$desktop_offer" = 1 ]; then
      desktop_answer=""
      while :; do
        printf 'Do you want desktop app? [y/n, default: y]: ' > /dev/tty 2>/dev/null ||
          printf 'Do you want desktop app? [y/n, default: y]: ' >&2
        if ! IFS= read -r desktop_answer < /dev/tty; then
          desktop_answer=""
          break
        fi
        case "$desktop_answer" in
          "" | y | Y | yes | Yes) desktop_install=1; break ;;
          n | N | no | No) break ;;
          *) echo "Please answer y or n." >&2 ;;
        esac
      done
    fi
    ;;
esac

if [ "$desktop_install" = 1 ]; then
  case "$os_name" in
    linux)
      # Repository steps run as root: directly when root, else through sudo.
      as_root() {
        if [ "$(id -u)" -eq 0 ]; then "$@"; else sudo "$@"; fi
      }
      curl -fsSL "$APT_URL/nusashell.gpg" |
        as_root tee /usr/share/keyrings/nusashell.gpg > /dev/null ||
        desktop_fail "download failed: $APT_URL/nusashell.gpg"
      as_root chmod 644 /usr/share/keyrings/nusashell.gpg ||
        desktop_fail "could not set mode on /usr/share/keyrings/nusashell.gpg"
      printf 'deb [arch=amd64 signed-by=/usr/share/keyrings/nusashell.gpg] %s stable main\n' "$APT_URL" |
        as_root tee /etc/apt/sources.list.d/nusashell.list > /dev/null ||
        desktop_fail "could not write /etc/apt/sources.list.d/nusashell.list"
      as_root apt-get update -o Dir::Etc::sourcelist=sources.list.d/nusashell.list \
        -o Dir::Etc::sourceparts=- -o APT::Get::List-Cleanup=0 ||
        desktop_fail "apt-get update failed"
      as_root apt-get install -y nusashell-desktop ||
        desktop_fail "apt-get install failed"
      if ! version=$(dpkg-query -W -f='${Version}' nusashell-desktop 2>/dev/null); then
        desktop_fail "dpkg-query failed"
      fi
      echo "NusaShell Desktop $version installed."
      ;;
    darwin)
      case "$arch" in amd64) mac_arch=x64 ;; *) mac_arch=arm64 ;; esac
      zip="NusaShell-Desktop-$desktop_version-mac-$mac_arch.zip"
      base="$GITHUB_URL/jahrulnr/NusaShell/releases/download/desktop-v$desktop_version"
      app="$HOME/Applications/NusaShell.app"
      echo "nusashell install: downloading $zip"
      curl -fsSL -o "$tmp/$zip" "$base/$zip" || desktop_fail "download failed: $base/$zip"
      curl -fsSL -o "$tmp/desktop-SHA256SUMS" "$base/SHA256SUMS" || desktop_fail "download failed: $base/SHA256SUMS"
      reason=$(verify_checksum "$tmp/$zip" "$zip" "$tmp/desktop-SHA256SUMS") || desktop_fail "$reason"
      mkdir -p "$tmp/desktop" "$HOME/Applications" || desktop_fail "could not create $HOME/Applications"
      ditto -x -k "$tmp/$zip" "$tmp/desktop" || desktop_fail "could not unpack $zip"
      [ -d "$tmp/desktop/NusaShell.app" ] || desktop_fail "$zip has no NusaShell.app"
      # A running Desktop is asked to quit first, so its bundle is not replaced under it.
      if pgrep -f "$app/Contents/MacOS/" >/dev/null 2>&1; then
        osascript -e 'quit app id "com.jahrulnr.nusashell"' >/dev/null 2>&1 || true
        for _ in $(seq 1 30); do
          pgrep -f "$app/Contents/MacOS/" >/dev/null 2>&1 || break
          sleep 0.5
        done
        ! pgrep -f "$app/Contents/MacOS/" >/dev/null 2>&1 ||
          desktop_fail "NusaShell Desktop is running; quit it and re-run the installer"
      fi
      rm -rf "$app" || desktop_fail "could not remove the old $app"
      mv "$tmp/desktop/NusaShell.app" "$app" || desktop_fail "could not move NusaShell.app into $HOME/Applications"
      echo "NusaShell Desktop $desktop_version installed."
      ;;
  esac
  if ! "$HOME/.local/bin/nusashell" serve shortcut; then
    echo "nusashell install: could not update the launcher entry; run: nusashell serve shortcut" >&2
  fi
fi
