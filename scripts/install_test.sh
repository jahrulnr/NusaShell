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

# Fake Desktop release payload for desktop-v0.2.0.
printf 'fake deb payload\n' > "$FIX/desktop/desktop-v0.2.0/NusaShell-Desktop-0.2.0-linux-amd64.deb"
( cd "$FIX/desktop/desktop-v0.2.0" && sha256sum NusaShell-Desktop-0.2.0-linux-amd64.deb | awk '{ print $1 "  " $2 }' > SHA256SUMS )

# Fake Desktop release payloads for desktop-v0.10.0 — the macOS zip names.
mkdir -p "$FIX/desktop/desktop-v0.10.0"
printf 'fake arm64 desktop zip\n' > "$FIX/desktop/desktop-v0.10.0/NusaShell-Desktop-0.10.0-mac-arm64.zip"
printf 'fake x64 desktop zip\n' > "$FIX/desktop/desktop-v0.10.0/NusaShell-Desktop-0.10.0-mac-x64.zip"
( cd "$FIX/desktop/desktop-v0.10.0" && sha256sum NusaShell-Desktop-0.10.0-mac-arm64.zip NusaShell-Desktop-0.10.0-mac-x64.zip | awk '{ print $1 "  " $2 }' > SHA256SUMS )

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
EOF
cat > "$FIX/bin/sudo" <<'EOF'
#!/usr/bin/env bash
exec "$@"
EOF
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
  "DPKG_LOG=$WORK/dpkg.log"
  "DPKG_QUERY_LOG=$WORK/dpkg-query.log"
  "TEE_LOG=$WORK/tee.log"
  "CHMOD_LOG=$WORK/chmod.log"
  "NUSASHELL_RELEASE_MIRROR=http://mirror.test"
  "RELEASES_JSON=$FIX/releases.json"
  "PGREP_STATE=$WORK/pgrep.state"
  "OSASCRIPT_LOG=$WORK/osascript.log"
  "DITTO_LOG=$WORK/ditto.log"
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
  : > "$WORK/dpkg.log"
  : > "$WORK/dpkg-query.log"
  : > "$WORK/tee.log"
  : > "$WORK/chmod.log"
  : > "$WORK/pgrep.state"
  : > "$WORK/osascript.log"
  : > "$WORK/ditto.log"
  : > "$WORK/ps.log"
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

echo
echo "install_test: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ]
