#!/bin/sh
# detect_runtimes.sh — one-shot, read-only runtime probe for mcp-creator.
#
# Prints one line per candidate: "name: detail". Nothing here installs,
# downloads, or provisions anything, and the script itself uses only POSIX
# shell builtins plus the runtime binaries it probes — it works on a PATH
# that contains nothing but the managed launcher dir and the cache pointer.
#
# In particular the NusaShell managed python3/python launchers
# ($NUSASHELL_RUNTIME_DIR/bin, or any */runtimes/bin) are NEVER executed:
# they may download a CPython runtime on first use, even for --version.
# Host/cached interpreters are probed directly instead.

set -u

say() { printf '%s: %s\n' "$1" "$2"; }

# first_line VAR — keep only the first line of $1 (command substitution
# already stripped trailing newlines; cut at the first embedded newline).
first_line() {
    _fl_nl='
'
    printf '%s' "${1%%"$_fl_nl"*}"
}

# --- generic runtimes: command -v, then a version probe -------------------
# The version invocation's exit status decides success; output is only
# reported on success.

probe_generic() {
    # $1 = command name; remaining args are the version argv.
    name=$1
    shift
    path=$(command -v "$name" 2>/dev/null) || {
        say "$name" "not found"
        return
    }
    case "$name" in
        go)
            if out=$(GOTOOLCHAIN=local "$path" version 2>&1); then
                ver=$(first_line "$out")
                say "$name" "$path ($ver)"
            else
                say "$name" "found at $path but not usable (version probe failed)"
            fi
            ;;
        java)
            if out=$("$path" -version 2>&1); then
                ver=$(first_line "$out")
                say "$name" "$path ($ver)"
            else
                say "$name" "found at $path but not usable (version probe failed)"
            fi
            ;;
        *)
            if out=$("$path" "$@" 2>&1); then
                ver=$(first_line "$out")
                say "$name" "$path ($ver)"
            else
                say "$name" "found at $path but not usable (version probe failed)"
            fi
            ;;
    esac
}

probe_generic node --version
probe_generic bun --version
probe_generic deno --version
probe_generic rustc --version
probe_generic ruby --version
probe_generic php --version
probe_generic java -version
probe_generic dotnet --version
probe_generic go version

# --- python3: managed-launcher aware ---------------------------------------

# Same acceptance shape as NusaShell's own probe
# (infrastructure/service/runtime/python.go): >=3.11,<4 plus the core modules
# a real interpreter needs. Prints "<executable>\t<dotted version>" on one
# line; any failure prints nothing and exits nonzero.
PYPROBE='import sys, ssl, sqlite3, venv, zipfile, tarfile, csv, urllib.request, subprocess, hashlib, pathlib, asyncio
if not (3, 11) <= sys.version_info < (4, 0):
    raise SystemExit("python probe: version outside >=3.11,<4")
ssl.create_default_context()
sqlite3.connect(":memory:").execute("select 1").fetchone()
print(sys.executable, ".".join(str(p) for p in sys.version_info[:3]), sep="\t")'

py_probe() {
    # $1 = interpreter path; echoes "exe<TAB>version" or nothing.
    out=$("$1" -c "$PYPROBE" 2>/dev/null) || return 1
    [ -n "$out" ] || return 1
    printf '%s\n' "$out"
}

rt_dir=${NUSASHELL_RUNTIME_DIR:-}
rt_bin=
[ -n "$rt_dir" ] && rt_bin=$rt_dir/bin
rt_dir_inferred=

is_managed_dir() {
    # $1 = directory containing the python binary
    d=$1
    [ -n "$rt_bin" ] && [ "$d" = "$rt_bin" ] && return 0
    # Identifiable by path even when NUSASHELL_RUNTIME_DIR is unset (plain
    # ACP shell): NusaShell's launcher dir is always <storage>/runtimes/bin.
    case "$d" in
        */runtimes/bin)
            # <storage>/runtimes/bin -> runtime root (<storage>/runtimes)
            # is the parent of bin.
            rt_dir_inferred=${d%/bin}
            return 0
            ;;
    esac
    return 1
}

# Walk PATH with shell builtins only; skip the managed bin dir for candidates
# but remember the first launcher seen (python3 preferred — it is probed
# first in each directory).
seen_managed=""
usable=""
usable_src=""
IFS_save=$IFS
IFS=:
set -f
for dir in ${PATH:-}; do
    IFS=$IFS_save
    [ -z "$dir" ] && dir=.
    case $dir in /*) ;; *) dir=$PWD/$dir ;; esac
    if is_managed_dir "$dir"; then
        for n in python3 python; do
            if [ -x "$dir/$n" ] && [ -z "$seen_managed" ]; then
                seen_managed="$dir/$n"
            fi
        done
        continue
    fi
    for n in python3 python; do
        p=$dir/$n
        [ -x "$p" ] || continue
        hit=$(py_probe "$p") || continue
        usable=$hit
        usable_src=$p
        break 2
    done
done
IFS=$IFS_save
set +f

# Runtime root for the cache lookup: the env var wins; a launcher identified
# only by its */runtimes/bin path still tells us where the cache lives.
[ -z "$rt_dir" ] && rt_dir=$rt_dir_inferred

# Cached managed interpreter: <rt>/python-path holds a root-relative path to
# the real interpreter, written without a trailing newline. Probe it
# directly — never through the launcher — and only when no host interpreter
# already answered.
cached=""
if [ -z "$usable" ] && [ -n "$rt_dir" ] && [ -f "$rt_dir/python-path" ]; then
    rel=
    IFS= read -r rel < "$rt_dir/python-path" || [ -n "$rel" ]
    # Trim edge whitespace with glob patterns; the repo writes a clean
    # relative path, this only guards hand-edited files.
    rel=${rel#"${rel%%[![:space:]]*}"}
    rel=${rel%"${rel##*[![:space:]]}"}
    if [ -n "$rel" ]; then
        cp=$rt_dir/$rel
        if [ -x "$cp" ]; then
            hit=$(py_probe "$cp") && cached=$hit
        fi
    fi
fi

# Split "exe<TAB>version" without external tools (literal tab in the pattern).
_tab='	'
split_hit() {
    _sh_exe=${1%%"$_tab"*}
    _sh_ver=${1#*"$_tab"}
}

if [ -n "$usable" ]; then
    split_hit "$usable"
    say "python3" "usable interpreter $_sh_exe (Python $_sh_ver), found via $usable_src; invoke the server by this absolute path"
elif [ -n "$cached" ]; then
    split_hit "$cached"
    say "python3" "usable cached managed interpreter $_sh_exe (Python $_sh_ver); invoke the server by this absolute path (launcher at ${seen_managed:-${rt_bin:-?}/python3} would reuse it without downloading)"
elif [ -n "$seen_managed" ] || [ -n "$rt_bin" ]; then
    say "python3" "only NusaShell's managed launcher found (${seen_managed:-${rt_bin:-?}/python3}); first use may download CPython into ${rt_dir:-?} — treat as not installed until the owner approves"
else
    say "python3" "not found"
fi

# --- summary hint -----------------------------------------------------------
printf '%s\n' "---"
printf '%s\n' "Probe complete. Runtimes marked 'not found' need an explicit owner-approved install before use; the managed python3 launcher needs approval before its first provisioning run."
