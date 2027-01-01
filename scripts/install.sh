#!/usr/bin/env bash
# Installs the latest NusaShell release on Linux or macOS, or on Windows from Git Bash:
#
#   curl -fsSL https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.sh | bash
#
# The release binary is checked against SHA256SUMS, then run with
# `serve install`, which copies it to ~/.local/bin/nusashell and registers
# the WebUI service with the host's service manager — a systemd user unit
# or an OpenRC service on Linux, a launchd LaunchAgent on macOS. OpenRC
# needs root; without it `serve install` prints the commands. It also puts
# ~/.local/bin on PATH for new terminals when it is not there. Arguments are
# passed on to `serve install`:
#
#   ... | bash -s -- --no-service      # CLI only
#   ... | bash -s -- --desktop         # also install NusaShell Desktop
#   ... | bash -s -- --no-desktop      # never offer NusaShell Desktop
#
# On Linux it also installs the system packages features need — git,
# unzip, ffmpeg — asking first when sudo would be required.
#
# After Core finishes, the installer offers NusaShell Desktop when this
# machine can run it. On amd64 Linux with apt it comes from the NusaShell
# APT repository, so `apt update && apt upgrade` keeps it current; on other
# glibc Linux distributions the published AppImage is unpacked under
# ~/.local/share for the user, and running the installer again updates it.
# On macOS in a login session it is unpacked from the newest Desktop
# release into ~/Applications, and Settings → About updates it. --desktop
# and --no-desktop choose explicitly and are not forwarded to
# `serve install`.
#
# In Git Bash the script hands over to install.ps1, the Windows installer,
# and passes --no-service, --no-migrate, --desktop, and --no-desktop on.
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
OS_RELEASE="${OS_RELEASE:-/etc/os-release}"
# DESKTOP_GLIBC_LOADER is the glibc runtime the AppImage Desktop needs.
DESKTOP_GLIBC_LOADER="${DESKTOP_GLIBC_LOADER:-/lib64/ld-linux-x86-64.so.2}"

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
  MINGW* | MSYS* | CYGWIN*) os_name=windows ;;
  *) die "unsupported platform; on Windows run: irm https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.ps1 | iex" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) die "unsupported architecture: $(uname -m)" ;;
esac
command -v curl >/dev/null 2>&1 || die "curl is required"

# Git Bash: Windows has its own installer, so there is one set of rules for
# the launcher, the logon task, and the Desktop package.
if [ "$os_name" = windows ]; then
  ps_args=""
  case "$desktop_choice" in
    yes) ps_args=" -Desktop" ;;
    no) ps_args=" -NoDesktop" ;;
  esac
  for arg in "${forward_args[@]}"; do
    case "$arg" in
      --no-service) ps_args="$ps_args -NoService" ;;
      --no-migrate) ps_args="$ps_args -NoMigrate" ;;
      *) die "not supported on Windows: $arg" ;;
    esac
  done
  command -v powershell.exe >/dev/null 2>&1 || die "powershell.exe is required"
  script_url="${NUSASHELL_RELEASE_MIRROR:-https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts}/install.ps1"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL -o "$tmp/install.ps1" "$script_url" || die "download failed: $script_url"
  # Read as UTF-8 and run as a block: -File would read the script in the
  # machine's old code page.
  script_path=$(cygpath -w "$tmp/install.ps1" | sed "s/'/''/g")
  ps_command="& ([scriptblock]::Create([IO.File]::ReadAllText('$script_path')))$ps_args"
  status=0
  # stdin belongs to the piped script, as below.
  if ( : < /dev/tty ) 2>/dev/null; then
    powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "$ps_command" </dev/tty || status=$?
  else
    powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "$ps_command" </dev/null || status=$?
  fi
  exit "$status"
fi
if command -v sha256sum >/dev/null 2>&1; then
  checksum_file() { sha256sum "$1"; }
elif command -v shasum >/dev/null 2>&1; then
  checksum_file() { shasum -a 256 "$1"; }
else
  die "sha256sum or shasum is required"
fi

# verify_checksum FILE NAME SUMS — silent on success; prints the reason and
# returns 1 on failure so callers pick their own error path.
verify_checksum() {
  local expected="" actual digest filename
  while read -r digest filename || [ -n "$digest$filename" ]; do
    if [ "$filename" = "$2" ]; then
      if [ -n "$expected" ]; then
        echo "$2 has more than one checksum in SHA256SUMS"
        return 1
      fi
      expected=$digest
    fi
  done < "$3"
  if [ -z "$expected" ]; then
    echo "$2 is not listed in SHA256SUMS"
    return 1
  fi
  if ! actual=$(checksum_file "$1"); then
    echo "could not calculate checksum for $2"
    return 1
  fi
  actual=${actual%%[[:space:]]*}
  if [ "$expected" != "$actual" ]; then
    echo "checksum mismatch for $2"
    return 1
  fi
}

# as_root runs one step as root: directly when root, else through sudo.
as_root() {
  if [ "$(id -u)" -eq 0 ]; then "$@"; else sudo "$@"; fi
}

# ask_yes QUESTION asks on the terminal, Enter meaning yes. Returns 1 for no
# and when the terminal closes without an answer.
ask_yes() {
  local answer=""
  while :; do
    printf '%s [y/n, default: y]: ' "$1" > /dev/tty 2>/dev/null ||
      printf '%s [y/n, default: y]: ' "$1" >&2
    IFS= read -r answer < /dev/tty || return 1
    case "$answer" in
      "" | y | Y | yes | Yes) return 0 ;;
      n | N | no | No) return 1 ;;
      *) echo "Please answer y or n." >&2 ;;
    esac
  done
}

# package_manager prints this distro's package manager: the one its
# os-release family uses, else the first known one on PATH, else nothing.
package_manager() {
  local family="" names="" pm
  if [ -r "$OS_RELEASE" ]; then
    # shellcheck disable=SC1090,SC1091 # os-release is a KEY=value file by contract
    family=$(. "$OS_RELEASE" && echo " ${ID:-} ${ID_LIKE:-} ") || family=""
  fi
  case "$family" in
    *" debian "* | *" ubuntu "*) names="apt-get" ;;
    *" fedora "* | *" rhel "* | *" centos "*) names="dnf yum" ;;
    *" arch "*) names="pacman" ;;
    *" alpine "*) names="apk" ;;
    *suse* | *" sles "*) names="zypper" ;;
  esac
  # $names is a word list on purpose: the family's managers are tried in
  # order, then every known manager as a PATH fallback.
  # shellcheck disable=SC2086
  for pm in $names apt-get dnf yum pacman apk zypper; do
    if command -v "$pm" >/dev/null 2>&1; then
      echo "$pm"
      return
    fi
  done
}

# install_tools offers the system packages NusaShell calls that this Linux
# host lacks. Root gets them without a question, a user with sudo is asked,
# and anyone else is shown the command. Core stays installed either way.
install_tools() {
  local base=() media=() list="" pm install packages failed="" shown="" allowed=1
  command -v git >/dev/null 2>&1 || { base+=(git); list+=$'  git      projects and plugins\n'; }
  command -v unzip >/dev/null 2>&1 || { base+=(unzip); list+=$'  unzip    installing Kiro CLI\n'; }
  command -v jq >/dev/null 2>&1 || { base+=(jq); list+=$'  jq       agents reading JSON files\n'; }
  command -v ffmpeg >/dev/null 2>&1 || { media+=(ffmpeg); list+=$'  ffmpeg   offline voice input (a large download)\n'; }
  [ -n "$list" ] || return 0
  printf 'Some NusaShell features need packages this machine does not have:\n%s' "$list"
  pm=$(package_manager)
  case "$pm" in
    apt-get) install="apt-get install -y" ;;
    dnf | yum)
      install="$pm install -y"
      # Fedora and EPEL name their build ffmpeg-free.
      [ "${#media[@]}" -eq 0 ] || media=(ffmpeg-free)
      ;;
    pacman) install="pacman -S --needed --noconfirm" ;;
    apk) install="apk add --no-cache" ;;
    zypper) install="zypper --non-interactive install" ;;
    *)
      echo "Install them with your package manager. NusaShell works without them."
      return 0
      ;;
  esac
  if [ "$(id -u)" -ne 0 ]; then
    if ! command -v sudo >/dev/null 2>&1 || ! ( : < /dev/tty ) 2>/dev/null; then
      shown="$install"
      [ -z "${base[*]}" ] || shown="$shown ${base[*]}"
      [ -z "${media[*]}" ] || shown="$shown ${media[*]}"
      echo "To add them, run as root: $shown"
      return 0
    fi
    ask_yes "We recommend installing them. Install now with $pm?" || return 0
  fi
  # stdin belongs to the piped script; sudo reads the password from the
  # terminal. A refused password is asked for once, not at every step.
  as_root true </dev/null || allowed=""
  [ -z "$allowed" ] || [ "$pm" != apt-get ] || as_root apt-get update </dev/null || true
  for packages in "${base[*]}" "${media[*]}"; do
    [ -n "$packages" ] || continue
    # $install and $packages are word lists on purpose: the manager's flags
    # and the package names are separate arguments.
    # shellcheck disable=SC2086
    { [ -n "$allowed" ] && as_root env DEBIAN_FRONTEND=noninteractive $install $packages </dev/null; } ||
      failed+=" $packages"
  done
  # A stale Arch database cannot find packages, and refreshing it without
  # upgrading the system is unsupported, so that step is the owner's.
  [ "$pm" != pacman ] || install="pacman -Syu --needed"
  [ -z "$failed" ] ||
    echo "nusashell install: could not install$failed. NusaShell works without them; run as root later: $install$failed" >&2
}

# offer_jq_mac offers the one of those packages macOS may lack that Homebrew
# brings as a small program. Newer macOS versions have their own jq. Without
# Homebrew, a terminal, or a yes, nothing happens: NusaShell works without it.
offer_jq_mac() {
  ! command -v jq >/dev/null 2>&1 || return 0
  command -v brew >/dev/null 2>&1 || return 0
  ( : < /dev/tty ) 2>/dev/null || return 0
  ask_yes "Agents read JSON files faster with jq, which this Mac does not have. Install it with Homebrew?" || return 0
  brew install jq </dev/null ||
    echo "nusashell install: could not install jq. NusaShell works without it; to try again: brew install jq" >&2
}

# desktop_repo_ready returns 0 when the signed APT repository's Release file
# is reachable — the Desktop availability gate on Linux.
desktop_repo_ready() {
  curl -fsSL -o /dev/null "$APT_URL/dists/stable/Release" 2>/dev/null
}

# desktop_linux_route prints how NusaShell Desktop installs on this Linux
# machine: "apt" when dpkg and apt-get exist — the signed APT repository —
# and "appimage" otherwise, the published AppImage unpacked for the user.
desktop_linux_route() {
  if command -v dpkg >/dev/null 2>&1 && command -v apt-get >/dev/null 2>&1; then
    echo apt
  else
    echo appimage
  fi
}

# desktop_release_version prints the newest published desktop-vX.Y.Z
# version, or nothing — the Desktop availability gate on macOS and on the
# Linux AppImage route.
desktop_release_version() {
  curl -fsSL "$GITHUB_API_URL/repos/jahrulnr/NusaShell/releases?per_page=100" 2>/dev/null |
    grep -oE '"tag_name": *"desktop-v[0-9]+\.[0-9]+\.[0-9]+"' |
    grep -oE '[0-9]+\.[0-9]+\.[0-9]+' |
    sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1
}

# desktop_running returns 0 when a process of this user runs an executable
# inside DIR: a Desktop unpacked there is in use, and its files must not be
# replaced under it. ls reads every /proc/<pid>/exe in one go — other users'
# links stay unreadable, so no name matching is needed — where a readlink
# per pid would take seconds. The links hold real paths, so DIR is resolved
# first: some distributions reach /home through a symlink.
desktop_running() {
  local links dir
  dir=$(cd "$1" 2>/dev/null && pwd -P) || return 1
  links=$(ls -l /proc/[0-9]*/exe 2>/dev/null || true)
  printf '%s\n' "$links" | grep -F " -> $dir/" >/dev/null 2>&1
}

# desktop_exec_quote prints PATH as a quoted Desktop Entry Exec argument:
# \ " ` and $ are escaped inside the quotes and % is written %%, the
# freedesktop.org rules for Exec values — which also keeps a home with a
# space working.
desktop_exec_quote() {
  printf '"%s"' "$(printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/`/\\`/g' -e 's/\$/\\$/g' -e 's/%/%%/g')"
}

# --desktop is an explicit request: every precondition is checked up front
# so an impossible install fails before Core is touched.
linux_desktop_route=""
[ "$os_name" != linux ] || linux_desktop_route=$(desktop_linux_route)

if [ "$desktop_choice" = yes ]; then
  case "$os_name" in
    linux)
      [ "$arch" = amd64 ] ||
        die "--desktop: Desktop has no Linux amd64 build for this machine"
      { [ -n "${DISPLAY:-}" ] || [ -n "${WAYLAND_DISPLAY:-}" ]; } ||
        die "--desktop needs a graphical session (DISPLAY or WAYLAND_DISPLAY is not set)"
      if [ "$linux_desktop_route" = apt ]; then
        { [ "$(id -u)" -eq 0 ] || command -v sudo >/dev/null 2>&1; } ||
          die "--desktop needs root or sudo"
        desktop_repo_ready || die "--desktop: no NusaShell Desktop release is published"
      else
        # The AppImage is unpacked for the user: no root — Chromium's
        # sandbox does not run as root — and glibc, whose loader the
        # unpacked app needs.
        [ "$(id -u)" -ne 0 ] ||
          die "--desktop: run the installer as your own user, not as root"
        [ -e "$DESKTOP_GLIBC_LOADER" ] ||
          die "--desktop: NusaShell Desktop needs a Linux system with glibc"
        desktop_version=$(desktop_release_version || true)
        [ -n "$desktop_version" ] || die "--desktop: no NusaShell Desktop release is published"
      fi
      ;;
    darwin)
      [ "$(launchctl managername 2>/dev/null)" = Aqua ] ||
        die "--desktop needs a macOS login session (launchctl managername is not Aqua)"
      desktop_version=$(desktop_release_version || true)
      [ -n "$desktop_version" ] || die "--desktop: no NusaShell Desktop release is published"
      ;;
  esac
fi

asset="nusashell-${os_name}-$arch"
tmp=$(mktemp -d)
chmod 755 "$tmp"
# desktop_tmp is the AppImage unpack's work directory, set only on the
# Linux AppImage route; the trap removes whichever of the two exists.
desktop_tmp=""
trap 'rm -rf "$tmp"; [ -z "$desktop_tmp" ] || rm -rf "$desktop_tmp"' EXIT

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

case "$os_name" in
  linux) install_tools ;;
  darwin) offer_jq_mac ;;
esac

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
        if [ "$linux_desktop_route" = apt ]; then
          # On the APT route the gates are a graphical session, root or
          # sudo, and a reachable APT repository.
          if [ "$arch" = amd64 ] && desktop_repo_ready; then
            desktop_gui=0
            { [ -n "${DISPLAY:-}" ] || [ -n "${WAYLAND_DISPLAY:-}" ]; } && desktop_gui=1
            desktop_tty=0
            ( : < /dev/tty ) 2>/dev/null && desktop_tty=1
            if [ "$desktop_gui" = 1 ] && [ "$desktop_tty" = 1 ] &&
              { [ "$(id -u)" -eq 0 ] || command -v sudo >/dev/null 2>&1; }; then
              desktop_offer=1
            elif [ "$desktop_gui" = 0 ] || [ "$desktop_tty" = 0 ]; then
              echo "NusaShell Desktop skipped (no graphical session or no terminal). Re-run with --desktop when one is available." >&2
            fi
          fi
        elif [ "$arch" = amd64 ] && [ "$(id -u)" -ne 0 ] && [ -e "$DESKTOP_GLIBC_LOADER" ]; then
          # On the AppImage route root and a missing glibc loader are no
          # offer and no note; the rest is a published Desktop release, a
          # graphical session and a readable terminal.
          desktop_version=$(desktop_release_version || true)
          if [ -n "$desktop_version" ]; then
            desktop_gui=0
            { [ -n "${DISPLAY:-}" ] || [ -n "${WAYLAND_DISPLAY:-}" ]; } && desktop_gui=1
            desktop_tty=0
            ( : < /dev/tty ) 2>/dev/null && desktop_tty=1
            if [ "$desktop_gui" = 1 ] && [ "$desktop_tty" = 1 ]; then
              desktop_offer=1
            else
              echo "NusaShell Desktop skipped (no graphical session or no terminal). Re-run with --desktop when one is available." >&2
            fi
          fi
        fi
        ;;
      darwin)
        # On macOS the gate is a published Desktop release, a login
        # session, and a readable terminal.
        desktop_version=$(desktop_release_version || true)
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
    if [ "$desktop_offer" = 1 ] && ask_yes "Do you want desktop app?"; then
      desktop_install=1
    fi
    ;;
esac

if [ "$desktop_install" = 1 ]; then
  case "$os_name" in
    linux)
      if [ "$linux_desktop_route" = apt ]; then
        curl -fsSL "$APT_URL/nusashell.gpg" |
          as_root tee /usr/share/keyrings/nusashell.gpg > /dev/null ||
          desktop_fail "download failed: $APT_URL/nusashell.gpg"
        as_root chmod 644 /usr/share/keyrings/nusashell.gpg ||
          desktop_fail "could not set mode on /usr/share/keyrings/nusashell.gpg"
        printf 'deb [arch=amd64 signed-by=/usr/share/keyrings/nusashell.gpg] %s stable main\n' "$APT_URL" |
          as_root tee /etc/apt/sources.list.d/nusashell.list > /dev/null ||
          desktop_fail "could not write /etc/apt/sources.list.d/nusashell.list"
        as_root apt-get update -o Dir::Etc::sourcelist=sources.list.d/nusashell.list \
          -o Dir::Etc::sourceparts=- -o APT::Get::List-Cleanup=0 </dev/null ||
          desktop_fail "apt-get update failed"
        as_root apt-get install -y nusashell-desktop </dev/null ||
          desktop_fail "apt-get install failed"
        if ! version=$(dpkg-query -W -f='${Version}' nusashell-desktop 2>/dev/null); then
          desktop_fail "dpkg-query failed"
        fi
        echo "NusaShell Desktop $version installed."
      else
        # The AppImage is unpacked once under the user's data dir and
        # started from there: no FUSE, no root. Running the installer
        # again replaces it.
        share="${XDG_DATA_HOME:-$HOME/.local/share}"
        app="$share/nusashell-desktop"
        appimage="NusaShell-Desktop-$desktop_version-linux-x86_64.AppImage"
        app_url="$GITHUB_URL/jahrulnr/NusaShell/releases/download/desktop-v$desktop_version"
        if desktop_running "$app"; then
          desktop_fail "NusaShell Desktop is running; close its window, or choose Quit in its tray icon, and re-run the installer"
        fi
        echo "nusashell install: downloading $appimage"
        curl -fsSL -o "$tmp/$appimage" "$app_url/$appimage" || desktop_fail "download failed: $app_url/$appimage"
        curl -fsSL -o "$tmp/desktop-SHA256SUMS" "$app_url/SHA256SUMS" || desktop_fail "download failed: $app_url/SHA256SUMS"
        reason=$(verify_checksum "$tmp/$appimage" "$appimage" "$tmp/desktop-SHA256SUMS") || desktop_fail "$reason"
        mkdir -p "$share" || desktop_fail "could not create $share"
        # Unpack on the same filesystem as the app so the finished tree
        # moves into place by a rename. The EXIT trap removes the work
        # directory, which also holds the old app once it is replaced.
        desktop_tmp=$(mktemp -d "$share/.nusashell-desktop.XXXXXX") ||
          desktop_fail "could not create a work directory in $share"
        chmod +x "$tmp/$appimage" || desktop_fail "could not unpack $appimage"
        (cd "$desktop_tmp" && "$tmp/$appimage" --appimage-extract >/dev/null 2>&1) ||
          desktop_fail "could not unpack $appimage"
        root="$desktop_tmp/squashfs-root"
        { [ -e "$root/AppRun" ] && [ -e "$root/nusashell-desktop" ]; } ||
          desktop_fail "could not unpack $appimage"
        # The unpacked app finds its Electron libraries through its own
        # usr/lib, as AppRun does; a library still "not found" is one this
        # machine lacks.
        missing=$(LD_LIBRARY_PATH="$root:$root/usr/lib" ldd "$root/nusashell-desktop" 2>/dev/null |
          grep 'not found' | sed 's/^[[:space:]]*//; s/ .*//' | sort -u | tr '\n' ' ' || true)
        missing=${missing% }
        [ -z "$missing" ] ||
          desktop_fail "this machine lacks libraries that Desktop needs: $missing. Install them with your package manager and re-run with --desktop."
        # Swap: the old app waits in the work directory until the new one
        # is in place, and goes back when the move fails. The trap deletes
        # the old app with the work directory.
        if [ -e "$app" ]; then
          mv "$app" "$desktop_tmp/old" || desktop_fail "could not replace $app"
        fi
        if ! mv "$root" "$app"; then
          [ ! -e "$desktop_tmp/old" ] || mv "$desktop_tmp/old" "$app"
          desktop_fail "could not replace $app"
        fi
        mkdir -p "$share/applications" "$share/icons/hicolor/256x256/apps" ||
          desktop_fail "could not write the menu entry"
        printf '%s\n' \
          '[Desktop Entry]' \
          'Type=Application' \
          'Name=NusaShell' \
          'Comment=NusaShell Desktop' \
          "Exec=$(desktop_exec_quote "$app/AppRun") %U" \
          'Icon=nusashell-desktop' \
          'Terminal=false' \
          'Categories=Utility;' \
          'StartupWMClass=nusashell-desktop' > "$share/applications/nusashell-desktop.desktop" ||
          desktop_fail "could not write the menu entry"
        { [ ! -e "$app/nusashell-desktop.png" ] ||
          cp -f "$app/nusashell-desktop.png" "$share/icons/hicolor/256x256/apps/nusashell-desktop.png"; } ||
          desktop_fail "could not write the menu entry"
        # The menu caches only make the entry appear sooner.
        if command -v gtk-update-icon-cache >/dev/null 2>&1; then
          gtk-update-icon-cache -f -t "$share/icons/hicolor" >/dev/null 2>&1 || true
        fi
        if command -v update-desktop-database >/dev/null 2>&1; then
          update-desktop-database "$share/applications" >/dev/null 2>&1 || true
        fi
        echo "NusaShell Desktop $desktop_version installed."
      fi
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
