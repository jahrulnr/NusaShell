---
name: mcp-creator
description: Build and register an MCP (Model Context Protocol) server that exposes tools to NusaShell rooms and agents. Use when the owner asks to "buat MCP server", "expose X as an MCP tool", "server MCP untuk …", "tambahkan tool ke agent saya", or register an external tool server. Covers runtime probing, language choice, consent before any install, the stdio handshake proof, and `nusashell mcp add`.
metadata:
  short-description: Build and register an MCP server
---

# MCP creator

Take an owner's need — "expose X as a tool" — to a running, registered MCP
server. The server lives outside any repository, speaks newline-delimited
JSON-RPC 2.0 on stdio, and is registered globally with `nusashell mcp add`.

Work in this order. The probe, the consent step, and the smoke handshake
each guard a different failure: an unverified runtime guess, an unapproved
install, and a server that compiles but cannot speak MCP.

## 1. Probe runtimes once

Run the bundled probe exactly once:

```sh
sh <skill-dir>/scripts/detect_runtimes.sh
```

`<skill-dir>` is the directory this SKILL.md lives in. Find it through
your harness's skill tools: a provider room calls `read_skill` with this
skill's name and gets the source plus its directory; an ACP session uses
its `skill` server's `list`/`read`/`read_resource` the same way. Quote the
path — skill directories can contain spaces. If no skill tool is
available, run the script through the native terminal/exec tool instead.

The script prints one line per runtime — path and version, or why it is
absent — and never installs, downloads, or provisions anything. Treat its
output as the machine's facts; do not re-probe individual tools unless a
line is ambiguous.

Python is special: inside a NusaShell terminal, `python3`/`python` resolve
to a managed launcher that can download a CPython runtime on first use —
even for `--version`. The script never runs that launcher. When it reports
a managed launcher, use the absolute interpreter it verified (host or
cached managed) for the server and its smoke test. Only when the owner has
explicitly approved provisioning may the launcher run — the exact
invocation is `python3 --version` inside a NusaShell-managed room/terminal,
which downloads the pinned CPython into the private runtime dir on first
use. An ordinary ACP shell may lack `NUSASHELL_RUNTIME_DIR` entirely; a
`python3` found under a `*/runtimes/bin` directory is still the launcher —
do not run it for probing either.

## 2. Choose the language

Read `references/languages.md` for the per-language recipes before writing
code. Pick by need, in this order, and state the reason:

1. **Python** — the no-install path: a verified `python3` exists on every
   NusaShell host (host interpreter or already-cached managed runtime),
   and a stdlib-only server needs nothing else. Use the `mcp` SDK
   (FastMCP, 1.x) when a dependency install is acceptable.
2. **Node ≥ 18 / TypeScript** — when the owner's environment is already
   JavaScript; `@modelcontextprotocol/sdk` 1.x + zod.
3. **Go** — when the server should ship as one static binary with no
   runtime (`CGO_ENABLED=0 go build`), using `go-sdk`'s `mcp.AddTool`.
4. **Others** (ruby, php, java, rust, .NET, bun, deno) — only when the
   owner asks for that language or the needed library exists only there,
   and say plainly that a hand-rolled stdio JSON-RPC server is more code
   and more to verify.

A language that exists but whose SDK is not installed is **not** free —
installing the SDK is the same consent as installing the runtime. Check
what is already available on the chosen interpreter first (the recipes
show the exact check); prefer installed suitable dependencies, and a
zero-dependency small Python or fallback beats a fresh install.

## 3. Consent before any install

Ask the owner before running anything that installs, downloads, or fetches:
runtime installers (`apt`, `nvm`, `brew`), SDKs (`pip install`, `npm i`,
`go get`/`go install`), compilers and toolchains, and any package-metadata
or build command that pulls from the network. Name `sudo` explicitly when
a command needs it. Never `curl | sh`. Show the exact commands and what
they pull in *before* asking — `references/languages.md` has a concrete
example prompt — one focused question covering language choice plus the
install commands.

- Provider room: use `ask_owner` (or the harness's own approval prompt).
- ACP harness: use its ask/permission mechanism.
- Unattended run (automation, no one present): there is no implicit
  consent. Build only with what is already installed; if nothing suitable
  exists, deliver a written plan — language, exact commands, smoke check —
  instead of a half-built server.

If the owner refuses an install: fall back to the best already-available
language when one was an acceptable option; if the requested preference was
optional, relax it explicitly and say so. If no acceptable fallback exists,
stop with the plan, not a broken server.

## 4. Build under `~/.agents/mcp/<name>/`

Global, like the registration it produces — **never inside the user's
repository** (workspace files belong to the project; this server is not
one). A project-specific server may *read* that project by absolute path
from its config, but its own files stay here. Contents:

- the source (one file is ideal for stdio servers),
- the dependency manifest (`requirements.txt`, `package.json`, `go.mod`)
  — pin versions; for stdlib-only servers write an empty manifest or a
  comment documenting "no dependencies",
- `README.md` with the exact `nusashell mcp add` command, the smoke check,
  what the tools can do (read/write/shell/network), how secrets are
  passed, and an explicit statement that the server runs with the owner's
  privileges,
- nothing else.

Use absolute interpreter/executable/script paths everywhere — the daemon's
PATH and an ACP session's PATH can differ. The server's stdout is the
JSON-RPC channel: it must print protocol messages only, no banners or
logging to stdout (log to stderr). Register secrets only through
`--env`/`--header`, which vault the value — never in files or the README.
The contact guard treats every external MCP tool as sensitive, so the
README must state which tools write, shell out, or reach the network.
Names are 1–32 lowercase letters/digits/`-`/`_` and must not collide with
the reserved builtins: `conversation`, `browser`, `memory`, `chat`,
`board`, `skill`, `fusion`.

Default to stdio. Build HTTP or SSE only when the owner asks for it.

## 5. Prove the handshake before registering

"It compiles" is not evidence. Run the bundled client against the real
command and keep its JSON output for the report. The smoke client itself
runs on the verified absolute interpreter (`$PY` below), not a bare
`python3`:

```sh
PY=<absolute path of the verified python3>
"$PY" <skill-dir>/scripts/smoke_mcp_stdio.py \
  --call <tool> --args '<json-arguments>' \
  -- <absolute-command> [args...]
```

It performs `initialize` → `notifications/initialized` → `tools/list` →
`tools/call` over newline JSON-RPC and prints every response. It exits
nonzero on a protocol error, malformed JSON, a missing tool, a timeout, or
EOF — fix the server until it passes. For a stdlib-only Python reference
server, `languages.md` has a complete runnable example.

## 6. Register, then prove it is live

Run the README's add command. On the owner's live install, register only
when the owner asked for that server; otherwise stop after the handshake
and hand over the exact command line. For scratch verification use a
scratch `CONFIG_PATH`/data dir, never the live config.

```sh
nusashell mcp add --name <name> --transport stdio \
  --command <absolute-interpreter-or-binary> --arg <absolute-script-or-flag>...
```

`--env KEY=VALUE` / `--header KEY=VALUE` vault secrets. Then prove reach:
`nusashell mcp list --json` shows the record; the running server picks it
up within ~30 s; a room sees the tools — provider rooms through
`GET /api/tools?conversationId=<id>` under the server's prefixed
advertised name, ACP sessions through their harness's own tool discovery
(the agent receives the configured MCP connection definitions when a
session opens or resumes, so start or resume a fresh scratch session when
the running one predates the registration) — and one real `tools/call`
answers. `add` stores the definition — it never launches the server — so
the smoke handshake in step 5 is what proves the command actually works.

## Report

End with: the chosen language and why, the probe summary, the exact files
under `~/.agents/mcp/<name>/`, the smoke client's JSON evidence, the
`mcp add` command used (or handed over), and `mcp list --json` plus the
live tool-call proof when registration happened.
