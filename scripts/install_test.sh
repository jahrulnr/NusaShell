#!/usr/bin/env bash
# Focused tests for the Desktop offer in scripts/install.sh: flag parsing,
# feasibility checks, the /dev/tty prompt, and the skip note. Everything is
# stubbed — a fake curl serves fixture release and APT files, fake dpkg/apt-get/sudo
# record what they are asked, and the prompt cases run under a real pty via
# python3. No network, no root, no real package manager.
set -uo pipefail

cd "$(dirname "$0")/.."
INSTALL=scripts/install.sh

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
FIX=$WORK/fixture
mkdir -p "$FIX/bin" "$FIX/core" "$FIX/desktop/desktop-v0.2.0" "$WORK/home"

PASS=0
FAIL=0
ok()  { PASS=$((PASS+1)); printf 'ok   - %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf 'FAIL - %s\n' "$1"; }
expect_eq() { # name expected actual
  if [ "$2" = "$3" ]; then ok "$1"; else bad "$1 — want [$2] got [$3]"; fi
}
expect_has() { # name haystack needle
  case "$2" in *"$3"*) ok "$1" ;; *) bad "$1 — missing [$3] in output: $2" ;; esac
}
expect_lacks() { # name haystack needle
  case "$2" in *"$3"*) bad "$1 — unexpected [$3] in output: $2" ;; *) ok "$1" ;; esac
}
file_text() { cat "$1" 2>/dev/null || true; }
# start_worker keeps a process running from the given path, its pid in
# $runner. A copied bash does it: a coreutils sleep may be one multi-call
# binary that refuses to run under another name.
start_worker() { # path
  cp "$BASH" "$1"
  [ -p "$WORK/hold" ] || mkfifo "$WORK/hold"
  "$1" -c 'read -r -t 60 _ <>"$1"' _ "$WORK/hold" &
  runner=$!
}

# --- fixtures -------------------------------------------------------------

# Fake Core release: an executable "binary" that records `serve install` args.
# `serve install` also places a copy at $HOME/.local/bin/nusashell like the
# real binary, so install.sh's later `serve shortcut` call reaches this stub.
# `serve shortcut` logs the same way and fails when SERVE_SHORTCUT_FAIL=1.
cat > "$FIX/core/nusashell-linux-amd64" <<'EOF'
#!/usr/bin/env bash
echo "serve install $*" >> "$SERVE_INSTALL_LOG"
if [ "$1" = serve ] && [ "$2" = install ]; then
  mkdir -p "$HOME/.local/bin"
  cp "$0" "$HOME/.local/bin/nusashell"
fi
if [ "$1" = serve ] && [ "$2" = shortcut ] && [ "${SERVE_SHORTCUT_FAIL:-0}" = 1 ]; then
  echo "nusashell: shortcut failed" >&2
  exit 1
fi
exit 0
EOF
chmod +x "$FIX/core/nusashell-linux-amd64"
# The same stub serves the macOS asset names; `serve install` only records args.
for a in arm64 amd64; do cp "$FIX/core/nusashell-linux-amd64" "$FIX/core/nusashell-darwin-$a"; done
( cd "$FIX/core" && sha256sum nusashell-linux-amd64 nusashell-darwin-arm64 nusashell-darwin-amd64 | awk '{ print $1 "  " $2 }' > SHA256SUMS )

# Fake published AppImage for the Linux route without apt:
# --appimage-extract unpacks squashfs-root with the app (carrying the
# version as a marker), its AppRun and its icon. FAKE_APPIMAGE_FAIL=extract
# makes the unpack fail, and =noapprun leaves AppRun out of the tree.
make_appimage() { # path version
  cat > "$1" <<EOF
#!/usr/bin/env bash
# fake published AppImage
if [ "\${FAKE_APPIMAGE_FAIL:-}" = extract ]; then
  echo "fake AppImage: cannot extract" >&2
  exit 1
fi
[ "\$1" = "--appimage-extract" ] || exit 1
mkdir -p squashfs-root/usr/lib
printf '#!/bin/sh\necho NusaShell-Desktop %s\n' "$2" > squashfs-root/nusashell-desktop
cp squashfs-root/nusashell-desktop squashfs-root/AppRun
printf 'icon png\n' > squashfs-root/nusashell-desktop.png
if [ "\${FAKE_APPIMAGE_FAIL:-}" = noapprun ]; then rm -f squashfs-root/AppRun; fi
chmod +x squashfs-root/nusashell-desktop squashfs-root/AppRun 2>/dev/null
EOF
  chmod +x "$1"
}

# Fake Desktop release payload for desktop-v0.2.0.
printf 'fake deb payload\n' > "$FIX/desktop/desktop-v0.2.0/NusaShell-Desktop-0.2.0-linux-amd64.deb"
make_appimage "$FIX/desktop/desktop-v0.2.0/NusaShell-Desktop-0.2.0-linux-x86_64.AppImage" 0.2.0
( cd "$FIX/desktop/desktop-v0.2.0" && sha256sum NusaShell-Desktop-0.2.0-linux-amd64.deb NusaShell-Desktop-0.2.0-linux-x86_64.AppImage | awk '{ print $1 "  " $2 }' > SHA256SUMS )

# Fake Desktop release payloads for desktop-v0.10.0 — the macOS zip names
# and the Linux AppImage.
mkdir -p "$FIX/desktop/desktop-v0.10.0"
printf 'fake arm64 desktop zip\n' > "$FIX/desktop/desktop-v0.10.0/NusaShell-Desktop-0.10.0-mac-arm64.zip"
printf 'fake x64 desktop zip\n' > "$FIX/desktop/desktop-v0.10.0/NusaShell-Desktop-0.10.0-mac-x64.zip"
make_appimage "$FIX/desktop/desktop-v0.10.0/NusaShell-Desktop-0.10.0-linux-x86_64.AppImage" 0.10.0
( cd "$FIX/desktop/desktop-v0.10.0" && sha256sum NusaShell-Desktop-0.10.0-mac-arm64.zip NusaShell-Desktop-0.10.0-mac-x64.zip NusaShell-Desktop-0.10.0-linux-x86_64.AppImage | awk '{ print $1 "  " $2 }' > SHA256SUMS )

# Releases API fixture: only pure desktop-vX.Y.Z tags count; 0.10.0 is the
# newest Desktop release and 0.11.0 is a Core-only tag that must be ignored.
cat > "$FIX/releases.json" <<'EOF'
[
  {"tag_name": "0.11.0"},
  {"tag_name": "desktop-v0.9.0"},
  {"tag_name": "desktop-v0.10.0"},
  {"tag_name": "desktop-v0.10.0-rc1"},
  {"tag_name": "desktop-v0.9"}
]
EOF
cat > "$FIX/empty-releases.json" <<'EOF'
[]
EOF
# The same listing with an older Desktop release only: the second installer
# run that replaces an installed AppImage.
cat > "$FIX/old-releases.json" <<'EOF'
[
  {"tag_name": "0.11.0"},
  {"tag_name": "desktop-v0.2.0"}
]
EOF

# APT repository fixture: the Release probe and the keyring download map onto
# $FIXTURE_APT. APT_DOWN=1 makes every /apt/ URL fail like an unreachable repo.
mkdir -p "$FIX/apt/dists/stable"
printf 'APT fixture Release\n' > "$FIX/apt/dists/stable/Release"
printf 'fake public key bytes\n' > "$FIX/apt/nusashell.gpg"

# Fake install.ps1 the Git Bash handoff downloads from the mirror.
cat > "$FIX/install.ps1" <<'EOF'
# fake install.ps1 fixture
Write-Output 'install.ps1 ran'
EOF

# Stub curl: NUSASHELL_RELEASE_MIRROR points every request at
# http://mirror.test, which this stub maps onto fixture files laid out like
# github.com, plus /apt/ for the APT repository and /install.ps1 for the
# Git Bash handoff. The releases API fixture is selected by $RELEASES_JSON;
# install.sh must never call it on Linux.
cat > "$FIX/bin/curl" <<'EOF'
#!/usr/bin/env bash
out=""
url=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    --output=*) out="${1#--output=}"; shift ;;
    -*) shift ;;
    *) url="$1"; shift ;;
  esac
done
printf '%s\n' "${url:-<none>}" >> "$CURL_LOG"
serve() { # src — copy or cat like curl -o would
  if [ ! -f "$1" ]; then echo "curl stub: missing fixture $1" >&2; exit 22; fi
  if [ "$out" = "/dev/null" ]; then cat "$1" > /dev/null; return 0; fi
  if [ -n "$out" ]; then cp "$1" "$out"; else cat "$1"; fi
}
case "$url" in
  http://mirror.test/install.ps1)
    serve "$FIXTURE_PS1"
    ;;
  http://mirror.test/apt/*)
    [ "${APT_DOWN:-0}" = 1 ] && { echo "curl stub: apt down" >&2; exit 22; }
    serve "$FIXTURE_APT/${url#http://mirror.test/apt/}"
    ;;
  http://mirror.test/repos/*)
    serve "$RELEASES_JSON"
    ;;
  http://mirror.test/jahrulnr/NusaShell/releases/latest/download/*)
    serve "$FIXTURE_CORE/${url##*/latest/download/}"
    ;;
  http://mirror.test/jahrulnr/NusaShell/releases/download/*)
    if [ -n "${SUMS_OVERRIDE:-}" ] && [ "${url##*/}" = SHA256SUMS ]; then
      serve "$SUMS_OVERRIDE"
    else
      serve "$FIXTURE_DL/${url##*/releases/download/}"
    fi
    ;;
  *)
    echo "curl stub: unhandled URL: $url" >&2
    exit 22
    ;;
esac
EOF

# Stub package tools: presence satisfies feasibility, calls get logged.
cat > "$FIX/bin/dpkg" <<'EOF'
#!/usr/bin/env bash
echo "dpkg $*" >> "$DPKG_LOG"
EOF
cat > "$FIX/bin/dpkg-query" <<'EOF'
#!/usr/bin/env bash
echo "dpkg-query $*" >> "$DPKG_QUERY_LOG"
[ "$1" = "-W" ] && printf '0.2.0'
EOF
cat > "$FIX/bin/apt-get" <<'EOF'
#!/usr/bin/env bash
echo "apt-get $*" >> "$APT_LOG"
[ -n "${APT_FAIL_MATCH:-}" ] && case "$*" in *"$APT_FAIL_MATCH"*) exit 1 ;; esac
[ "${APT_EAT_STDIN:-0}" = 1 ] && cat > /dev/null
exit 0
EOF
cat > "$FIX/bin/sudo" <<'EOF'
#!/usr/bin/env bash
echo "sudo $*" >> "$SUDO_LOG"
[ "${SUDO_DENY:-0}" = 1 ] && exit 1
exec "$@"
EOF
# id answers FAKE_ID_U when set (root cases), else the real uid.
cat > "$FIX/bin/id" <<'EOF'
#!/usr/bin/env bash
if [ -n "${FAKE_ID_U:-}" ]; then echo "$FAKE_ID_U"; else exec /usr/bin/id "$@"; fi
EOF
# git, unzip, jq and ffmpeg stand in for the system packages install_tools
# looks for; the package managers log their argv to PM_LOG.
for t in git unzip jq ffmpeg; do
  printf '#!/usr/bin/env bash\nexit 0\n' > "$FIX/bin/$t"
done
for pm in dnf yum pacman apk zypper; do
  printf '#!/usr/bin/env bash\necho "%s $*" >> "$PM_LOG"\nexit "${PM_EXIT:-0}"\n' "$pm" > "$FIX/bin/$pm"
done
# install.sh writes the APT keyring and sources.list as root. These stubs
# redirect writes under /usr and /etc into $FAKE_ROOT so tests never touch
# the host, and log what was asked. Other paths delegate to the real tools.
cat > "$FIX/bin/tee" <<'EOF'
#!/usr/bin/env bash
target="${!#}"
case "$target" in
  /usr/* | /etc/*)
    dest="$FAKE_ROOT$target"
    mkdir -p "$(dirname "$dest")"
    cat > "$dest"
    echo "tee $target" >> "$TEE_LOG"
    ;;
  *) exec /usr/bin/tee "$@" ;;
esac
EOF
cat > "$FIX/bin/chmod" <<'EOF'
#!/usr/bin/env bash
target="${@: -1}"
case "$target" in
  /usr/* | /etc/*) echo "chmod $*" >> "$CHMOD_LOG" ;;
  *) exec /usr/bin/chmod "$@" ;;
esac
EOF
chmod +x "$FIX/bin/"*

# realbin holds links to the real tools install.sh and the stubs call, so a
# test PATH can drop /usr/bin entirely and keep git, unzip, jq, ffmpeg and every
# package manager out. Package-manager stubs live in $FIX/bin and are linked
# per case.
REALBIN=$FIX/realbin
mkdir -p "$REALBIN"
for tool in bash env true mktemp mkdir rm cat cp mv sha256sum python3 sed grep sort tail seq dirname ls tr wc; do
  src=$(type -P "$tool") && ln -sf "$src" "$REALBIN/$tool"
done

# os-release fixtures for package_manager: ID and ID_LIKE pick the manager.
mkdir -p "$FIX/os"
printf 'ID=debian\n' > "$FIX/os/debian"
printf 'ID=ubuntu\nID_LIKE=debian\n' > "$FIX/os/ubuntu"
printf 'ID=linuxmint\nID_LIKE="ubuntu debian"\n' > "$FIX/os/linuxmint"
printf 'ID=fedora\n' > "$FIX/os/fedora"
printf 'ID=rocky\nID_LIKE="rhel centos fedora"\n' > "$FIX/os/rocky"
printf 'ID=arch\n' > "$FIX/os/arch"
printf 'ID=manjaro\nID_LIKE=arch\n' > "$FIX/os/manjaro"
printf 'ID=alpine\n' > "$FIX/os/alpine"
printf 'ID=opensuse-tumbleweed\nID_LIKE="opensuse suse"\n' > "$FIX/os/opensuse-tumbleweed"
printf 'ID=foobar\n' > "$FIX/os/unknown"

# macOS stubs: uname and launchctl steer the platform gates, ditto "unpacks"
# the fake zip into a marker app, pgrep reads a state file, osascript records
# its call and flips that state unless OSASCRIPT_QUIT=0, and sleep is a
# no-op so the quit wait does not really wait.
cat > "$FIX/bin/uname" <<'EOF'
#!/usr/bin/env bash
case "$1" in
  -s) echo "${FAKE_UNAME_S:-Linux}" ;;
  -m) echo "${FAKE_UNAME_M:-x86_64}" ;;
  *) echo "${FAKE_UNAME_S:-Linux}" ;;
esac
EOF
cat > "$FIX/bin/launchctl" <<'EOF'
#!/usr/bin/env bash
if [ "$1" = managername ]; then echo "${FAKE_MANAGERNAME:-Background}"; fi
exit 0
EOF
cat > "$FIX/bin/ditto" <<'EOF'
#!/usr/bin/env bash
echo "ditto $*" >> "$DITTO_LOG"
dir="${!#}"
mkdir -p "$dir/NusaShell.app/Contents"
echo new > "$dir/NusaShell.app/Contents/marker"
EOF
cat > "$FIX/bin/pgrep" <<'EOF'
#!/usr/bin/env bash
[ "$(cat "$PGREP_STATE" 2>/dev/null)" = running ]
EOF
cat > "$FIX/bin/osascript" <<'EOF'
#!/usr/bin/env bash
echo "osascript $*" >> "$OSASCRIPT_LOG"
if [ "${OSASCRIPT_QUIT:-1}" = 1 ]; then echo stopped > "$PGREP_STATE"; fi
exit 0
EOF
cat > "$FIX/bin/sleep" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
chmod +x "$FIX/bin/uname" "$FIX/bin/launchctl" "$FIX/bin/ditto" "$FIX/bin/pgrep" "$FIX/bin/osascript" "$FIX/bin/sleep"

# AppImage-route stubs: ldd prints $LDD_OUT (empty means nothing missing),
# the menu cache refreshers log their call and fail when CACHE_FAIL=1, and
# mv logs its calls, failing the MV_FAIL_CALL-th one for the swap case.
cat > "$FIX/bin/ldd" <<'EOF'
#!/usr/bin/env bash
[ -z "${LDD_OUT:-}" ] || cat "$LDD_OUT"
exit 0
EOF
cat > "$FIX/bin/gtk-update-icon-cache" <<'EOF'
#!/usr/bin/env bash
echo "gtk-update-icon-cache $*" >> "$CACHE_LOG"
[ "${CACHE_FAIL:-0}" = 1 ] && exit 1
exit 0
EOF
cat > "$FIX/bin/update-desktop-database" <<'EOF'
#!/usr/bin/env bash
echo "update-desktop-database $*" >> "$CACHE_LOG"
[ "${CACHE_FAIL:-0}" = 1 ] && exit 1
exit 0
EOF
cat > "$FIX/bin/mv" <<'EOF'
#!/usr/bin/env bash
echo "mv $*" >> "$MV_LOG"
if [ -n "${MV_FAIL_CALL:-}" ] && [ "$(wc -l < "$MV_LOG")" = "$MV_FAIL_CALL" ]; then
  exit 1
fi
exec /usr/bin/mv "$@"
EOF
chmod +x "$FIX/bin/ldd" "$FIX/bin/gtk-update-icon-cache" "$FIX/bin/update-desktop-database" "$FIX/bin/mv"

# Git Bash stubs: powershell.exe records its arguments and exits with
# PS_EXIT; cygpath answers a fixed Windows path for -w.
cat > "$FIX/bin/powershell.exe" <<'EOF'
#!/usr/bin/env bash
echo "powershell.exe $*" >> "$PS_LOG"
exit "${PS_EXIT:-0}"
EOF
cat > "$FIX/bin/cygpath" <<'EOF'
#!/usr/bin/env bash
if [ "$1" = "-w" ]; then echo 'C:\nusashell-test\install.ps1'; exit 0; fi
exit 1
EOF
chmod +x "$FIX/bin/powershell.exe" "$FIX/bin/cygpath"

# pty driver for the prompt cases: a fresh pty per run so /dev/tty works.
cat > "$FIX/pty_run.py" <<'PYEOF'
#!/usr/bin/env python3
"""pty_run.py INPUT|- CMD [ARGS...]

Runs CMD on a fresh pty so /dev/tty works inside it. INPUT is a file whose
bytes are written to the master after a short delay; '-' hangs the master up
at once so the child's tty reads see EOF. Child output goes to stdout; the
exit code is the child's.
"""
import os
import pty
import select
import signal
import sys
import time


def main():
    inp, cmd = sys.argv[1], sys.argv[2:]
    pid, fd = pty.fork()
    if pid == 0:
        os.execvp(cmd[0], cmd)
    out = bytearray()
    time.sleep(0.4)
    eof = inp == "-"
    if eof:
        # Let the prompt print, capture it, then hang up: slave-side reads
        # then see EOF/EIO.
        end = time.time() + 0.6
        while time.time() < end:
            r, _, _ = select.select([fd], [], [], 0.1)
            if not r:
                continue
            try:
                chunk = os.read(fd, 65536)
            except OSError:
                break
            if not chunk:
                break
            out.extend(chunk)
        try:
            os.close(fd)
        except OSError:
            pass
        fd = -1
    else:
        data = open(inp, "rb").read() if os.path.exists(inp) else b""
        if data:
            try:
                os.write(fd, data)
            except OSError:
                pass
        time.sleep(0.4)

    status = None
    deadline = time.time() + 20
    while time.time() < deadline:
        if fd >= 0:
            r, _, _ = select.select([fd], [], [], 0.2)
            if r:
                try:
                    chunk = os.read(fd, 65536)
                    if chunk:
                        out.extend(chunk)
                except OSError:
                    pass
        wpid, sts = os.waitpid(pid, os.WNOHANG)
        if wpid == pid:
            status = sts
            break
    if status is None:
        try:
            os.kill(pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
        _, status = os.waitpid(pid, 0)
        sys.stderr.write("pty_run: child timed out and was killed\n")

    if fd >= 0:
        end = time.time() + 0.3
        while time.time() < end:
            r, _, _ = select.select([fd], [], [], 0.05)
            if not r:
                break
            try:
                chunk = os.read(fd, 65536)
            except OSError:
                break
            if not chunk:
                break
            out.extend(chunk)
        try:
            os.close(fd)
        except OSError:
            pass

    sys.stdout.buffer.write(bytes(out))
    if status is None:
        return 124
    return os.waitstatus_to_exitcode(status)


sys.exit(main())
PYEOF
chmod +x "$FIX/pty_run.py"

BASE_ENV=(
  "HOME=$WORK/home"
  "PATH=$FIX/bin:/usr/bin:/bin"
  "CURL_LOG=$WORK/curl.log"
  "FIXTURE_CORE=$FIX/core"
  "FIXTURE_APT=$FIX/apt"
  "FIXTURE_DL=$FIX/desktop"
  "FIXTURE_PS1=$FIX/install.ps1"
  "PS_LOG=$WORK/ps.log"
  "FAKE_ROOT=$WORK/fakeroot"
  "SERVE_INSTALL_LOG=$WORK/serve.log"
  "APT_LOG=$WORK/apt.log"
  "SUDO_LOG=$WORK/sudo.log"
  "PM_LOG=$WORK/pm.log"
  "DPKG_LOG=$WORK/dpkg.log"
  "DPKG_QUERY_LOG=$WORK/dpkg-query.log"
  "TEE_LOG=$WORK/tee.log"
  "CHMOD_LOG=$WORK/chmod.log"
  "NUSASHELL_RELEASE_MIRROR=http://mirror.test"
  "RELEASES_JSON=$FIX/releases.json"
  "PGREP_STATE=$WORK/pgrep.state"
  "OSASCRIPT_LOG=$WORK/osascript.log"
  "DITTO_LOG=$WORK/ditto.log"
  "MV_LOG=$WORK/mv.log"
  "CACHE_LOG=$WORK/cache.log"
)

# macOS environment: Darwin arm64 in an Aqua login session by default;
# individual cases override FAKE_UNAME_M or FAKE_MANAGERNAME.
MAC_ENV=(
  "FAKE_UNAME_S=Darwin"
  "FAKE_UNAME_M=arm64"
  "FAKE_MANAGERNAME=Aqua"
)

reset_logs() {
  : > "$WORK/curl.log"
  : > "$WORK/serve.log"
  : > "$WORK/apt.log"
  : > "$WORK/sudo.log"
  : > "$WORK/pm.log"
  : > "$WORK/dpkg.log"
  : > "$WORK/dpkg-query.log"
  : > "$WORK/tee.log"
  : > "$WORK/chmod.log"
  : > "$WORK/pgrep.state"
  : > "$WORK/osascript.log"
  : > "$WORK/ditto.log"
  : > "$WORK/ps.log"
  : > "$WORK/mv.log"
  : > "$WORK/cache.log"
  rm -rf "$WORK/home/Applications"
}

echo "== flag parsing =="
reset_logs
out=$(env "${BASE_ENV[@]}" bash "$INSTALL" --desktop --no-desktop 2>&1); code=$?
expect_eq "both flags: exit 1" 1 "$code"
expect_has "both flags: message" "$out" "use only one of --desktop or --no-desktop"
expect_eq "both flags: nothing downloaded" "" "$(file_text "$WORK/curl.log")"

out=$(env "${BASE_ENV[@]}" bash "$INSTALL" --no-desktop --desktop 2>&1); code=$?
expect_eq "flags reversed: exit 1" 1 "$code"
expect_has "flags reversed: message" "$out" "use only one of --desktop or --no-desktop"

echo "== --desktop feasibility =="
reset_logs
out=$(env -u DISPLAY -u WAYLAND_DISPLAY "${BASE_ENV[@]}" bash "$INSTALL" --desktop 2>&1); code=$?
expect_eq "--desktop headless: exit 1" 1 "$code"
expect_has "--desktop headless: message" "$out" "--desktop needs a graphical session (DISPLAY or WAYLAND_DISPLAY is not set)"
expect_eq "--desktop headless: nothing downloaded" "" "$(file_text "$WORK/curl.log")"

reset_logs
out=$(env "DISPLAY=" "WAYLAND_DISPLAY=" "${BASE_ENV[@]}" bash "$INSTALL" --desktop 2>&1); code=$?
expect_eq "--desktop empty env: exit 1" 1 "$code"
expect_has "--desktop empty env: message" "$out" "--desktop needs a graphical session"

echo "== --no-desktop: Core only, Desktop never fetched =="
reset_logs
cat > "$FIX/bin/awk" <<'EOF'
#!/bin/sh
echo 'awk unavailable in this fixture' >&2
exit 127
EOF
chmod +x "$FIX/bin/awk"
out=$(setsid env "DISPLAY=:99" "${BASE_ENV[@]}" bash "$INSTALL" --no-desktop --no-service 2>&1); code=$?
rm "$FIX/bin/awk"
expect_eq "--no-desktop: exit 0" 0 "$code"
expect_has "--no-desktop: core downloaded" "$out" "nusashell install: downloading nusashell-linux-amd64"
expect_has "--no-desktop: serve args forwarded without flag" "$(file_text "$WORK/serve.log")" "serve install --no-service"
expect_lacks "--no-desktop: no serve shortcut" "$(file_text "$WORK/serve.log")" "serve shortcut"
expect_lacks "--no-desktop: no releases API call" "$(file_text "$WORK/curl.log")" "/repos/"
expect_lacks "--no-desktop: no desktop download" "$(file_text "$WORK/curl.log")" "desktop-v0.2.0"
expect_lacks "--no-desktop: no apt repo probe" "$(file_text "$WORK/curl.log")" "/apt/"
expect_eq "--no-desktop: no apt call" "" "$(file_text "$WORK/apt.log")"

echo "== no flag, no tty: Core only + skip note =="
reset_logs
out=$(setsid env "DISPLAY=:99" "${BASE_ENV[@]}" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "no-tty: exit 0" 0 "$code"
expect_has "no-tty: skip note" "$out" "NusaShell Desktop skipped (no graphical session or no terminal). Re-run with --desktop when one is available."
expect_lacks "no-tty: no prompt shown" "$out" "Do you want desktop app?"
expect_eq "no-tty: no apt call" "" "$(file_text "$WORK/apt.log")"
expect_has "no-tty: serve args forwarded" "$(file_text "$WORK/serve.log")" "serve install --no-service"
expect_lacks "no-tty: no serve shortcut" "$(file_text "$WORK/serve.log")" "serve shortcut"

echo "== no flag, headless: Core only + skip note =="
reset_logs
out=$(setsid env -u DISPLAY -u WAYLAND_DISPLAY "${BASE_ENV[@]}" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "headless: exit 0" 0 "$code"
expect_has "headless: skip note" "$out" "NusaShell Desktop skipped"
expect_eq "headless: no apt call" "" "$(file_text "$WORK/apt.log")"
expect_lacks "headless: no serve shortcut" "$(file_text "$WORK/serve.log")" "serve shortcut"

echo "== prompt answers =="
printf 'y\n' > "$WORK/in_y"
printf '\n' > "$WORK/in_enter"
printf 'n\n' > "$WORK/in_n"
printf 'idk\ny\n' > "$WORK/in_bad_y"
# Ctrl-D on the tty line discipline: the prompt's read sees EOF.
printf '\x04' > "$WORK/in_eof"

reset_logs
out=$(env "DISPLAY=:99" "${BASE_ENV[@]}" python3 "$FIX/pty_run.py" "$WORK/in_y" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "prompt y: exit 0" 0 "$code"
expect_has "prompt y: prompt text" "$out" "Do you want desktop app? [y/n, default: y]: "
expect_has "prompt y: installed line" "$out" "NusaShell Desktop 0.2.0 installed."
expect_has "prompt y: apt ran" "$(file_text "$WORK/apt.log")" "apt-get install -y nusashell-desktop"
expect_has "prompt y: sources.list verbatim" "$(file_text "$WORK/fakeroot/etc/apt/sources.list.d/nusashell.list")" "deb [arch=amd64 signed-by=/usr/share/keyrings/nusashell.gpg] http://mirror.test/apt stable main"
expect_has "prompt y: keyring written" "$(file_text "$WORK/fakeroot/usr/share/keyrings/nusashell.gpg")" "fake public key bytes"
expect_has "prompt y: keyring chmod" "$(file_text "$WORK/chmod.log")" "chmod 644 /usr/share/keyrings/nusashell.gpg"
expect_has "prompt y: serve shortcut ran" "$(file_text "$WORK/serve.log")" "serve shortcut"

reset_logs
out=$(env "DISPLAY=:99" "${BASE_ENV[@]}" python3 "$FIX/pty_run.py" "$WORK/in_enter" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "prompt Enter: exit 0" 0 "$code"
expect_has "prompt Enter: installed line" "$out" "NusaShell Desktop 0.2.0 installed."
expect_has "prompt Enter: apt ran" "$(file_text "$WORK/apt.log")" "apt-get install -y nusashell-desktop"
expect_has "prompt Enter: serve shortcut ran" "$(file_text "$WORK/serve.log")" "serve shortcut"

reset_logs
out=$(env "DISPLAY=:99" "${BASE_ENV[@]}" python3 "$FIX/pty_run.py" "$WORK/in_n" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "prompt n: exit 0" 0 "$code"
expect_has "prompt n: prompt shown" "$out" "Do you want desktop app?"
expect_eq "prompt n: no apt call" "" "$(file_text "$WORK/apt.log")"
expect_lacks "prompt n: no installed line" "$out" "installed."
expect_has "prompt n: core still installed" "$(file_text "$WORK/serve.log")" "serve install --no-service"
expect_lacks "prompt n: no serve shortcut" "$(file_text "$WORK/serve.log")" "serve shortcut"

reset_logs
out=$(env "DISPLAY=:99" "${BASE_ENV[@]}" python3 "$FIX/pty_run.py" "$WORK/in_bad_y" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "prompt invalid-then-y: exit 0" 0 "$code"
expect_has "prompt invalid-then-y: invalid msg" "$out" "Please answer y or n."
expect_has "prompt invalid-then-y: reprompted" "$out" "Do you want desktop app? [y/n, default: y]: "
expect_has "prompt invalid-then-y: installed" "$out" "NusaShell Desktop 0.2.0 installed."
expect_has "prompt invalid-then-y: apt ran" "$(file_text "$WORK/apt.log")" "apt-get install -y nusashell-desktop"
expect_has "prompt invalid-then-y: serve shortcut ran" "$(file_text "$WORK/serve.log")" "serve shortcut"

reset_logs
out=$(env "DISPLAY=:99" "${BASE_ENV[@]}" python3 "$FIX/pty_run.py" "$WORK/in_eof" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "prompt EOF: exit 0" 0 "$code"
expect_has "prompt EOF: prompt was offered" "$out" "Do you want desktop app?"
expect_eq "prompt EOF: treated as no, no apt" "" "$(file_text "$WORK/apt.log")"
expect_lacks "prompt EOF: no installed line" "$out" "installed."
expect_lacks "prompt EOF: no serve shortcut" "$(file_text "$WORK/serve.log")" "serve shortcut"

echo "== --desktop forced install =="
reset_logs
out=$(env "DISPLAY=:99" "${BASE_ENV[@]}" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "--desktop: exit 0" 0 "$code"
expect_lacks "--desktop: no prompt" "$out" "Do you want desktop app?"
expect_has "--desktop: installed line" "$out" "NusaShell Desktop 0.2.0 installed."
expect_has "--desktop: apt update ran" "$(file_text "$WORK/apt.log")" "apt-get update -o Dir::Etc::sourcelist=sources.list.d/nusashell.list"
expect_has "--desktop: apt install ran" "$(file_text "$WORK/apt.log")" "apt-get install -y nusashell-desktop"
expect_has "--desktop: sources.list verbatim" "$(file_text "$WORK/fakeroot/etc/apt/sources.list.d/nusashell.list")" "deb [arch=amd64 signed-by=/usr/share/keyrings/nusashell.gpg] http://mirror.test/apt stable main"
expect_lacks "--desktop: releases API never called" "$(file_text "$WORK/curl.log")" "/repos/"
expect_has "--desktop: serve args forwarded" "$(file_text "$WORK/serve.log")" "serve install --no-service"
expect_has "--desktop: serve shortcut ran" "$(file_text "$WORK/serve.log")" "serve shortcut"

echo "== --desktop: unreachable APT Release =="
reset_logs
out=$(env "DISPLAY=:99" "APT_DOWN=1" "${BASE_ENV[@]}" bash "$INSTALL" --desktop 2>&1); code=$?
expect_eq "--desktop apt down: exit 1" 1 "$code"
expect_has "--desktop apt down: message" "$out" "--desktop: no NusaShell Desktop release is published"
expect_eq "--desktop apt down: nothing downloaded" "" "$(file_text "$WORK/curl.log" | grep -v '/apt/')"

echo "== no flag, APT Release unreachable: no offer, Core only =="
reset_logs
out=$(env "DISPLAY=:99" "APT_DOWN=1" "${BASE_ENV[@]}" python3 "$FIX/pty_run.py" "$WORK/in_y" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "apt down no-flag: exit 0" 0 "$code"
expect_lacks "apt down no-flag: no prompt" "$out" "Do you want desktop app?"
expect_eq "apt down no-flag: no apt call" "" "$(file_text "$WORK/apt.log")"
expect_lacks "apt down no-flag: no serve shortcut" "$(file_text "$WORK/serve.log")" "serve shortcut"

echo "== serve shortcut failure warns but install succeeds =="
reset_logs
out=$(env "DISPLAY=:99" "SERVE_SHORTCUT_FAIL=1" "${BASE_ENV[@]}" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "shortcut fail: exit 0" 0 "$code"
expect_has "shortcut fail: warning" "$out" "nusashell install: could not update the launcher entry; run: nusashell serve shortcut"
expect_has "shortcut fail: desktop installed" "$out" "NusaShell Desktop 0.2.0 installed."

echo "== macOS Desktop offer =="

# D1: Darwin arm64, Aqua, tty, Enter → installs desktop-v0.10.0 arm64 zip.
reset_logs
out=$(env "${MAC_ENV[@]}" "${BASE_ENV[@]}" python3 "$FIX/pty_run.py" "$WORK/in_enter" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "D1 mac Enter: exit 0" 0 "$code"
expect_has "D1 mac Enter: arm64 zip downloaded" "$(file_text "$WORK/curl.log")" "releases/download/desktop-v0.10.0/NusaShell-Desktop-0.10.0-mac-arm64.zip"
expect_eq "D1 mac Enter: app marker new" "new" "$(file_text "$WORK/home/Applications/NusaShell.app/Contents/marker")"
expect_has "D1 mac Enter: installed line" "$out" "NusaShell Desktop 0.10.0 installed."
expect_has "D1 mac Enter: serve shortcut ran" "$(file_text "$WORK/serve.log")" "serve shortcut"
expect_has "D1 mac Enter: ditto unpacked" "$(file_text "$WORK/ditto.log")" "NusaShell-Desktop-0.10.0-mac-arm64.zip"

# D2: Darwin x86_64 → the x64 zip asset.
reset_logs
out=$(env "${MAC_ENV[@]}" "FAKE_UNAME_M=x86_64" "${BASE_ENV[@]}" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "D2 mac x64: exit 0" 0 "$code"
expect_has "D2 mac x64: x64 zip downloaded" "$(file_text "$WORK/curl.log")" "releases/download/desktop-v0.10.0/NusaShell-Desktop-0.10.0-mac-x64.zip"
expect_lacks "D2 mac x64: no arm64 zip" "$(file_text "$WORK/curl.log")" "mac-arm64.zip"
expect_eq "D2 mac x64: app marker new" "new" "$(file_text "$WORK/home/Applications/NusaShell.app/Contents/marker")"

# D3: Background session, no flag → skip line, no zip download.
reset_logs
out=$(env "${MAC_ENV[@]}" "FAKE_MANAGERNAME=Background" "${BASE_ENV[@]}" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "D3 mac background: exit 0" 0 "$code"
expect_has "D3 mac background: skip line" "$out" "NusaShell Desktop skipped (no graphical session or no terminal). Re-run with --desktop when one is available."
expect_lacks "D3 mac background: no prompt" "$out" "Do you want desktop app?"
expect_lacks "D3 mac background: no zip download" "$(file_text "$WORK/curl.log")" "releases/download/"
expect_eq "D3 mac background: no app" "" "$(file_text "$WORK/home/Applications/NusaShell.app/Contents/marker")"

# D4: --desktop with Background → dies before Core is touched.
reset_logs
out=$(env "${MAC_ENV[@]}" "FAKE_MANAGERNAME=Background" "${BASE_ENV[@]}" bash "$INSTALL" --desktop 2>&1); code=$?
expect_eq "D4 mac --desktop background: exit 1" 1 "$code"
expect_has "D4 mac --desktop background: message" "$out" "--desktop needs a macOS login session (launchctl managername is not Aqua)"
expect_eq "D4 mac --desktop background: nothing downloaded" "" "$(file_text "$WORK/curl.log")"

# D5: --desktop, Aqua, empty release listing → dies before Core.
reset_logs
out=$(env "${MAC_ENV[@]}" "${BASE_ENV[@]}" "RELEASES_JSON=$FIX/empty-releases.json" bash "$INSTALL" --desktop 2>&1); code=$?
expect_eq "D5 mac --desktop empty: exit 1" 1 "$code"
expect_has "D5 mac --desktop empty: message" "$out" "--desktop: no NusaShell Desktop release is published"
expect_lacks "D5 mac --desktop empty: core not downloaded" "$(file_text "$WORK/curl.log")" "latest/download"

# D6: checksum mismatch → Desktop install failed, Core kept, exit 1.
printf '0000000000000000000000000000000000000000000000000000000000000000  NusaShell-Desktop-0.10.0-mac-arm64.zip\n' > "$WORK/bad-sums"
reset_logs
out=$(env "${MAC_ENV[@]}" "${BASE_ENV[@]}" "SUMS_OVERRIDE=$WORK/bad-sums" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "D6 mac checksum: exit 1" 1 "$code"
expect_has "D6 mac checksum: message" "$out" "Desktop install failed: checksum mismatch for NusaShell-Desktop-0.10.0-mac-arm64.zip"
expect_has "D6 mac checksum: core kept" "$out" "NusaShell Core is installed; Desktop was not."
expect_eq "D6 mac checksum: no app" "" "$(file_text "$WORK/home/Applications/NusaShell.app/Contents/marker")"

# D7: Aqua but no tty, no flag → skip line.
reset_logs
out=$(setsid env "${MAC_ENV[@]}" "${BASE_ENV[@]}" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "D7 mac no-tty: exit 0" 0 "$code"
expect_has "D7 mac no-tty: skip line" "$out" "NusaShell Desktop skipped (no graphical session or no terminal). Re-run with --desktop when one is available."
expect_lacks "D7 mac no-tty: no prompt" "$out" "Do you want desktop app?"
expect_lacks "D7 mac no-tty: no zip download" "$(file_text "$WORK/curl.log")" "releases/download/"

# D8: existing app with marker "old" → replaced by "new".
reset_logs
mkdir -p "$WORK/home/Applications/NusaShell.app/Contents"
echo old > "$WORK/home/Applications/NusaShell.app/Contents/marker"
out=$(env "${MAC_ENV[@]}" "${BASE_ENV[@]}" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "D8 mac replace: exit 0" 0 "$code"
expect_eq "D8 mac replace: marker new" "new" "$(file_text "$WORK/home/Applications/NusaShell.app/Contents/marker")"

# D9a: app running, quits after osascript → osascript once, app replaced.
reset_logs
mkdir -p "$WORK/home/Applications/NusaShell.app/Contents"
echo old > "$WORK/home/Applications/NusaShell.app/Contents/marker"
echo running > "$WORK/pgrep.state"
out=$(env "${MAC_ENV[@]}" "${BASE_ENV[@]}" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "D9a mac quits: exit 0" 0 "$code"
expect_eq "D9a mac quits: osascript once" "1" "$(wc -l < "$WORK/osascript.log")"
expect_has "D9a mac quits: bundle id" "$(file_text "$WORK/osascript.log")" "com.jahrulnr.nusashell"
expect_eq "D9a mac quits: marker new" "new" "$(file_text "$WORK/home/Applications/NusaShell.app/Contents/marker")"

# D9b: app running and never quits → fail, old app stays.
reset_logs
mkdir -p "$WORK/home/Applications/NusaShell.app/Contents"
echo old > "$WORK/home/Applications/NusaShell.app/Contents/marker"
echo running > "$WORK/pgrep.state"
out=$(env "${MAC_ENV[@]}" "${BASE_ENV[@]}" "OSASCRIPT_QUIT=0" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "D9b mac stuck: exit 1" 1 "$code"
expect_has "D9b mac stuck: message" "$out" "Desktop install failed: NusaShell Desktop is running; quit it and re-run the installer"
expect_has "D9b mac stuck: core kept" "$out" "NusaShell Core is installed; Desktop was not."
expect_eq "D9b mac stuck: marker stays old" "old" "$(file_text "$WORK/home/Applications/NusaShell.app/Contents/marker")"

# D10: 'n' answer on darwin → no download, exit 0.
reset_logs
out=$(env "${MAC_ENV[@]}" "${BASE_ENV[@]}" python3 "$FIX/pty_run.py" "$WORK/in_n" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "D10 mac prompt n: exit 0" 0 "$code"
expect_has "D10 mac prompt n: prompt shown" "$out" "Do you want desktop app?"
expect_lacks "D10 mac prompt n: no zip" "$(file_text "$WORK/curl.log")" "releases/download/"
expect_lacks "D10 mac prompt n: no serve shortcut" "$(file_text "$WORK/serve.log")" "serve shortcut"

# D11: empty listing, no flag → no prompt, no skip line, Core only.
reset_logs
out=$(env "${MAC_ENV[@]}" "${BASE_ENV[@]}" "RELEASES_JSON=$FIX/empty-releases.json" python3 "$FIX/pty_run.py" "$WORK/in_y" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "D11 mac empty no-flag: exit 0" 0 "$code"
expect_lacks "D11 mac empty no-flag: no prompt" "$out" "Do you want desktop app?"
expect_lacks "D11 mac empty no-flag: no skip" "$out" "NusaShell Desktop skipped"
expect_lacks "D11 mac empty no-flag: no zip" "$(file_text "$WORK/curl.log")" "releases/download/"
expect_has "D11 mac empty no-flag: core ran" "$(file_text "$WORK/serve.log")" "serve install --no-service"

echo "== Git Bash hands over to install.ps1 =="

# G1: plain run fetches install.ps1 from the mirror and calls powershell.exe
# once with ReadAllText and no switches; the core asset is never downloaded.
reset_logs
out=$(env "FAKE_UNAME_S=MINGW64_NT-10.0-26100" "${BASE_ENV[@]}" bash "$INSTALL" 2>&1); code=$?
expect_eq "mingw plain: exit 0" 0 "$code"
expect_has "mingw plain: install.ps1 fetched" "$(file_text "$WORK/curl.log")" "install.ps1"
expect_eq "mingw plain: powershell called once" "1" "$(grep -c . "$WORK/ps.log" || true)"
expect_has "mingw plain: ReadAllText block" "$(file_text "$WORK/ps.log")" "ReadAllText"
expect_lacks "mingw plain: no -NoService" "$(file_text "$WORK/ps.log")" "-NoService"
expect_lacks "mingw plain: no -NoMigrate" "$(file_text "$WORK/ps.log")" "-NoMigrate"
expect_lacks "mingw plain: no -Desktop" "$(file_text "$WORK/ps.log")" "-Desktop"
expect_lacks "mingw plain: no -NoDesktop" "$(file_text "$WORK/ps.log")" "-NoDesktop"
expect_lacks "mingw plain: core asset never downloaded" "$(file_text "$WORK/curl.log")" "latest/download"
expect_eq "mingw plain: nothing else served" "1" "$(wc -l < "$WORK/curl.log" | tr -d ' ')"

# G2: --no-service --no-migrate --no-desktop become the three switches.
reset_logs
out=$(env "FAKE_UNAME_S=MINGW64_NT-10.0-26100" "${BASE_ENV[@]}" bash "$INSTALL" --no-service --no-migrate --no-desktop 2>&1); code=$?
expect_eq "mingw flags: exit 0" 0 "$code"
expect_eq "mingw flags: powershell called once" "1" "$(grep -c . "$WORK/ps.log" || true)"
expect_has "mingw flags: -NoService" "$(file_text "$WORK/ps.log")" "-NoService"
expect_has "mingw flags: -NoMigrate" "$(file_text "$WORK/ps.log")" "-NoMigrate"
expect_has "mingw flags: -NoDesktop" "$(file_text "$WORK/ps.log")" "-NoDesktop"
expect_lacks "mingw flags: no -Desktop" "$(file_text "$WORK/ps.log")" " -Desktop"
expect_lacks "mingw flags: core asset never downloaded" "$(file_text "$WORK/curl.log")" "latest/download"

# G3: an unknown argument dies before any download.
reset_logs
out=$(env "FAKE_UNAME_S=MINGW64_NT-10.0-26100" "${BASE_ENV[@]}" bash "$INSTALL" --foo 2>&1); code=$?
expect_eq "mingw --foo: exit 1" 1 "$code"
expect_has "mingw --foo: message" "$out" "not supported on Windows: --foo"
expect_eq "mingw --foo: nothing downloaded" "" "$(file_text "$WORK/curl.log")"
expect_eq "mingw --foo: powershell not called" "" "$(file_text "$WORK/ps.log")"

# G4: powershell.exe exiting 7 makes install.sh exit 7.
reset_logs
out=$(env "FAKE_UNAME_S=MINGW64_NT-10.0-26100" "PS_EXIT=7" "${BASE_ENV[@]}" bash "$INSTALL" 2>&1); code=$?
expect_eq "mingw ps exit 7: exit 7" 7 "$code"
expect_eq "mingw ps exit 7: powershell called once" "1" "$(grep -c . "$WORK/ps.log" || true)"
expect_lacks "mingw ps exit 7: core asset never downloaded" "$(file_text "$WORK/curl.log")" "latest/download"

# mkcase DIR EXCLUDE... links every stub but the excluded names into DIR, so
# a case gets exactly the tools it wants on PATH (with $REALBIN for the real
# ones). install_tools cases run with PATH=$CB:$REALBIN — no /usr/bin, so no
# real git, unzip, jq, ffmpeg or package manager can leak in.
mkcase() {
  local dir=$1 f b; shift
  mkdir -p "$dir"
  for f in "$FIX/bin/"*; do
    b=${f##*/}
    case " $* " in *" $b "*) continue ;; esac
    ln -sf "$f" "$dir/$b"
  done
}

echo "== install_tools: system packages =="

printf 'y\nn\n' > "$WORK/in_tools_y"
printf '\nn\n' > "$WORK/in_tools_enter"
printf 'n\nn\n' > "$WORK/in_tools_n"

# T1: everything present — the default stubs satisfy all four tools, so
# install_tools returns before it looks for a package manager or sudo.
reset_logs
out=$(setsid env "DISPLAY=:99" "${BASE_ENV[@]}" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "tools all present: exit 0" 0 "$code"
expect_lacks "tools all present: no list" "$out" "Some NusaShell features"
expect_eq "tools all present: no apt" "" "$(file_text "$WORK/apt.log")"
expect_eq "tools all present: no pm" "" "$(file_text "$WORK/pm.log")"
expect_eq "tools all present: no sudo" "" "$(file_text "$WORK/sudo.log")"

# T2a: user with a terminal answers y — the list names all four, apt-get
# update runs, then git+unzip+jq, then ffmpeg as its own step; the Desktop
# offer still follows and 'n' keeps Core only.
CB=$WORK/c2a; mkcase "$CB" git unzip jq ffmpeg dnf yum pacman apk zypper
reset_logs
out=$(env "DISPLAY=:99" "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" python3 "$FIX/pty_run.py" "$WORK/in_tools_y" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "tools y: exit 0" 0 "$code"
expect_has "tools y: list header" "$out" "Some NusaShell features need packages this machine does not have:"
expect_has "tools y: git line" "$out" "git      projects and plugins"
expect_has "tools y: unzip line" "$out" "unzip    installing Kiro CLI"
expect_has "tools y: jq line" "$out" "jq       agents reading JSON files"
expect_has "tools y: ffmpeg line" "$out" "ffmpeg   offline voice input (a large download)"
expect_has "tools y: question" "$out" "Install now with apt-get?"
expect_has "tools y: apt update" "$(file_text "$WORK/apt.log")" "apt-get update"
expect_has "tools y: base install" "$(file_text "$WORK/apt.log")" "apt-get install -y git unzip jq"
expect_has "tools y: media install" "$(file_text "$WORK/apt.log")" "apt-get install -y ffmpeg"
expect_has "tools y: desktop offer follows" "$out" "Do you want desktop app?"
expect_lacks "tools y: no desktop install" "$(file_text "$WORK/apt.log")" "nusashell-desktop"
expect_has "tools y: core installed" "$(file_text "$WORK/serve.log")" "serve install --no-service"

# T2b: Enter means yes too.
CB=$WORK/c2b; mkcase "$CB" git unzip jq ffmpeg dnf yum pacman apk zypper
reset_logs
out=$(env "DISPLAY=:99" "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" python3 "$FIX/pty_run.py" "$WORK/in_tools_enter" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "tools Enter: exit 0" 0 "$code"
expect_has "tools Enter: base install" "$(file_text "$WORK/apt.log")" "apt-get install -y git unzip jq"
expect_has "tools Enter: media install" "$(file_text "$WORK/apt.log")" "apt-get install -y ffmpeg"

# T3: answer n — nothing is installed, exit 0, the Desktop offer still runs.
CB=$WORK/c3; mkcase "$CB" git unzip jq ffmpeg dnf yum pacman apk zypper
reset_logs
out=$(env "DISPLAY=:99" "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" python3 "$FIX/pty_run.py" "$WORK/in_tools_n" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "tools n: exit 0" 0 "$code"
expect_eq "tools n: no apt" "" "$(file_text "$WORK/apt.log")"
expect_eq "tools n: no sudo" "" "$(file_text "$WORK/sudo.log")"
expect_has "tools n: question asked" "$out" "Install now with apt-get?"
expect_has "tools n: desktop offer follows" "$out" "Do you want desktop app?"
expect_has "tools n: core installed" "$(file_text "$WORK/serve.log")" "serve install --no-service"

# T4: the terminal closes without an answer — same as n. --no-desktop keeps
# the Desktop question out so the single EOF lands on the tools question.
CB=$WORK/c4; mkcase "$CB" git unzip jq ffmpeg dnf yum pacman apk zypper
reset_logs
out=$(env "DISPLAY=:99" "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" python3 "$FIX/pty_run.py" "$WORK/in_eof" bash "$INSTALL" --no-service --no-desktop 2>&1); code=$?
expect_eq "tools EOF: exit 0" 0 "$code"
expect_eq "tools EOF: no apt" "" "$(file_text "$WORK/apt.log")"
expect_eq "tools EOF: no sudo" "" "$(file_text "$WORK/sudo.log")"
expect_has "tools EOF: question asked" "$out" "Install now with apt-get?"
expect_has "tools EOF: core installed" "$(file_text "$WORK/serve.log")" "serve install --no-service"

# T5: root installs without a question and without sudo.
CB=$WORK/c5; mkcase "$CB" git unzip jq ffmpeg dnf yum pacman apk zypper
reset_logs
out=$(setsid env "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" "FAKE_ID_U=0" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "tools root: exit 0" 0 "$code"
expect_has "tools root: list still printed" "$out" "Some NusaShell features"
expect_lacks "tools root: no question" "$out" "Install now with"
expect_has "tools root: apt update" "$(file_text "$WORK/apt.log")" "apt-get update"
expect_has "tools root: base install" "$(file_text "$WORK/apt.log")" "apt-get install -y git unzip jq"
expect_has "tools root: media install" "$(file_text "$WORK/apt.log")" "apt-get install -y ffmpeg"
expect_eq "tools root: no sudo" "" "$(file_text "$WORK/sudo.log")"

# T6: no terminal — the command is printed, nothing runs, exit 0.
CB=$WORK/c6; mkcase "$CB" git unzip jq ffmpeg dnf yum pacman apk zypper
reset_logs
out=$(setsid env "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "tools no-tty: exit 0" 0 "$code"
expect_has "tools no-tty: command printed" "$out" "To add them, run as root: apt-get install -y git unzip jq ffmpeg"
expect_eq "tools no-tty: no apt" "" "$(file_text "$WORK/apt.log")"
expect_has "tools no-tty: core installed" "$(file_text "$WORK/serve.log")" "serve install --no-service"

# T7: sudo missing — same printed command.
CB=$WORK/c7; mkcase "$CB" git unzip jq ffmpeg dnf yum pacman apk zypper sudo
reset_logs
out=$(setsid env "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "tools no-sudo: exit 0" 0 "$code"
expect_has "tools no-sudo: command printed" "$out" "To add them, run as root: apt-get install -y git unzip jq ffmpeg"
expect_eq "tools no-sudo: no apt" "" "$(file_text "$WORK/apt.log")"

# T8: only ffmpeg missing — one list line, one install step.
CB=$WORK/c8; mkcase "$CB" ffmpeg dnf yum pacman apk zypper
reset_logs
out=$(setsid env "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" "FAKE_ID_U=0" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "tools ffmpeg-only: exit 0" 0 "$code"
expect_has "tools ffmpeg-only: ffmpeg line" "$out" "ffmpeg   offline voice input"
expect_lacks "tools ffmpeg-only: no git line" "$out" "git      projects"
expect_lacks "tools ffmpeg-only: no unzip line" "$out" "unzip    installing"
expect_eq "tools ffmpeg-only: no base install" "$(file_text "$WORK/apt.log" | grep -c 'install -y git')" "0"
expect_has "tools ffmpeg-only: media install" "$(file_text "$WORK/apt.log")" "apt-get install -y ffmpeg"

# T9: git, unzip and jq install, ffmpeg fails — exit 0 and the message names
# only ffmpeg.
CB=$WORK/c9; mkcase "$CB" git unzip jq ffmpeg dnf yum pacman apk zypper
reset_logs
out=$(setsid env "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" "FAKE_ID_U=0" "APT_FAIL_MATCH=ffmpeg" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "tools ffmpeg-fail: exit 0" 0 "$code"
expect_has "tools ffmpeg-fail: base still installed" "$(file_text "$WORK/apt.log")" "apt-get install -y git unzip jq"
expect_has "tools ffmpeg-fail: message" "$out" "could not install ffmpeg."
expect_has "tools ffmpeg-fail: rerun hint" "$out" "run as root later: apt-get install -y ffmpeg"
expect_lacks "tools ffmpeg-fail: git not named" "$out" "could not install git"

# T9b: a refused sudo password is asked for once, not at every step.
CB=$WORK/c9b; mkcase "$CB" git unzip jq ffmpeg dnf yum pacman apk zypper
reset_logs
out=$(env "DISPLAY=:99" "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" "SUDO_DENY=1" python3 "$FIX/pty_run.py" "$WORK/in_tools_y" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "tools sudo-denied: exit 0" 0 "$code"
expect_eq "tools sudo-denied: asked once" "sudo true" "$(file_text "$WORK/sudo.log")"
expect_eq "tools sudo-denied: no apt" "" "$(file_text "$WORK/apt.log")"
expect_has "tools sudo-denied: message" "$out" "could not install git unzip jq ffmpeg."
expect_has "tools sudo-denied: desktop offer follows" "$out" "Do you want desktop app?"

# T9c: a pacman that cannot find the packages needs a synced database, so
# the printed command upgrades the system.
CB=$WORK/c9c; mkcase "$CB" git unzip jq ffmpeg apt-get dnf yum apk zypper
reset_logs
out=$(setsid env "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" "FAKE_ID_U=0" "PM_EXIT=1" "OS_RELEASE=$FIX/os/arch" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "tools pacman-fail: exit 0" 0 "$code"
expect_has "tools pacman-fail: hint" "$out" "run as root later: pacman -Syu --needed git unzip jq ffmpeg"

# T10: os-release picks the manager; dnf/yum install ffmpeg-free instead.
run_pm_case() { # name osrelease-fixture pm1 [pm2...]
  local name=$1 fixture=$2; shift 2
  local cb=$WORK/pm-$name
  mkcase "$cb" git unzip jq ffmpeg apt-get dnf yum pacman apk zypper
  for pm in "$@"; do ln -sf "$FIX/bin/$pm" "$cb/$pm"; done
  reset_logs
  out=$(setsid env "${BASE_ENV[@]}" "PATH=$cb:$REALBIN" "FAKE_ID_U=0" "OS_RELEASE=$FIX/os/$fixture" bash "$INSTALL" --no-service 2>&1)
  code=$?
  expect_eq "$name: exit 0" 0 "$code"
}
run_pm_case "debian" debian apt-get
expect_has "debian: update" "$(file_text "$WORK/apt.log")" "apt-get update"
expect_has "debian: base" "$(file_text "$WORK/apt.log")" "apt-get install -y git unzip jq"
expect_has "debian: media" "$(file_text "$WORK/apt.log")" "apt-get install -y ffmpeg"
expect_eq "debian: no pm log" "" "$(file_text "$WORK/pm.log")"

run_pm_case "ubuntu" ubuntu apt-get
expect_has "ubuntu: base" "$(file_text "$WORK/apt.log")" "apt-get install -y git unzip jq"
expect_has "ubuntu: media" "$(file_text "$WORK/apt.log")" "apt-get install -y ffmpeg"

run_pm_case "linuxmint" linuxmint apt-get
expect_has "linuxmint: base" "$(file_text "$WORK/apt.log")" "apt-get install -y git unzip jq"

run_pm_case "fedora" fedora dnf
expect_has "fedora: base" "$(file_text "$WORK/pm.log")" "dnf install -y git unzip jq"
expect_has "fedora: media ffmpeg-free" "$(file_text "$WORK/pm.log")" "dnf install -y ffmpeg-free"
if grep -q 'install -y ffmpeg$' "$WORK/pm.log"; then bad "fedora: plain ffmpeg installed"; else ok "fedora: no plain ffmpeg"; fi
expect_eq "fedora: no apt" "" "$(file_text "$WORK/apt.log")"

run_pm_case "rocky-yum" rocky yum
expect_has "rocky-yum: base" "$(file_text "$WORK/pm.log")" "yum install -y git unzip jq"
expect_has "rocky-yum: media ffmpeg-free" "$(file_text "$WORK/pm.log")" "yum install -y ffmpeg-free"

run_pm_case "arch" arch pacman
expect_has "arch: base" "$(file_text "$WORK/pm.log")" "pacman -S --needed --noconfirm git unzip jq"
expect_has "arch: media" "$(file_text "$WORK/pm.log")" "pacman -S --needed --noconfirm ffmpeg"

run_pm_case "manjaro" manjaro pacman
expect_has "manjaro: base" "$(file_text "$WORK/pm.log")" "pacman -S --needed --noconfirm git unzip jq"

run_pm_case "alpine" alpine apk
expect_has "alpine: base" "$(file_text "$WORK/pm.log")" "apk add --no-cache git unzip jq"
expect_has "alpine: media" "$(file_text "$WORK/pm.log")" "apk add --no-cache ffmpeg"

run_pm_case "tumbleweed" opensuse-tumbleweed zypper
expect_has "tumbleweed: base" "$(file_text "$WORK/pm.log")" "zypper --non-interactive install git unzip jq"
expect_has "tumbleweed: media" "$(file_text "$WORK/pm.log")" "zypper --non-interactive install ffmpeg"

# T11: arch with apt-get also on PATH still picks pacman — the family's
# manager is tried before the PATH fallback.
CB=$WORK/c11; mkcase "$CB" git unzip jq ffmpeg dnf yum apk zypper
ln -sf "$FIX/bin/pacman" "$CB/pacman"; ln -sf "$FIX/bin/apt-get" "$CB/apt-get"
reset_logs
out=$(setsid env "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" "FAKE_ID_U=0" "OS_RELEASE=$FIX/os/arch" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "arch+apt: exit 0" 0 "$code"
expect_has "arch+apt: pacman ran" "$(file_text "$WORK/pm.log")" "pacman -S --needed --noconfirm git unzip jq"
expect_eq "arch+apt: apt unused" "" "$(file_text "$WORK/apt.log")"

# T12a: unknown distro falls back to a manager on PATH.
CB=$WORK/c12a; mkcase "$CB" git unzip jq ffmpeg apt-get dnf yum pacman apk zypper
ln -sf "$FIX/bin/dnf" "$CB/dnf"
reset_logs
out=$(setsid env "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" "FAKE_ID_U=0" "OS_RELEASE=$FIX/os/unknown" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "unknown+dnf: exit 0" 0 "$code"
expect_has "unknown+dnf: dnf ran" "$(file_text "$WORK/pm.log")" "dnf install -y git unzip jq"

# T12b: unknown distro and no manager — the sentence, exit 0.
CB=$WORK/c12b; mkcase "$CB" git unzip jq ffmpeg apt-get dnf yum pacman apk zypper
reset_logs
out=$(setsid env "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" "FAKE_ID_U=0" "OS_RELEASE=$FIX/os/unknown" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "unknown none: exit 0" 0 "$code"
expect_has "unknown none: sentence" "$out" "Install them with your package manager. NusaShell works without them."
expect_eq "unknown none: no apt" "" "$(file_text "$WORK/apt.log")"
expect_eq "unknown none: no pm" "" "$(file_text "$WORK/pm.log")"

# T13: macOS never runs install_tools, even with every tool missing.
CB=$WORK/c13; mkcase "$CB" git unzip jq ffmpeg apt-get dnf yum pacman apk zypper sudo
reset_logs
out=$(env "${MAC_ENV[@]}" "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" bash "$INSTALL" --no-service --no-desktop 2>&1); code=$?
expect_eq "mac tools: exit 0" 0 "$code"
expect_lacks "mac tools: no list" "$out" "Some NusaShell features"
expect_eq "mac tools: no apt" "" "$(file_text "$WORK/apt.log")"
expect_eq "mac tools: no pm" "" "$(file_text "$WORK/pm.log")"

# T13b: macOS with Homebrew and no jq — a terminal is asked, n and no
# terminal install nothing, and a Mac that has jq is never asked.
CB=$WORK/c13b; mkcase "$CB" jq sudo
printf '#!/usr/bin/env bash\necho "brew $*" >> "$PM_LOG"\nexit "${PM_EXIT:-0}"\n' > "$CB/brew"; chmod +x "$CB/brew"
mac_jq() { # answers-file [VAR=value...]
  local answers=$1; shift
  reset_logs
  out=$(env "${MAC_ENV[@]}" "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" "$@" python3 "$FIX/pty_run.py" "$answers" bash "$INSTALL" --no-service --no-desktop 2>&1); code=$?
}
mac_jq "$WORK/in_tools_y"
expect_eq "mac jq y: exit 0" 0 "$code"
expect_eq "mac jq y: installed" "brew install jq" "$(file_text "$WORK/pm.log")"
mac_jq "$WORK/in_tools_n"
expect_has "mac jq n: asked" "$out" "Install it with Homebrew?"
expect_eq "mac jq n: nothing installed" "" "$(file_text "$WORK/pm.log")"
mac_jq "$WORK/in_tools_y" "PM_EXIT=1"
expect_eq "mac jq fail: exit 0" 0 "$code"
expect_has "mac jq fail: message" "$out" "could not install jq"
reset_logs
out=$(setsid env "${MAC_ENV[@]}" "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" bash "$INSTALL" --no-service --no-desktop 2>&1); code=$?
expect_eq "mac jq no-tty: exit 0" 0 "$code"
expect_eq "mac jq no-tty: nothing installed" "" "$(file_text "$WORK/pm.log")"
ln -sf "$FIX/bin/jq" "$CB/jq"
mac_jq "$WORK/in_tools_y"
expect_lacks "mac jq present: not asked" "$out" "Homebrew"

# T14: piped through stdin with an apt stub that drains stdin — every apt
# call carries </dev/null, so the rest of the script still runs.
CB=$WORK/c14; mkcase "$CB" git unzip jq ffmpeg dnf yum pacman apk zypper
reset_logs
out=$(cat "$INSTALL" | setsid env "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" "FAKE_ID_U=0" "APT_EAT_STDIN=1" bash -s -- --no-service 2>&1); code=$?
expect_eq "piped stdin: exit 0" 0 "$code"
expect_has "piped stdin: update ran" "$(file_text "$WORK/apt.log")" "apt-get update"
expect_has "piped stdin: base install ran" "$(file_text "$WORK/apt.log")" "apt-get install -y git unzip jq"
expect_has "piped stdin: media install ran" "$(file_text "$WORK/apt.log")" "apt-get install -y ffmpeg"
expect_has "piped stdin: script reached the end" "$out" "NusaShell Desktop skipped"
expect_has "piped stdin: core installed" "$(file_text "$WORK/serve.log")" "serve install --no-service"

echo "== Linux without apt: Desktop from the AppImage =="

# The AppImage route is taken when apt-get or dpkg is missing: $AIBIN holds
# every stub but apt-get, so install.sh unpacks the published AppImage for
# the user. $APP_ENV adds a private home and an unset XDG_DATA_HOME.
AIBIN=$WORK/appimage-bin
mkcase "$AIBIN" apt-get
AIHOME=$WORK/aihome
APP_ENV=("HOME=$AIHOME" "XDG_DATA_HOME=" "PATH=$AIBIN:$REALBIN")
AI_SHARE=$AIHOME/.local/share
AI_APP=$AI_SHARE/nusashell-desktop

reset_ai() {
  rm -rf "$AIHOME"
  mkdir -p "$AIHOME"
  reset_logs
}
ai_install_old() { # leaves the 0.10.0 app installed with an old marker
  env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" bash "$INSTALL" --desktop --no-service >/dev/null 2>&1 ||
    bad "ai_install_old: the 0.10.0 install failed"
  [ -s "$AI_APP/nusashell-desktop" ] || bad "ai_install_old: no app unpacked"
  printf 'old\n' > "$AI_APP/marker"
  reset_logs
}
ai_work_dirs() { ls -A "$AI_SHARE" | grep -c '^\.nusashell-desktop' || true; }

# A1: --desktop on a machine without apt downloads the AppImage, unpacks it
# under the user's data dir, writes the entry and the icon, and runs the
# existing serve shortcut step.
reset_ai
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage --desktop: exit 0" 0 "$code"
expect_has "appimage --desktop: appimage downloaded" "$(file_text "$WORK/curl.log")" "releases/download/desktop-v0.10.0/NusaShell-Desktop-0.10.0-linux-x86_64.AppImage"
expect_has "appimage --desktop: SHA256SUMS downloaded" "$(file_text "$WORK/curl.log")" "releases/download/desktop-v0.10.0/SHA256SUMS"
expect_has "appimage --desktop: installed line" "$out" "NusaShell Desktop 0.10.0 installed."
expect_has "appimage --desktop: app unpacked" "$(file_text "$AI_APP/nusashell-desktop")" "NusaShell-Desktop 0.10.0"
expect_has "appimage --desktop: AppRun unpacked" "$(file_text "$AI_APP/AppRun")" "NusaShell-Desktop 0.10.0"
expect_has "appimage --desktop: icon copied" "$(file_text "$AI_SHARE/icons/hicolor/256x256/apps/nusashell-desktop.png")" "icon png"
want_entry="[Desktop Entry]
Type=Application
Name=NusaShell
Comment=NusaShell Desktop
Exec=\"$AI_APP/AppRun\" %U
Icon=nusashell-desktop
Terminal=false
Categories=Utility;
StartupWMClass=nusashell-desktop"
expect_eq "appimage --desktop: entry verbatim" "$want_entry" "$(file_text "$AI_SHARE/applications/nusashell-desktop.desktop")"
expect_has "appimage --desktop: icon cache refreshed" "$(file_text "$WORK/cache.log")" "gtk-update-icon-cache -f -t $AI_SHARE/icons/hicolor"
expect_has "appimage --desktop: desktop database refreshed" "$(file_text "$WORK/cache.log")" "update-desktop-database $AI_SHARE/applications"
expect_has "appimage --desktop: serve shortcut ran" "$(file_text "$WORK/serve.log")" "serve shortcut"
expect_has "appimage --desktop: core installed" "$(file_text "$WORK/serve.log")" "serve install --no-service"
expect_eq "appimage --desktop: no apt call" "" "$(file_text "$WORK/apt.log")"
expect_eq "appimage --desktop: work dir removed" "0" "$(ai_work_dirs)"

# A2: a failing cache refresh is best effort — the install still says yes.
reset_ai
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "CACHE_FAIL=1" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage cache fail: exit 0" 0 "$code"
expect_has "appimage cache fail: installed line" "$out" "NusaShell Desktop 0.10.0 installed."
expect_has "appimage cache fail: app unpacked" "$(file_text "$AI_APP/nusashell-desktop")" "NusaShell-Desktop 0.10.0"

# A3: no flag, a terminal: Enter takes the default yes and installs.
reset_ai
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" python3 "$FIX/pty_run.py" "$WORK/in_enter" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "appimage prompt Enter: exit 0" 0 "$code"
expect_has "appimage prompt Enter: prompt text" "$out" "Do you want desktop app? [y/n, default: y]: "
expect_has "appimage prompt Enter: installed line" "$out" "NusaShell Desktop 0.10.0 installed."
expect_has "appimage prompt Enter: app unpacked" "$(file_text "$AI_APP/nusashell-desktop")" "NusaShell-Desktop 0.10.0"
expect_has "appimage prompt Enter: serve shortcut ran" "$(file_text "$WORK/serve.log")" "serve shortcut"

# A4: no flag, answer n: nothing downloaded, Core only.
reset_ai
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" python3 "$FIX/pty_run.py" "$WORK/in_n" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "appimage prompt n: exit 0" 0 "$code"
expect_has "appimage prompt n: prompt shown" "$out" "Do you want desktop app?"
expect_lacks "appimage prompt n: no appimage download" "$(file_text "$WORK/curl.log")" "AppImage"
expect_lacks "appimage prompt n: no desktop download" "$(file_text "$WORK/curl.log")" "releases/download"
expect_lacks "appimage prompt n: no installed line" "$out" "installed."
expect_has "appimage prompt n: core installed" "$(file_text "$WORK/serve.log")" "serve install --no-service"

# A5: the offer with no terminal and with no graphical session prints the
# skip line and downloads nothing.
reset_ai
out=$(setsid env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "appimage no-tty: exit 0" 0 "$code"
expect_has "appimage no-tty: skip line" "$out" "NusaShell Desktop skipped (no graphical session or no terminal). Re-run with --desktop when one is available."
expect_lacks "appimage no-tty: no appimage download" "$(file_text "$WORK/curl.log")" "AppImage"

reset_ai
out=$(env -u DISPLAY -u WAYLAND_DISPLAY "${BASE_ENV[@]}" "${APP_ENV[@]}" python3 "$FIX/pty_run.py" "$WORK/in_y" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "appimage headless pty: exit 0" 0 "$code"
expect_has "appimage headless pty: skip line" "$out" "NusaShell Desktop skipped"
expect_lacks "appimage headless pty: no prompt" "$out" "Do you want desktop app?"
expect_lacks "appimage headless pty: no appimage download" "$(file_text "$WORK/curl.log")" "AppImage"

# A6: no flag, root or no glibc or no release: no offer and no word about it.
reset_ai
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "FAKE_ID_U=0" python3 "$FIX/pty_run.py" "$WORK/in_y" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "appimage root no flag: exit 0" 0 "$code"
expect_lacks "appimage root no flag: no prompt" "$out" "Do you want desktop app?"
expect_lacks "appimage root no flag: no skip line" "$out" "NusaShell Desktop skipped"
expect_lacks "appimage root no flag: no releases API call" "$(file_text "$WORK/curl.log")" "/repos/"

reset_ai
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "DESKTOP_GLIBC_LOADER=$WORK/no-such-ld.so" python3 "$FIX/pty_run.py" "$WORK/in_y" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "appimage no glibc no flag: exit 0" 0 "$code"
expect_lacks "appimage no glibc no flag: no prompt" "$out" "Do you want desktop app?"
expect_lacks "appimage no glibc no flag: no skip line" "$out" "NusaShell Desktop skipped"

reset_ai
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "RELEASES_JSON=$FIX/empty-releases.json" python3 "$FIX/pty_run.py" "$WORK/in_y" bash "$INSTALL" --no-service 2>&1); code=$?
expect_eq "appimage no release no flag: exit 0" 0 "$code"
expect_lacks "appimage no release no flag: no prompt" "$out" "Do you want desktop app?"
expect_lacks "appimage no release no flag: no skip line" "$out" "NusaShell Desktop skipped"
expect_lacks "appimage no release no flag: no desktop download" "$(file_text "$WORK/curl.log")" "releases/download"

# A7: running the installer again replaces the old version.
reset_ai
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage replace: first run exit 0" 0 "$code"
expect_has "appimage replace: first version" "$(file_text "$AI_APP/nusashell-desktop")" "NusaShell-Desktop 0.10.0"
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "RELEASES_JSON=$FIX/old-releases.json" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage replace: second run exit 0" 0 "$code"
expect_has "appimage replace: installed 0.2.0" "$out" "NusaShell Desktop 0.2.0 installed."
expect_has "appimage replace: 0.2.0 appimage downloaded" "$(file_text "$WORK/curl.log")" "desktop-v0.2.0/NusaShell-Desktop-0.2.0-linux-x86_64.AppImage"
expect_has "appimage replace: app is the new version" "$(file_text "$AI_APP/nusashell-desktop")" "NusaShell-Desktop 0.2.0"
expect_lacks "appimage replace: old app content gone" "$(file_text "$AI_APP/nusashell-desktop")" "NusaShell-Desktop 0.10.0"
expect_eq "appimage replace: old app deleted" "" "$(ls -A "$AI_SHARE" | grep -v -e '^nusashell-desktop$' -e '^applications$' -e '^icons$' || true)"
expect_eq "appimage replace: work dir removed" "0" "$(ai_work_dirs)"

# A8: a data dir with a space — and with $ and % that the entry must quote.
reset_ai
SPACE_SHARE="$WORK/ai share/xdg data"
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "XDG_DATA_HOME=$SPACE_SHARE" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage space path: exit 0" 0 "$code"
expect_has "appimage space path: app unpacked" "$(file_text "$SPACE_SHARE/nusashell-desktop/nusashell-desktop")" "NusaShell-Desktop 0.10.0"
expect_has "appimage space path: quoted Exec" "$(file_text "$SPACE_SHARE/applications/nusashell-desktop.desktop")" "Exec=\"$SPACE_SHARE/nusashell-desktop/AppRun\" %U"
expect_has "appimage space path: icon under the share" "$(file_text "$SPACE_SHARE/icons/hicolor/256x256/apps/nusashell-desktop.png")" "icon png"

reset_ai
WEIRD_SHARE="$WORK/a b\$c%d"
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "XDG_DATA_HOME=$WEIRD_SHARE" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage special path: exit 0" 0 "$code"
expect_has "appimage special path: escaped Exec" "$(file_text "$WEIRD_SHARE/applications/nusashell-desktop.desktop")" "Exec=\"$WORK/a b\\\$c%%d/nusashell-desktop/AppRun\" %U"
expect_has "appimage special path: app unpacked" "$(file_text "$WEIRD_SHARE/nusashell-desktop/nusashell-desktop")" "NusaShell-Desktop 0.10.0"

# A9: a data dir reached through a symlink. /proc/<pid>/exe holds the real
# path, so the running check must resolve the link before matching.
reset_ai
rm -rf "$WORK/data-real" "$WORK/data-link"
mkdir -p "$WORK/data-real"
ln -s "$WORK/data-real" "$WORK/data-link"
LINK_DATA=$WORK/data-link
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "XDG_DATA_HOME=$LINK_DATA" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage symlink data dir: install exit 0" 0 "$code"
expect_has "appimage symlink data dir: app unpacked behind the link" "$(file_text "$WORK/data-real/nusashell-desktop/nusashell-desktop")" "NusaShell-Desktop 0.10.0"
start_worker "$LINK_DATA/nusashell-desktop/worker"
reset_logs
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "XDG_DATA_HOME=$LINK_DATA" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
kill "$runner" 2>/dev/null
wait "$runner" 2>/dev/null
expect_eq "appimage symlink data dir running: exit 1" 1 "$code"
expect_has "appimage symlink data dir running: message" "$out" "Desktop install failed: NusaShell Desktop is running; close its window, or choose Quit in its tray icon, and re-run the installer"
expect_has "appimage symlink data dir running: core kept" "$out" "NusaShell Core is installed; Desktop was not."
expect_lacks "appimage symlink data dir running: no appimage download" "$(file_text "$WORK/curl.log")" "AppImage"

echo "== Linux without apt: refusals before Core (--desktop) =="

# R1: root — the AppImage unpacks for the user, never root.
reset_ai
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "FAKE_ID_U=0" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage --desktop root: exit 1" 1 "$code"
expect_has "appimage --desktop root: message" "$out" "--desktop: run the installer as your own user, not as root"
expect_eq "appimage --desktop root: nothing downloaded" "" "$(file_text "$WORK/curl.log")"

# R2: no glibc loader.
reset_ai
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "DESKTOP_GLIBC_LOADER=$WORK/no-such-ld.so" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage --desktop no glibc: exit 1" 1 "$code"
expect_has "appimage --desktop no glibc: message" "$out" "--desktop: NusaShell Desktop needs a Linux system with glibc"
expect_eq "appimage --desktop no glibc: nothing downloaded" "" "$(file_text "$WORK/curl.log")"

# R3: wrong architecture.
reset_ai
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "FAKE_UNAME_M=aarch64" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage --desktop arm64: exit 1" 1 "$code"
expect_has "appimage --desktop arm64: message" "$out" "--desktop: Desktop has no Linux amd64 build for this machine"
expect_eq "appimage --desktop arm64: nothing downloaded" "" "$(file_text "$WORK/curl.log")"

# R4: no published Desktop release.
reset_ai
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "RELEASES_JSON=$FIX/empty-releases.json" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage --desktop no release: exit 1" 1 "$code"
expect_has "appimage --desktop no release: message" "$out" "--desktop: no NusaShell Desktop release is published"
expect_lacks "appimage --desktop no release: no core download" "$(file_text "$WORK/curl.log")" "latest/download"
expect_lacks "appimage --desktop no release: no desktop download" "$(file_text "$WORK/curl.log")" "releases/download"

# R5: the apt route's own gate, with the new text: no root and no sudo.
CB=$WORK/c-apt-nosudo; mkcase "$CB" sudo
reset_logs
out=$(env "${BASE_ENV[@]}" "PATH=$CB:$REALBIN" "DISPLAY=:99" bash "$INSTALL" --desktop 2>&1); code=$?
expect_eq "apt --desktop no sudo: exit 1" 1 "$code"
expect_has "apt --desktop no sudo: message" "$out" "--desktop needs root or sudo"
expect_lacks "apt --desktop no sudo: old text gone" "$out" "apt-get and root"
expect_eq "apt --desktop no sudo: nothing downloaded" "" "$(file_text "$WORK/curl.log")"

echo "== Linux without apt: refusals after Core keep Core and the old Desktop =="

# F1: a process of this user runs from inside the app dir.
reset_ai
ai_install_old
start_worker "$AI_APP/worker"
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
kill "$runner" 2>/dev/null
wait "$runner" 2>/dev/null
expect_eq "appimage running: exit 1" 1 "$code"
expect_has "appimage running: message" "$out" "Desktop install failed: NusaShell Desktop is running; close its window, or choose Quit in its tray icon, and re-run the installer"
expect_has "appimage running: core kept" "$out" "NusaShell Core is installed; Desktop was not."
expect_eq "appimage running: old desktop untouched" "old" "$(file_text "$AI_APP/marker")"
expect_lacks "appimage running: no appimage download" "$(file_text "$WORK/curl.log")" "AppImage"

# F2: the AppImage cannot be unpacked.
reset_ai
ai_install_old
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "FAKE_APPIMAGE_FAIL=extract" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage extract fail: exit 1" 1 "$code"
expect_has "appimage extract fail: message" "$out" "Desktop install failed: could not unpack NusaShell-Desktop-0.10.0-linux-x86_64.AppImage"
expect_has "appimage extract fail: core kept" "$out" "NusaShell Core is installed; Desktop was not."
expect_eq "appimage extract fail: old desktop untouched" "old" "$(file_text "$AI_APP/marker")"
expect_eq "appimage extract fail: work dir removed" "0" "$(ai_work_dirs)"

# F3: the unpack lacks the files every published AppImage has.
reset_ai
ai_install_old
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "FAKE_APPIMAGE_FAIL=noapprun" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage no AppRun: exit 1" 1 "$code"
expect_has "appimage no AppRun: message" "$out" "Desktop install failed: could not unpack NusaShell-Desktop-0.10.0-linux-x86_64.AppImage"
expect_eq "appimage no AppRun: old desktop untouched" "old" "$(file_text "$AI_APP/marker")"

# F4: missing system libraries — named once each, sorted, and nothing replaced.
reset_ai
ai_install_old
cat > "$WORK/ldd-out" <<'EOF'
	libgtk-3.so.0 => not found
	libnss3.so => not found
	libgtk-3.so.0 => not found
	libasound.so.2 => /lib/x86_64-linux-gnu/libasound.so.2 (0x00007f0000000000)
EOF
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "LDD_OUT=$WORK/ldd-out" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage missing libs: exit 1" 1 "$code"
expect_has "appimage missing libs: message" "$out" "Desktop install failed: this machine lacks libraries that Desktop needs: libgtk-3.so.0 libnss3.so. Install them with your package manager and re-run with --desktop."
expect_has "appimage missing libs: core kept" "$out" "NusaShell Core is installed; Desktop was not."
expect_eq "appimage missing libs: old desktop untouched" "old" "$(file_text "$AI_APP/marker")"
expect_eq "appimage missing libs: work dir removed" "0" "$(ai_work_dirs)"

# F5: the swap fails after the old app was moved aside — it goes back.
reset_ai
ai_install_old
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "MV_FAIL_CALL=2" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage swap fail: exit 1" 1 "$code"
expect_has "appimage swap fail: message" "$out" "Desktop install failed: could not replace $AI_APP"
expect_has "appimage swap fail: core kept" "$out" "NusaShell Core is installed; Desktop was not."
expect_eq "appimage swap fail: old desktop back" "old" "$(file_text "$AI_APP/marker")"
expect_has "appimage swap fail: old app is still the old one" "$(file_text "$AI_APP/nusashell-desktop")" "NusaShell-Desktop 0.10.0"
expect_eq "appimage swap fail: work dir removed" "0" "$(ai_work_dirs)"

# F6: checksum mismatch — before anything is unpacked.
reset_ai
ai_install_old
printf '0000000000000000000000000000000000000000000000000000000000000000  NusaShell-Desktop-0.10.0-linux-x86_64.AppImage\n' > "$WORK/bad-ai-sums"
out=$(env "${BASE_ENV[@]}" "${APP_ENV[@]}" "DISPLAY=:99" "SUMS_OVERRIDE=$WORK/bad-ai-sums" bash "$INSTALL" --desktop --no-service 2>&1); code=$?
expect_eq "appimage checksum: exit 1" 1 "$code"
expect_has "appimage checksum: message" "$out" "Desktop install failed: checksum mismatch for NusaShell-Desktop-0.10.0-linux-x86_64.AppImage"
expect_has "appimage checksum: core kept" "$out" "NusaShell Core is installed; Desktop was not."
expect_eq "appimage checksum: old desktop untouched" "old" "$(file_text "$AI_APP/marker")"
expect_eq "appimage checksum: work dir removed" "0" "$(ai_work_dirs)"

echo
echo "install_test: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ]
