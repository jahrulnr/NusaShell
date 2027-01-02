# NusaShell CLI Guide

`nusashell` is one binary: running it (or `nusashell serve`) starts the
loopback WebUI where conversations happen, and its subcommands manage
API providers, ACP agents, configuration, the host service, and
offline conversation repair — no account system or telemetry.

This guide covers installing the binary, wiring a provider or an agent,
and the knobs the config file exposes. For what the engine is doing
underneath, see [Architecture](./architecture.md) and the
[Domain Model](./domain-model.md).

## Install

NusaShell is a single Go module, `github.com/jahrulnr/nusashell`. It has no
cgo dependencies — the secret store uses a pure-Go SQLite
(`modernc.org/sqlite`), so `go build` produces the whole product. Use the
Go version declared in `go.mod` or newer.

```sh
# Build from source — binary lands in ./nusashell
go build -o nusashell ./cmd/nusashell

# Or via the Makefile — binary lands in ./bin/nusashell
make build

# Build and run in one step
make cli

# WebUI (HTTP API + browser UI + WebSocket turns)
make serve
# or: nusashell serve [--port N] [--open]
```

`serve` binds `server.bind` (default `127.0.0.1`) on `server.port`
(default `10994`); `--port` overrides the port for one process. Configured
`server.hosts` values are the accepted `Host`/`Origin` names for HTTP and
the WebSocket upgrade — see [WebUI API contract](./api/contract.md).
`--open` points a desktop browser at the WebUI once the listener is up;
when a NusaShell already holds the port, it just opens that server's URL
instead of failing on the bind.

The Desktop app's native browser registers with this Core as a lease:
while Desktop is open it `PUT`s its private bridge every 5 s to
`/api/desktop/browser-bridge` (and `DELETE`s on quit), and every room's
browser tools — Web UI, the desktop window, channels, automations — use
Desktop's Chromium tabs instead of chromedp. The lease lives 15 s after
the last PUT; a Core restart drops it and Desktop re-registers on its
next tick. The credential is `desktop-bridge.key` in the Core's data
directory (`$XDG_DATA_HOME/nusashell/`, else `~/.local/share/nusashell/`;
Windows uses `LOCALAPPDATA` like `serve install`), mode `0600`, created
at startup when absent — never logged. See
[Desktop native browser](./api/contract.md#desktop-native-browser).

### Logging in

`server.auth` decides when the WebUI asks for the owner password:

| Value | Login |
|---|---|
| `auto` (default) | required when the server is reachable beyond this machine: `server.bind` is not a loopback address, or `server.hosts` names a host that is not `localhost` or a loopback IP |
| `on` | always required |
| `off` | never required; refused at startup when the server is reachable |

The first start that needs a login and has no password generates one and
prints it once — `serve` in the foreground writes it to stdout, and
`serve install`/`serve start` settle the password before asking the
service manager to start, so the password and the `nusashell password`
reset hint print even when the manager then fails. The generated password
is marked in the database; `serve status` reports the marker ("the owner
password in effect was generated") without ever printing the password
itself, and `nusashell password` both replaces it and clears the mark.
Set your own with:

```sh
nusashell password
```

It reads the new password twice with echo off (`--stdin` reads one line
from standard input) and logs out every open session. A signed-in page can
change it too, in Settings → General → Account, which asks for the current
one. To serve behind a
TLS reverse proxy, keep `server.bind` on `127.0.0.1` and name the address
the world reaches in `server.public_url` (an `http`/`https` URL with a
host, no credentials): its host is accepted like a `server.hosts` entry,
`serve --open` prefers it, and the login turns on by itself. The setting
opens no listener — it only declares where the proxy answers.

Running from source without building also works:

```sh
go run ./cmd/nusashell
```

Prebuilt Linux, Windows, and macOS binaries (amd64 and arm64) come from each GitHub
release. The installer downloads the latest one, verifies it against
`SHA256SUMS`, and runs `nusashell serve install` with any arguments it was
given:

```sh
curl -fsSL https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.sh | bash
curl -fsSL https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.sh | bash -s -- --no-service
```

```powershell
irm https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.ps1 | iex
powershell -ExecutionPolicy Bypass -File install.ps1 -NoService
```

On Linux, `install.sh` also checks for the system packages some features call:
`git` (projects and plugins), `unzip` (installing Kiro CLI), `jq` (agents
reading JSON files), and `ffmpeg` (offline voice input). When one is missing it lists them and asks whether to
install them; Enter means yes. Run as root, it installs them without asking.
Without a terminal or `sudo` it prints the command instead. The distribution in
`/etc/os-release` picks the package manager: apt-get, dnf, yum, pacman, apk, or
zypper. Core is installed first and stays installed whatever happens here.
The NusaShell Desktop `.deb` declares the same packages, plus `curl` and
`ca-certificates`, and recommends `ffmpeg` for offline voice input.
On Windows and macOS only `jq` is offered, through `winget` or Homebrew when
the machine has it and a terminal can answer; nothing depends on `jq`.

In Git Bash on Windows, `install.sh` hands over to `install.ps1` and accepts `--no-service`, `--no-migrate`, `--desktop`, and `--no-desktop`.

> **Known limitation — macOS is untested.** The release binaries, `scripts/install.sh` (including the NusaShell Desktop offer), the launchd LaunchAgent, and in-app update of Core and Desktop for macOS are built and unit-tested on Linux only. No maintainer has run them on a Mac.

On Linux amd64, Windows x64, and macOS with a graphical session, the
installers offer **NusaShell Desktop** after Core: on Debian, Ubuntu, and
other apt-based Linux from the signed NusaShell APT repository (`sudo apt
update && sudo apt upgrade` keeps it current), on other Linux systems with
glibc the newest `desktop-v*` release's AppImage, unpacked into
`~/.local/share/nusashell-desktop` (no root and no FUSE; run the installer
again to update it), on Windows x64 the newest `desktop-v*` release's NSIS `.exe`
(per-user, no elevation), on macOS (a login session, where `launchctl
managername` answers `Aqua`) the newest release's
`NusaShell-Desktop-<version>-mac-<arm64|x64>.zip`, unpacked into
`~/Applications/NusaShell.app`. Downloads are checksum-verified before
install. The macOS app is ad-hoc signed, not notarized: installed through
`install.sh` or updated from About it opens normally, but a `.dmg`
downloaded with a browser is quarantined, so macOS asks you to allow it
once in System Settings → Privacy & Security → Open Anyway. The prompt
defaults to yes on Enter; `n` installs Core only, and headless or
non-interactive runs install Core without waiting for input.
`scripts/install.sh` takes `--desktop` to force the Desktop install and
fails with a clear error when the machine cannot take it, and
`--no-desktop` to skip the offer; `scripts/install.ps1` takes the
equivalent `-Desktop` and `-NoDesktop` switches. The installers consume
these flags — they are never forwarded to `serve install`. Because
`irm | iex` cannot pass parameters, the PowerShell automation form is
`& ([scriptblock]::Create((irm https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.ps1))) -Desktop`.

Install that same binary for the current user. `nusashell serve install`
copies it to `~/.local/bin/nusashell` on Linux and macOS and to
`%LOCALAPPDATA%\NusaShell\bin\nusashell.exe` on Windows, then registers a
WebUI service with the host's service manager — a systemd user unit where
systemd is available, a [system service on OpenRC](#openrc), a launchd
LaunchAgent on macOS, a logon Task Scheduler task on Windows. The CLI and
the WebUI are one executable: the service is the binary launched with
`serve`, and it starts at login, or at boot with OpenRC. On Windows the install also copies
`nusashellw.exe` beside the CLI, a small GUI-subsystem launcher, and the
task runs that instead: a console program launched at logon opens a
console window, and closing that window stops the server — the launcher
starts `nusashell.exe serve` without one, and the console programs the
server starts (agents, MCP servers, git) open no window either.

Install and update are the same command: when a service is already
registered, `serve install` replaces the binary and restarts it onto
the new build — no `stop`/`start` round trip needed. A crashed or
stopped service is started rather than restarted.

On a fresh install, `serve install` looks for NusaMation data (in
`$NUSAMATION_DATA_DIR`, then `~/.nusamation`) and, when it finds a
`nusamation.db` and the storage dir is still empty, offers to migrate it:
an interactive install asks once, a scripted install prints the exact
`nusashell migrate nusamation` command instead. `--no-migrate` skips the
offer. The offer runs before the service is registered, so it never fights
the service for the storage lease; a NusaMation database with live WAL
state is never touched — the offer tells you to stop NusaMation and run the
CLI yourself. See [Migrating from NusaMation](#migrating-from-nusamation).

```sh
make install                            # build, install CLI, start WebUI at login
./nusashell serve install                 # same, from a binary you already built
./nusashell serve install --no-service    # CLI only
./nusashell uninstall                     # remove the binary and the service
```

Install also puts the directory on your `PATH`, so a new terminal finds
`nusashell` from any folder:

- **Linux and macOS:** a block between `# >>> nusashell >>>` and
  `# <<< nusashell <<<` at the end of `~/.bashrc`, `~/.zshrc`, or the login
  file (`~/.bash_profile`, `~/.bash_login`, or `~/.profile`), whichever your
  shells read. Fish gets its own file, `~/.config/fish/conf.d/nusashell.fish`.
  A file that already puts `~/.local/bin` on `PATH` stays as it is.
- **Windows:** an entry at the end of your account's `Path` environment
  variable. The system-wide one is not touched, so no administrator is needed.

The directory goes last on `PATH`, so nothing you have changes place.
Installing again adds nothing twice. Terminals that are already open keep their
old `PATH`; install prints the line for the current one. It also warns when
another copy of `nusashell` comes first. An in-app update replaces the binary
only: for an install from before 0.2.2, run
`nusashell serve install --no-service` once by its full path. That leaves the
service alone.

`uninstall` takes the block or the entry out again. On Linux and macOS it stays
while `~/.local/bin` still holds other programs, which may rely on it.

`nusashell serve start`, `stop`, and `status` manage that service through the
same manager port, `nusashell serve shortcut` re-syncs the menu launcher
entry described below, and `nusashell uninstall` removes the service and
the binary.
Before `start` (and during `install`) the CLI applies the owner-password
policy the service's config requires: when login is needed and no password
exists it generates one and prints it once on stdout with the reset hint —
before the manager is asked, so the secret is never lost to a failed
start. A config or storage the bootstrap cannot read refuses the command
before the manager is asked — `start`/`install` exit non-zero rather than
register a service that could demand a login nobody holds the password
to. `status` only reports whether the stored password was generated; it
reads an existing database without creating, migrating, or writing it,
and mints nothing.
`--linger` on `serve install` asks the manager to keep the WebUI running
after logout — on systemd that is `loginctl enable-linger`; Task Scheduler
and launchd have no equivalent. Without it, the service starts at login and stops when the
session ends. Config and data directories are left in place by uninstall.

The install also writes a per-user menu entry: a
`~/.local/share/applications/nusashell.desktop` launcher on Linux (with the
icon under `~/.local/share/icons/hicolor/256x256/apps/`) and a
`%APPDATA%\Microsoft\Windows\Start Menu\Programs\NusaShell.url` shortcut on
Windows. `uninstall` removes both. Only OpenRC gets a system-wide service. The listener
stays on loopback; open the URL install prints, or use `serve --open`.

When NusaShell Desktop is installed the `NusaShell` launcher entry opens
Desktop instead of the WebUI — `serve install` and `serve shortcut` write
the WebUI entry only while Desktop is absent, and removing Desktop leaves
the menu without a WebUI entry until `nusashell serve shortcut` writes it
back. On apt-based Linux, remove Desktop with `sudo apt remove
nusashell-desktop`, `sudo rm /etc/apt/sources.list.d/nusashell.list
/usr/share/keyrings/nusashell.gpg`, then `nusashell serve shortcut`. On other
Linux systems, close Desktop, then run:

```bash
rm -r ~/.local/share/nusashell-desktop
rm ~/.local/share/applications/nusashell-desktop.desktop
rm ~/.local/share/icons/hicolor/256x256/apps/nusashell-desktop.png
nusashell serve shortcut
```

### OpenRC

On Alpine and other systems that boot with OpenRC, the service is
`/etc/init.d/nusashell`. It runs as the user who installed it, starts at
boot, and restarts after a crash, up to five times a minute. One machine has
one NusaShell service, so a second user's install is refused.

OpenRC needs root to install, start, stop, or remove a service. As root, or
when `sudo` needs no password, NusaShell runs those steps itself. Otherwise
it prints the commands to run:

```console
$ nusashell serve install
nusashell: the service is not installed yet: OpenRC needs root for it. Run these commands, then open http://127.0.0.1:10994/:
  $ doas install -m 755 /home/alice/.config/nusashell/nusashell.openrc /etc/init.d/nusashell
  $ doas rc-update add nusashell default
  $ doas rc-service nusashell restart
```

Run them in a terminal outside NusaShell: stopping the service also ends
every command NusaShell started. Updating and restarting need no root,
because OpenRC starts the installed binary again when NusaShell exits.

- The log is `~/.local/state/nusashell/nusashell.log`.
- `serve install` replaces the service file. Put your own settings in
  `/etc/conf.d/nusashell`.
- The service gives its cgroup to your user, which lets NusaShell
  [limit supervised workloads](./adapters.md#exec-terminal-execution). This needs
  cgroup v2, the OpenRC default (`rc_cgroup_mode="unified"` in `/etc/rc.conf`).
- To remove NusaShell, run `nusashell uninstall`, then the commands it
  prints, then `nusashell uninstall` again.

### Windows and macOS

On Windows the service is a hidden Task Scheduler logon task:

```powershell
schtasks /Run /TN nusashell     # start now
schtasks /End /TN nusashell     # stop
nusashell serve status          # Task Scheduler state
```

On macOS the service is a per-user launchd LaunchAgent:

- Label `ai.nusashell.agent`; the registration is the plist
  `~/Library/LaunchAgents/ai.nusashell.agent.plist`.
- The managed process's stdout and stderr append to
  `~/Library/Logs/NusaShell/nusashell.log`.
- `RunAtLoad` starts the service at login, and `KeepAlive` restarts it
  after a non-zero exit.
- There is no linger equivalent: `serve install --linger` prints
  `nusashell: the launchd cannot keep the service running after logout;
  --linger skipped`.

Two soft dependencies are worth knowing about:

- `/diff` shells out to `git`; it only works in a workspace that is a git
  checkout.
- `/copy` uses the OS clipboard through `atotto/clipboard` — on Linux that
  means `xclip`, `xsel`, or `wl-clipboard` must be installed.

## Updates

`nusashell version` prints the build it is running, such as `nusashell 0.10.3`.
A build made without a release version prints `dev`.

The WebUI looks for a newer GitHub release and shows it in three places: a
pill in the conversation header, one toast per release, and the About section
in Settings. The server asks GitHub at most once an hour, and the page reads
that cache every 15 minutes. **Check for updates** in Settings always asks.
Dev builds never check.

**Update now**, in the update dialog or in About, asks **Install update?**
with the target version and then runs the install in the background. It
downloads the release for this platform, checks it against `SHA256SUMS`, and
replaces the binary only once the checksum matches. A progress bar follows
the steps. If the page reloads while an install is still running, the
progress comes back on its own. When the new version answers, the page
reloads.

On Windows the installed `.exe` is locked while the server runs, so the
updater stages `nusashell.exe.new` and a background PowerShell helper swaps it
after the old process exits, then starts the logon task (or the foreground
process). This works both for `serve install` service installs and a
foreground `nusashell serve`.

The restart depends on how the WebUI runs:

- Under a service manager (`nusashell serve install`), the manager restarts the
  unit.
- In a foreground `nusashell serve`, the process replaces itself with the new
  binary, which cuts off any turn still streaming. Output already published
  to the client, up to its last second, is in the room's history and comes back
  as an interrupted reply on the next boot; whether the turn continues is the
  ordinary restart/auto-continue decision.

**NusaShell Desktop** has its own section in About on Windows and macOS. It compares the installed Desktop with the newest `desktop-vX.Y.Z` release. **Install & reopen** downloads the release file for this machine and checks it against that release's `SHA256SUMS`. On Windows it runs `NusaShell-Desktop-<version>-win-x64.exe` silently; on macOS it unpacks `NusaShell-Desktop-<version>-mac-<arm64|x64>.zip`, quits Desktop, and swaps `~/Applications/NusaShell.app`. Either way the Desktop window closes and reopens on the new version, and Core keeps running. On Linux, About does not update Desktop. On apt-based systems, `sudo apt update && sudo apt upgrade` updates it; on others, close Desktop and run the installer again with `--desktop`. If the installer says Desktop is still running, choose **Quit** in its tray icon.

There is no rollback. If the new binary does not start, install the previous
release's binary from its GitHub release page with `nusashell serve install`.
In-app install is available for Linux, Windows, and macOS release builds
(the Windows build downloads `nusashell-windows-<arch>.exe` and restarts
the logon task; the macOS build downloads `nusashell-darwin-<arch>` and
restarts the LaunchAgent). **Skip this version** hides the notice for that
release only, and About can show it again.

## Where things live

The client locates one config file and one data directory.

- **Config file** — depends on which binary is running. The copy at
  `~/.local/bin/nusashell` (`nusashell serve install`, `make install`) defaults to
  `~/.config/nusashell/config.json` (`$XDG_CONFIG_HOME/nusashell/config.json`
  when that variable is set), including when a `.env` in the working
  directory names some other file. A source build (`./bin/nusashell`,
  `go run`, `make cli`) still lets that `.env` set `CONFIG_PATH`. An
  exported `CONFIG_PATH` wins over both. The installed file's `storage.dir`
  is `~/.local/share/nusashell` (`$XDG_DATA_HOME/nusashell` when set), so the
  CLI and the login WebUI share one store. When a source build has no
  `CONFIG_PATH` and the user file does not exist yet, the process runs on
  built-in defaults and `nusashell config path` prints `(no config file —
  running on defaults)`. A configured path that does not exist yet is
  written once by `serve` and `config set`: `nusashell: no config
  found; wrote defaults to <path>`. Read-only admin commands never create
  it. On Windows the installed binary defaults to
  `%APPDATA%\nusashell\config.json` and data
  `%LOCALAPPDATA%\nusashell`; the same exported `CONFIG_PATH` override
  applies.
- **`.env`** — before reading `CONFIG_PATH`, the process loads
  `KEY=VALUE` pairs from a `.env` file in the launch directory (comments
  with `#` allowed, quotes stripped). Real environment variables win over
  `.env` entries. Keys that steer child processes or path resolution are
  refused — `LD_*`, `DYLD_*`, `BASH_ENV`, `ENV`, shell-option and
  language-loader hooks (`NODE_OPTIONS`, `PYTHONSTARTUP`, `PERL5OPT`,
  `RUBYOPT`, `*_JAVA_OPTIONS`, …), language library paths (`PYTHONPATH`,
  `NODE_PATH`, `PERL5LIB`, `RUBYLIB`, `GEM_HOME`), `IFS`/`CDPATH`/
  `GLOBIGNORE`, all `XDG_*`, process steering (`PATH`, `HOME`, `TMPDIR`,
  `GIT_SSH_COMMAND`, `SSH_ASKPASS`, `LESSOPEN`, `EDITOR`, `VISUAL`,
  `PAGER`), and the provider-wire controls (`*_PROXY`, `SSL_CERT_*`,
  `*_CA_BUNDLE`, `NODE_EXTRA_CA_CERTS`) — a checkout's `.env` must never
  inject into tool subprocesses, redirect where the binary looks for
  config and data, or sit on the wire the provider keys travel. The shipped
  `.env.example` contains exactly one line: `CONFIG_PATH=./data/config.json`.
- **Owner profile** — `soul.md` (the assistant's voice and character) and
  `user.md` (who the owner is) sit in the config file's directory, up to
  8 KiB each, mode `0600`. Settings → Profile edits them, as does
  `PUT /api/profile` or any editor; every thread reads the change from its
  next message. An empty file is removed.
- **Data directory** — `storage.dir` in the config file. The tag default
  is `./data`, relative to the working directory, which is what a checkout
  uses when its `.env` points `CONFIG_PATH` at `./data/config.json`. The
  file created by `nusashell serve install` stores an absolute directory instead.
  Created on demand. Everything persistent lives under it:

| Path under `storage.dir` | Contents |
|---|---|
| `providers/<id>.json` | one document per configured provider |
| `secrets.db` | SQLite secret store for vaulted API keys, sealed (mode `0600`) |
| `secrets.key` | the AES-256 key that seals `secrets.db` (mode `0600`) |
| `conversations/<id>/` | `meta.json` plus `active.jsonl` and sealed `N.jsonl` segments |
| `logs/` | the server's own log `server-YYYY-MM-DD.log` (one file per local day, last 7 kept) and provider diagnostics: `active.jsonl` plus rotated segments |

The provider files store credential *references* (`env:VAR` or
`secret:provider/<id>/api_key`), never key material. Vaulted keys sit in
`secrets.db` sealed with AES-256-GCM under `secrets.key`. A copy of the
database alone reveals nothing; whoever can read both files can read the
keys, so protect the directory and back the two files up together.
Losing `secrets.key` loses every vaulted value: set them again.

## Migrating from NusaMation

NusaMation keeps everything in one data directory (`~/.nusamation` unless
`--data-dir`/`$NUSAMATION_DATA_DIR` says otherwise): `nusamation.db`, `secret.key`,
`workspace/`, `uploads/`, `browser-recordings/`, and `whatsapp.db`. NusaShell
imports that data into a storage directory that is still empty — it never
merges, edits, or resumes anything that is already there.

The install-time offer covers the common case. If you skipped it or forgot it,
run the command yourself against the **stopped** data directory. Do not copy
the directory first: NusaMation stores absolute upload paths inside it, so a
copy makes them point outside the source root and the import refuses with
`SOURCE_PATH_ESCAPE`. The [migration tutorial](tutorials/migrate-from-nusamation.md)
walks through the steps.

```sh
nusashell migrate nusamation --from '/home/me/.nusamation' --into '/home/me/.local/share/nusashell'
```

Both paths must be absolute and must not overlap. `--into` must be the
`storage.dir` from your config (`CONFIG_PATH`, default
`~/.config/nusashell/config.json`); when the config does not exist yet, the
given directory is authoritative and the default workspace
(`~/nusashell/workspace`) is used.

Modes:

```sh
nusashell migrate nusamation --from <dir> --into <storage> --dry-run   # report only, writes nothing
nusashell migrate nusamation --from <dir> --into <storage>             # import, then verify
nusashell migrate nusamation --from <dir> --into <storage> --verify    # re-check a finished import
nusashell migrate nusamation --from <dir> --into <storage> --only agents,mcp,secrets
```

`--dry-run` prints per-surface counts and every item it would skip or cannot
represent, and changes neither side. A real run writes the imported objects,
then a receipt; running it a second time against the same source is an
idempotent no-op. `--verify` re-reads the target and compares it with the
receipt, ID map, and ledger — it never repairs anything, and you must pass the
same `--only` list the import used. Exit code `0` means complete or verified,
`3` means a durable partial result (see the per-surface issues), `1` an
operational refusal, `2` a usage error.

Surfaces (dependencies pull each other in automatically):

| Surface | What is imported |
|---|---|
| `agents`, `mcp`, `secrets` | agent records, global MCP servers, and their env/header values into the secret store |
| `settings` | channel settings documents, the Telegram bot token, per-agent defaults |
| `projects`, `workspace` | project folders (paths under the old workspace are remapped) and the workspace tree into `<boss.workspace>/<source-directory-name>/` |
| `conversations`, `messages`, `labels` | rooms with their full transcripts, message parts and tool calls, labels (an empty label becomes a generated `room-…` label; a duplicate label is renamed, and the import is partial) |
| `uploads` | upload files plus the attachments that reference them |
| `automations`, `automation-runs` | definitions with the next run recalculated, terminal run history |
| `approval-rules` | only rules that map exactly; anything broader is reported, never widened |
| `channel-links`, `channel-history` | chat links and the searchable WhatsApp message index |
| `browser-history`, `browser-logins` | exact visit rows, saved logins (passwords re-sealed) |

`whatsapp-device` is not migrated: transferring a linked-device identity is
not supported yet (the surface stays refused by policy), so re-pair the device
after migrating.
Sessions, pending approvals, ACP session handles, browser profiles, browser
recordings, and generated caches are excluded by design — log in again and re-approve.

Control files land in `<storage>/migrations/nusamation/`: `receipt.json`,
`id-map.json`, `ledger.jsonl`, and immutable `revisions/`. Keep them; a
receipt plus its ledger is what a resumed run and `--verify` read. A failed
run keeps its marker (`<storage>/migrations/in-progress.json`) and a `failed`
receipt; re-running the same command resumes the unfinished objects with the
same target ids. Never delete or hand-edit those files.

Notes that matter in practice:

- A source with `nusamation.db-wal` or `-shm` is refused (`SOURCE_SNAPSHOT_NOT_CLEAN`):
  stop NusaMation first.
- An import that an earlier release started with the `browser-recordings`
  surface cannot be resumed or checked with `--verify` here
  (`MIGRATION_SELECTION_CONFLICT`): finish it with the release that started it.
- Telegram and channel credentials are re-sealed into the target secret store;
  nothing is printed, and the CLI and control files never contain a secret
  value.
- The full contract — schemas, exit codes, error identifiers — is in
  [migrate-nusamation.md](migrate-nusamation.md).

## First run

The fastest path is the wizard:

```sh
nusashell onboard
```

`onboard` requires an interactive terminal; scripted setups use
`nusashell provider add` directly. The wizard asks for a provider id
(default `openai`), a wire style picked by number, an endpoint (the
default is `https://api.openai.com/v1`, or `https://api.anthropic.com/v1`
when you pick the `messages` style), a comma-separated model list, and an
API key typed on a hidden prompt. It writes exactly what
`provider add` would.

Then start the WebUI and open the address it prints:

```sh
nusashell
```

If only one healthy provider exists, the composer selects it on your first
message; the same goes for a provider with exactly one listed model.
Otherwise pick a model in the composer's model picker, which lists every
provider and every agent side by side.

## Managing providers: `nusashell provider`

A *provider* is a configured API endpoint — OpenRouter, OpenAI,
Anthropic, Gemini, a local server: endpoint, wire style, credential, and a
catalog of model ids. An aggregator provider such as OpenRouter can also
pin the *upstream* that serves a model (DeepInfra, Together, …), and an
OpenAI (`api.openai.com`) provider uses the same pin for its service tier
(Standard `default`, Flex `flex`, Fast `priority`, Ultrafast `ultrafast`; unpinned
follows the OpenAI project's setting). The WebUI picks it per turn. These commands manage them:

```text
nusashell provider list                sanitized table of all providers
nusashell provider show <id>           detail plus the model catalog
nusashell provider add <id> [flags]    register a new provider
nusashell provider set <id> [flags]    edit fields; key flags rotate the credential
nusashell provider model set <provider-id> <model-id> [flags]
                                      set one model's type, and set or clear
                                      its usable context window
nusashell provider delete <id>         remove the provider and its vaulted key
```

`list` prints one row per provider — id, display name, style, model count,
key state, and a `broken` marker when the record can't be used. `show`
adds the endpoint, the stream flag, and one line per model. Neither ever
prints key material; the key column shows `key-set`, `no-key`, or the
stored reference (`env:VAR`, `secret:…`).

### `add` / `set` flags

The flag surface is identical for both commands (`admin/provider.go` is
the source of truth):

| Flag | Meaning |
|---|---|
| `--style <s>` | wire style: `completion`, `responses`, `messages`, or `generatecontent` |
| `--endpoint <url>` | provider base URL — the adapter appends its path |
| `--name <name>` | display name; defaults to the id |
| `--models a,b,c` | replace model ids; retained ids keep their settings |
| `--model <m>` | alias for `--models` with a single entry |
| `--stream` / `--no-stream` | toggle streaming (on by default) |
| `--aggregator <a>` | the self-hosted aggregator the endpoint runs: `omniroute`, `9router`, or `none` |
| `--key-env <VAR>` | store an `env:VAR` reference, resolved at send time |
| `--key <literal>` | vault a literal key — visible in `ps` and shell history |
| `--key-stdin` | read one key line from stdin, hidden on a TTY |
| `--clear-key` | drop the credential entirely (`set` only) |
| `--cloud-adc` | sign in with Google Application Default Credentials |
| `--cloud-sa-stdin` | read a Google service-account JSON document from stdin |

Rules that bite:

- Exactly one credential flag per invocation; combining `--key` with
  `--key-env`, or either with a `--cloud-*` flag, exits with a conflict
  error.
- `--cloud-adc` and `--cloud-sa-stdin` write a `cloud_identity`
  credential — for Google Cloud providers such as Vertex AI. ADC resolves
  through the machine's default chain (`gcloud auth
  application-default login`, `GOOGLE_APPLICATION_CREDENTIALS`, or the
  GCE metadata server); the service-account document vaults under
  `provider/<id>/cloud_identity` and never echoes back. Access tokens
  mint at send time through the vendor's chain — nothing refreshed is
  stored — and a machine with no usable identity fails calls with the
  needs-sign-in refusal.
- `add` refuses an existing healthy id — use `set` to edit. It does
  accept an id whose stored record is corrupt, because re-adding is the
  repair path.
- `set` is read-modify-write: flags you pass replace fields, everything
  else keeps its stored value. `--models` replaces the list of model ids,
  keeping the settings of ids that stay. New ids start without overrides;
  the provider catalog still merges on save.
- `set` and `provider model set` refuse a record that cannot be read —
  repair it with a full `add` or `delete` it. A provider whose key ref
  (`env:NAME` or a vaulted secret) does not resolve in the shell running
  the command is still edited: the ref is kept as stored, and the catalog
  is not refreshed (`catalog not refreshed: the key … does not resolve in
  this shell`). `list` still marks it `broken` there, because a process
  without the key cannot call it.
- `nusashell provider set` keeps the warn and bad levels; they are set in
  the provider settings dialog.
- On a TTY, `nusashell provider add <id>` with missing fields drops into the
  same prompts the wizard uses, including a hidden API-key prompt.
  Piped stdin requires `--style` and `--endpoint`.
- `delete` also removes the canonical vault entry
  (`secret:provider/<id>/api_key`) and warns when another provider still
  references it.
- The provider's `/models` catalog is the source of truth for `api`
  provenance: a successful, non-empty save, catalog import, or hourly
  refresh drops catalog-imported ids the provider stopped listing, and
  the CLI prints the removed ids. Ids you type — `--models` entries not
  already stored — are `owner` provenance and are never pruned; an id
  already in the record keeps its stored provenance either way. A failed
  or empty catalog changes nothing. Provider files written before the
  flag existed read a missing `addedBy` as `api`, so a pre-flag
  hand-typed id can be pruned once on the first successful refresh —
  adding it again stores `owner`.

Example — register OpenRouter with the key vaulted via stdin:

```sh
nusashell provider add openrouter --style completion \
    --endpoint https://openrouter.ai/api/v1 \
    --models "anthropic/claude-sonnet-4,openai/gpt-5" \
    --key-stdin
```

Or keep the key in the environment instead:

```sh
nusashell provider set openrouter --key-env OPENROUTER_API_KEY
```

An `env:` reference is resolved on every send, so rotating the variable
needs no CLI action — but a provider pointing at an unset variable is
marked `broken` in `list` and cannot be selected in the WebUI until the
variable exists.

### Set one model's usable context window

```sh
nusashell provider model set openrouter anthropic/claude-sonnet-4 --usable-window 128000
nusashell provider model set openrouter anthropic/claude-sonnet-4 --clear-usable-window
nusashell provider model set ollama embeddinggemma --type embedding
```

Pass at least one flag; `--type` combines with either window flag. `--type`
takes `text`, `text-speech`, `embedding`, `image`, `video`, `speech`,
`transcription`, `audio`, `music`, `rerank`, `decision`, or `realtime`. `text-speech`
declares a model that serves both text chat and the provider's speech
endpoint; audio output alone never implies it. The model must already
be in the provider's
catalog. The override must be positive and cannot exceed the model's maximum
context window, when known. It limits compaction budgeting without changing
that maximum. The command prints the updated model row; `provider show`
displays the same `usable=` value, and Settings → Providers shows it as
**Usable window (tokens)**. Clearing the override returns to budgeting from
the advertised maximum. Catalog refreshes preserve the override for models
that remain in the catalog. A type you set stays: a catalog refresh does not
change it.

### Styles, honestly

`--style` accepts `completion`, `responses`, `messages`, and
`generatecontent` — the enum values in
`infrastructure/domain/enum/style.go`, and all four have adapters wired in
`cmd/nusashell/wire.go`. Pick the wire your endpoint speaks:

- `completion` — OpenAI-shaped `POST <endpoint>/chat/completions`; covers
  OpenAI, OpenRouter, DeepSeek, Groq, xAI, Mistral, and the compatible
  long tail.
- `responses` — OpenAI's Responses API at `POST <endpoint>/responses`.
- `messages` — Anthropic at `POST <endpoint>/messages` (`x-api-key` auth).
- `generatecontent` — Gemini at
  `POST <endpoint>/models/{model}:generateContent` (`x-goog-api-key`).

A style is the text wire only: it never changes the provider's model list or
its generation surfaces, so changing `--style` keeps every imported model id
as it was. The catalog and the other surfaces follow the provider's API
family (`Provider.APIFamily()`) instead — see
[Adapters](./adapters.md#what-a-style-does-not-change).

See [Adapters](./adapters.md) for what each wire carries and where new
styles plug in.

## Managing settings: `nusashell config`

The config file holds tunables — never credentials — under these sections:

| Key | Type | Default | Effect |
|---|---|---|---|
| `conversation.mailbox_cap` | int | `128` | queued-job capacity per conversation |
| `conversation.max_turn_steps` | int | `512` | tool-call loop cap per turn |
| `conversation.slow_down` | duration | `"0s"` | pause before each model call of a provider thread, for a tightly rate-limited provider; a retry waits at least this long too. `0s` is off; more than `1m` is lowered to `1m`. Applies at once, also to running turns |
| `conversation.compact_budget_pct` | int | `80` | percent of the model's input budget that triggers compaction |
| `conversation.compact_keep_tail` | int | `4` | messages kept live across a compaction |
| `conversation.prompt_cache_ttl` | `""`/`"5m"`/`"1h"` | `""` | turns on chat-completions `prompt_cache_options`, and sets the ttl of the `cache_control` that Anthropic Messages requests always carry, when the model's catalog (or a manual `promptCacheTtl` on the provider model) declares that token. Empty turns the first off and leaves the second at the model's `promptCacheTtl`, else `5m`. It decides only what is requested: idle compaction resolves the cache lifetime itself — the requested ttl, else the model's `promptCacheTtl`, else what the provider publishes, else `5m`. Applies to the next submitted job; no restart. See [Prompt cache](api/contract.md#prompt-cache) |
| `conversation.idle_compact` | `"on"`/`"off"` | `"on"` | compacts a provider room shortly before the prompt cache its last turn warmed expires, so the next message does not cache the whole history again. Skipped while the thread waits for a background run or sidekick that will wake it. Applies to the next turn that ends. See [Idle compaction](api/contract.md#idle-compaction) |
| `conversation.idle_compact_lead` | duration | `"60s"` | how long before the cache expires the idle compaction starts; a value under `30s` is raised to `30s` |
| `conversation.idle_compact_min_tokens` | int | `32000` | smallest estimated context an idle compaction runs for |
| `conversation.cache_keep_alive` | `"on"`/`"off"` | `"on"` | while a provider thread waits for a background run or sidekick that will wake it, sends its last request again with a 16-token output cap shortly before the prompt cache expires, as long as that costs less than caching the history again. Uses `idle_compact_lead` and `idle_compact_min_tokens`. See [Cache keep-alive](api/contract.md#cache-keep-alive) |
| `conversation.auto_continue` | bool | `false` | server default for resuming an interrupted turn by itself; a room's own `autoContinue` pick (`inherit`, `on`, `off`) follows or overrides it. A tool call without terminal output never resumes automatically because the harness would have to run it again |
| `service.connect_timeout` | duration | `"15s"` | deadline for DNS lookup and TCP connection; the same bound applies to the TLS handshake; read at startup, so changes require a restart |
| `service.header_timeout` | duration | `"2m0s"` | deadline for the provider's response headers; read at startup, so changes require a restart |
| `service.idle_timeout` | duration | `"90s"` | per-progress deadline on streaming and unary response bodies; read at startup, so changes require a restart |
| `terminal.memory.max` | size | `"0B"` | memory that supervised shells, agent terminals, hooks, and local agents may use together, such as `"16GiB"`; `0` is 80% of RAM. Read at startup, so changes require a restart |
| `agents.idle_timeout` | duration | `"5m0s"` | how long an agent's process may run no turn before the server stops it (at least `1m`); the next message starts it again. Read every minute, so a change needs no restart. An agent set `--auto-start` is never stopped |
| `storage.dir` | string | `"./data"` | the data directory above |
| `automation.workspace` | string | `"~/nusashell/automation"` | root under which each project-less automation keeps its own folder. It must be absolute or start with `~/`, applies to rooms a run newly binds and to a previously unbound reused room, and never moves a room that already has a workspace or belongs to a project |
| `log.max_lines` | int | `2000` | rotate `active.jsonl` past this many records |
| `log.max_files` | int | `9` | cap on compressed archives (10 files including active); oldest are pruned |
| `leaderboard.thresholds.arena.frontier_min` / `.mid_min` | number | unset | LMArena cutoffs in Elo rating units — the only benchmark source: a matched model is `frontier` at/above `frontier_min`, `mid` at/above `mid_min`, `small` below. A bound left unset follows the fetched snapshot: 100 points below its best rating for `frontier_min`, 200 below for `mid_min` |
| `leaderboard.overrides` | map | `{}` | `"<providerId>:<modelId>"` → `frontier`, `mid`, or `small`; an owner override wins over every fetched score and needs no benchmark match |
| `leaderboard.aliases` | map | `{}` | `"<providerId>:<modelId>:<effort>"` (effort = `default` or an effort level) → the exact upstream Arena display name; pins the Arena row for that provider row, and a pinned name absent from the cache reports `alias_not_found` |
| `skills.runtime_prefetch` | `"on"`/`"off"` | `"on"` | prepare the skills' Python and the `office2pdf` converter in the background when the server starts, after an install or an update; about 280 MB on disk. `off` leaves the download to the first skill script that runs. Read at start. See [Python runtime](adapters.md#python-runtime) |
| `websearch.enabled` | `"on"`/`"off"` | `"on"` | offer the web tools to models — `web_search`, `web_fetch`, `web_search_media`, and `web_search_products`/`web_search_places` while Serper is enabled with a key; read live |
| `websearch.backend` | string | `"auto"` | who serves searches: `auto` (the thread's provider when it has web search, else the metasearch), `searchwire` (always the metasearch), `provider` (the provider in `websearch.provider`), `acp` (the agent in `websearch.agent`; fetch stays on the metasearch) |
| `websearch.provider` / `websearch.model` | string | `""` | the provider for `backend: provider`, and the model it searches through (OpenCode and a ChatGPT plan need one) |
| `websearch.agent` | string | `""` | configured agent for `backend: acp` |
| `websearch.agent_options` | array | `[]` | ordered session picks over the agent defaults, for example `[{"id":"model","value":"…"},{"id":"reasoning_effort","value":"high"}]` |
| `websearch.limit` | int | `0` | results per search, at most 50; `0` is the library's 10 |
| `websearch.timeout` | duration | `"0s"` | per-source timeout, `1s`–`2m`; `0s` is the library's 10 s |
| `websearch.max_response_bytes` | int | `0` | page text a fetch keeps; `0` is 20000 |
| `websearch.max_raw_bytes` | int | `0` | largest download a fetch reads; `0` is 10 MiB |
| `websearch.user_agent` | string | `""` | User-Agent of every request; empty is the library's |
| `websearch.<brave\|serper\|tavily\|pixabay\|pexels\|youtube\|google>.enabled` | `"on"`/`"off"` (`tavily` also `"auto"`) | Brave `"on"`, Tavily `"auto"`, the rest `"off"` | use the source; Serper, Tavily, Pixabay, Pexels, YouTube, and Google do nothing without a key. Tavily `"auto"` joins the default search whenever a key resolves, `"on"` pins it, `"off"` vetoes it even with a key |
| `websearch.<source>.key_ref`, `websearch.github.token_ref` | string | `""` | `env:NAME` or a vault reference — never the key itself; empty reads the source's usual variable (`BRAVE_SEARCH_API_KEY`, `SERPER_API_KEY`, `TAVILY_API_KEY`, `GITHUB_TOKEN`, `PIXABAY_API_KEY`, `PEXELS_API_KEY`, `YOUTUBE_API_KEY`, `GOOGLE_API_KEY`) |
| `websearch.github.enabled` / `websearch.github.search_issues` | `"on"`/`"off"` | `"on"` | search GitHub repositories, and issues and pull requests too |
| `computer.enabled` / `computer.pace` / `computer.overlay` | bool / `"natural"` or `"fast"` / bool | `false` / `"natural"` / `true` | computer use — whether threads may see this computer's screen and drive its mouse and keyboard through Optimus, how fast Optimus acts, and the pointer ring it shows while driving; read live, and normally set on Settings → Computer use — see [Computer use](tutorials/computer-use.md) |
| `llama.enabled` / `llama.idle_minutes` / `llama.max_loaded` | bool / int / int | `true` / `5` / `0` | local models — whether NusaShell runs its llama.cpp server once one is installed (off keeps the models and their roles), how long an unused model stays in memory (`0` keeps it), and how many may be in memory at once (`0` goes by the computer's memory); read live, and normally set on Settings → llama.cpp → Runtime — see [Local models](tutorials/local-models.md) |
| `browser.showAgentPages` | bool | `true` | whether NusaShell opens the local pages a thread's agent turn starts — a dev server, for one — and a single document or image the turn produced; each opens in the thread's browser tab by itself. Read when a turn starts, so a change applies to the next turn; normally set on Settings → Browser — see [The threads' browser](#the-threads-browser-nusashell-browser) |

A source's key is stored from Settings → Web search, which keeps a pasted
key in the vault and writes only its reference; `config set
websearch.brave.key_ref env:MY_BRAVE_KEY` points at a variable instead.
Startpage and Wikipedia are always searched and take no key. Openverse,
Wikimedia Commons, and Internet Archive are always part of media search and
take no key; the keyed media sources — Pixabay, Pexels, and YouTube —
default off and turn on when a key is stored. YouTube with no key of its
own borrows the Google Cloud key while `websearch.google.enabled` is on;
a dedicated `websearch.youtube.key_ref` always wins. The Google Cloud key
is one credential for the opt-in text sources — Developer Knowledge,
Books, and Fact Check — and that YouTube fallback; the APIs must be
enabled in the key's Google Cloud project first, and nothing probes them.
An enabled Serper source with a key also registers the opt-in `serpernews`/`serperscholar`
search sources, the Serper image/video media source (licences unknown —
Google reports none), and the `web_search_products`/`web_search_places`
tools; those run only when a call names them, so ordinary searches spend
no extra Serper credits. The `websearch` section is read on every tool
call, so its changes need no restart.

Durations decode with `time.ParseDuration` — `"30s"`, `"5m"`, `"1m30s"`
are all valid; a bare number is raw nanoseconds, which nobody wants, so
quote a string.

Subcommands:

```text
nusashell config show                 effective config — file values over defaults
nusashell config path                 resolved config file path (or "(no config file…)")
nusashell config set <key> <value>    patch one dotted leaf
nusashell config unset <key>          remove an override; defaulted keys reset to their default
nusashell config validate             decode check on the file
```

`set` takes a dotted leaf (`service.idle_timeout`), decodes the value as
a JSON literal (`5`, `true`, `"2m"`), and falls back to a plain string
for bare text — so `nusashell config set service.idle_timeout 2m` stores
`"2m"`. `null` is refused. `set` requires a real leaf in the schema —
typos fail instead of planting dead keys. A `server.*` write whose
candidate would require the owner login while the storage holds no owner
password is refused with `owner_password_required` — the same guard the
WebUI's settings PATCH applies — so `config set server.bind 0.0.0.0`
cannot lock out a UI-only owner; set a password first
(`nusashell password`). The storage it checks resolves `storage.dir` the
way the server it will run under resolves it: the registered install's
service working directory — the home directory — for the user config,
the process working directory for a custom `CONFIG_PATH` or a source
build, so run `config set` from the directory the server runs from when
`storage.dir` is relative. `unset` removes an existing key
from the input document, including unknown keys left over from removed
fields or comment-as-field additions;
normalization restores its default when one exists. The file is rewritten
atomically as the full normalized document, so what
lands on disk is exactly what the loader computes (durations come back
canonical: `2m` becomes `"2m0s"`). Both `set` and `unset` print
"takes effect on next start"; in practice the server re-reads the
`conversation` section before each turn, while `service`, `storage`, and
`log` bind once at startup.

Strictness is split deliberately: the server refuses to boot on a file that
fails decode — malformed JSON, a mistyped known key, trailing garbage,
**or an unknown key** are errors, not warnings; a typo fails loudly
instead of silently tuning nothing. `config validate` applies the same
strict check and names the offending key. The editor commands are the
repair path: `config set`/`unset` decode the known subset leniently, so a
file carrying stale or comment-as-field keys can still be patched — the
schema-ordered rewrite prunes the unknowns on write.

## Managing agents: `nusashell agent`

An *agent* is an external CLI that speaks the Agent Client Protocol over
stdio and runs a turn with its own tools — Claude Agent, Codex, Gemini
CLI, OpenCode, and others. NusaShell launches one process per agent, keeps
one agent session per conversation, and asks you before the agent runs a
tool unless the agent's approval policy already allows it.

```text
nusashell agent list                   configured agents
nusashell agent show <id>              one agent; environment values stay hidden
nusashell agent detect [--add]         known agent CLIs on PATH; --add registers the new ones
nusashell agent add <id> --command C   register an agent
nusashell agent set <id> [flags]       change fields; unspecified ones keep their value
nusashell agent remove <id>            delete an agent and its vaulted values
```

Runtime commands talk to the running server (`--addr HOST:PORT`, else
`$NUSASHELL_ADDR`, else the configured port). With no server, they say so
and exit non-zero.

```text
nusashell agent probe <id>                 start the stored agent once, list its models, stop it
nusashell agent probe --command C [--arg A]… [--env NAME=VALUE]…
                                           prove a candidate before `agent add`
nusashell agent status <id> [--json]       process state, pid, sign-in, last error
nusashell agent models <id> [--json]       stored model list; does not start the agent
nusashell agent options <id> [--json]      session options the agent offers
nusashell agent catalog [--json]           agent CLIs NusaShell can install on this host
nusashell agent restart <id>               stop the process; the next turn starts it again
nusashell agent authenticate <id> --method M
nusashell agent logout <id>                sign out and stop the process
```

A probe of a stored agent runs with its stored environment, vaulted values
included. The server resolves them, so the CLI never sees a secret. A probe
is bounded by the server's 90-second deadline. When the agent does not
answer, it prints `timed out` with the server's reason. It exits 0 only when
the agent is usable. `restart` and `logout` print the agent's state before
and after. `authenticate` without `--method` lists the agent's sign-in
methods. A method that runs in a terminal is refused here: sign in with it
from Settings → Agents in the web app. While `authenticate` waits, the
command watches the agent's status; when the agent asks for a sign-in
page — Codex's device-code flow does — it prints `open: <url>` and the
agent's message (the code to enter) once, then keeps waiting.
Updating an agent has no command: open it in Settings → Providers → ACP
agents in the web app.

Flags for `add`/`set`: `--name`, `--command`, `--arg` (repeat; replaces all
arguments on `set`), `--clear-args`, `--env NAME=VALUE` (repeat; the value
is vaulted in the secret store, or `env:VAR` reads the server's
environment), `--env-rm NAME`, `--auto-start` / `--no-auto-start` (keep the
agent's process running from the server's start, or let it stop after a few
idle minutes, the default), `--default ID=VALUE` (repeat; a session option a
thread of this agent starts with unless it picks its own — replaces all on
`set`; `--clear-defaults` drops them; the WebUI lists the options and checks
them), and `--policy ask|auto_safe|auto_all`:

| Policy | Behavior |
|---|---|
| `ask` | every permission request becomes an approval card in the WebUI |
| `auto_safe` | reads, searches, fetches, and thinking run; anything that changes state asks |
| `auto_all` | every request is allowed |

Log in with each agent's own CLI before first use. A running server picks
up changes on the agent's next turn.

## Machines over SSH: `nusashell ssh`

The machines threads can run on live in local storage; no server needs to
run. `add` saves one and connects to it, `check` connects again, and `trust`
accepts the host key `check` showed.

```sh
nusashell ssh add --name "Build box" --host build.example.com --user deploy --folder /srv/app
nusashell ssh trust "Build box" --fingerprint SHA256:…
nusashell ssh list
nusashell ssh edit "Build box" --folder /srv/other
nusashell ssh delete "Build box" --yes
```

A machine signs in one way. Without a sign-in flag it uses this computer's
keys: `ssh-agent` and the default keys in `~/.ssh`, or the file `--key`
names (a protected one works through `ssh-agent`). The other two ways keep
their secret in NusaShell's encrypted vault:

```sh
nusashell ssh add --name web --host web.example.com --user deploy --password-stdin
nusashell ssh edit web --store-key ~/keys/web_ed25519 --passphrase-stdin
nusashell ssh edit web --key ""     # back to this computer's keys
```

`--store-key` copies the key, so the file is not needed afterwards. A secret
is read from stdin, never from a flag, and nothing shows it again. Aliases in
`~/.ssh/config` are not read. The machine needs a
POSIX shell, or Windows with its built-in OpenSSH Server, and SFTP, nothing
else. Host, port, and user are fixed once
added. `delete` keeps the machine's threads and forgets the memories that hold
only on it. `check`, `trust`, and `add` end with the state: `ready`,
`unknown_host`, `changed_host`, `auth_failed`, `unreachable`, or
`unsupported`; `check` and `trust` exit 1 when it is not `ready`.

See [Run a thread on another machine](tutorials/ssh-machines.md). Containers are
managed in the WebUI: [Run a thread in a container](tutorials/docker-machines.md).

## Managing personas: `nusashell persona`

Personas — how a room's assistant approaches its work — live in local
storage; no server needs to run. `list`/`show` read them, `create`/`edit`
write the same fields the WebUI's editor does (name, icon, description,
instructions, and one suggested model side), `delete` removes an
owner-made one, and `reset` returns a built-in to how it ships.

`create`/`edit` take `--learned-style` or `--no-learned-style` to set the
persona's **Use learned style** toggle — whether the `## Learned style`
block the nightly memory pass keeps reaches this persona's section. Only
the flag given moves; a new persona defaults to off and a built-in reset
returns the shipped value (`on` for `default`, off for the rest).

## Managing model combos: `nusashell combo`

A *combo* is a list of models that stand in for each other: a turn starts at
the model the mode picks, and the next one goes on when it cannot answer.
Like `fusion`, these commands work on local storage directly; no server needs
to run. See [Keep an answer coming with a model combo](tutorials/combos.md).

```text
nusashell combo list [--json]             every combo: id, name, mode, models
nusashell combo show <id|name> [--json]   one combo in full, with where a model is passed over
nusashell combo create --name <n> --member <selector> [flags]
nusashell combo edit <id|name> [flags]    change fields; only the flags given move
nusashell combo delete <id|name> --yes    remove a combo
```

| Flag | Meaning |
|---|---|
| `--name NAME`, `--description TEXT` | what the pickers show |
| `--mode MODE` | `ordered` (the default), `round_robin`, or `random` |
| `--member SELECTOR` | a model, repeatable, in the order they take over: `<provider>/<model>`, or `agent:<id>[/<model>]` |
| `--effort E` | reasoning effort of the `--member` before it — provider models only |
| `--option key=value` | session option of the `--member` before it, repeatable — agents only |

On `edit`, naming any `--member` replaces the whole list, and `--updated-at`
carries the RFC3339 version the edit is based on (a stale one answers `409`).
`--addr`, `--require-options`, and `--no-options-check` work as on
[fusions](#custom-agent-option-checks).

A place runs on a combo when it names the provider `combo` and the combo's id:

```sh
nusashell model <thread> combo/<id>
nusashell config set models.chat.provider combo
nusashell config set models.chat.model <id>
```

`delete` refuses a combo that a Settings → Models role runs on, and names the
role. A thread on a deleted combo stays on the model that answered last.

## Managing fusions: `nusashell fusion`

Configure the per-Fusion sidekick wait in **Settings → Fusions**; the CLI shows these values and preserves them on edits but has no wait-setting flags. The target defaults to 5 minutes (270 seconds after the 30-second margin). Targets under 5 minutes keep the full minute count. Progress-capable clients may wait without periodic releases by default; the setting can be disabled. External timeouts and cache retention are not guaranteed. See [Pair two runtimes in a fusion](tutorials/fusions.md#configure-the-wait).

A report returned by `sidekick` or `sidekick_wait` counts as read, and so does a question you answer with `sidekick_answer`. An exit that an `exec_session` or `write_stdin` result already returned counts as read too. If a turn fails with a public 4xx/5xx error, unread completions are held for you: other turns and automatic wakes leave them pending, and your own message, edit, resume, or mid-turn steer carries them and releases the hold.

A *fusion* pairs a lead and one sidekick in a thread — the lead the owner
talks to, and a persistent sidekick the lead hands work to. Each side is
an agent or a provider model, so a pair can be agent–agent,
model–agent, agent–model, or model–model. Like `provider` and `persona`,
these commands work on local storage directly; no server needs to run.
Five subcommands manage the definitions:

```text
nusashell fusion list                     every fusion: id, name, lead, sidekick, critic, updated
nusashell fusion show <id|name>          one fusion in full
nusashell fusion create --name <n> [flags]   a new fusion
nusashell fusion edit <id|name> [flags]      change fields; only the flags given move
nusashell fusion delete <id|name> --yes      remove a fusion definition
```

Each side takes the same flag family under its own prefix —
`--lead-agent`/`--lead-provider`/`--lead-model`/`--lead-effort`/
`--lead-option` and the `--sidekick-` and `--critic-` equivalents:

| Flag | Meaning |
|---|---|
| `--agent ID` | the side runs this agent |
| `--provider ID` | the side runs this provider |
| `--model ID` | the side's model — the agent's reported model, or the provider's model id (a provider side needs both) |
| `--effort E` | reasoning effort — provider sides only |
| `--option key=value` | agent session option, repeatable — agent sides only; `--lead-option=`/`--sidekick-option=` (empty) clears that side's whole list |

A side is an agent xor a provider model, never both and never neither;
the domain refuses anything else, including effort on an agent side or
options on a provider side. The fusion owns the sides' settings — every
turn of a side runs with them. On `edit` an omitted flag keeps the
stored value; pass an empty `--agent`/`--provider`/`--model`/`--effort`
to clear one, `--lead-option=`/`--sidekick-option=` to clear a side's
options, and `--updated-at` carries the RFC3339 version the edit is
based on (a stale one answers `409`).

The **critic** is optional: it reviews the lead's plan and the finished
change, and reports. `edit` keeps the critic you do not mention, and
`--no-critic` removes it. `--critic-room` says what it keeps between two
reviews: `new` (the default) starts each review from nothing, `reuse` keeps
the earlier ones in its context.

```sh
nusashell fusion edit "Opus + Luna" --critic-provider openrouter --critic-model google/gemini-3-pro
nusashell fusion edit "Opus + Luna" --critic-room reuse
nusashell fusion edit "Opus + Luna" --no-critic
```

These commands manage **definitions only** — they never create, link, or
delete rooms; a room picks a fusion separately. Pairing is one level
deep by design: a sidekick or critic thread cannot lead a fusion. `delete` removes
only the definition — a room on it runs on its lead alone from the
next turn. Its sidekick and critic threads leave the thread list then
and stay readable for the lead for 24 hours before cleanup, because that
context belonged to the fusion.

Rooms pick a fusion in the composer, and the owner can make one the
default for new WebUI threads in Settings → Models → New threads; the
CLI still manages definitions only.

### Custom agent-option checks

`nusashell persona create/edit --agent-option` and the fusion side `--option`
flags still write local definitions; they do not require a server. When such
a write sets options for an agent side, the CLI first asks a running server
what that agent declares — `--addr HOST:PORT`, then `$NUSASHELL_ADDR`, then
the configured server port. The CLI does not start or probe the agent
offline itself. The checked picks are the effective stored list: the
repeatable option flags. A bracket model id is either a split (a key the
agent declares as an option is sent as that option) or a group member
(an undeclared key; the advertised id is sent verbatim). Read `members`
on the catalog row, not the id string. On `create` every agent side with picks
is checked; on `edit` a side is checked only when its `--option`, `--agent`,
or `--model` flag is given, so editing only a description does not
revalidate unchanged picks.

The check writes one stderr line per binding. A live pass looks like
`agent claude options ok · live · 3 declared · 1 applied`, where `applied`
counts the picks the declarations accept — nothing is applied to a session
by the management write. An undeclared id warns as free/deferred intent
(an ACP session may materialize it later); a value outside a declared enum,
boolean, or other typed shape warns with the id, the value, and what is
offered. The default is warning-only and the write still happens.

`--require-options` is the strict opt-in: a declared value that violates
its shape, a stored rather than live catalog, or a validation skip refuses
the write with exit `1`, and nothing is stored. Undeclared agent ids still
pass strict validation because they are free/deferred intent, not invalid
values. `--no-options-check` skips the server read completely. When no
server answers the line is `skipped(no server at …) · not validated`, never
“invalid option”; the default write succeeds, while `--require-options`
refuses it. These flags are mutually exclusive. `--effort` and `--upstream`
keep their existing provider-side domain rules.

## Managing skills: `nusashell skill`

The skill catalog uses the same HTTP routes as the Skills page. Exit codes
match the other admin commands (`0` clean, `1` operation failed, `2` usage).
A successful write prints one line; a failure prints the public message on
stderr.

```text
nusashell skill list [--workspace PATH]
nusashell skill show <name> [--workspace PATH]
nusashell skill read <name> [--workspace PATH]
nusashell skill delete <name> --digest DIGEST [--workspace PATH]
```

`list` prints one row per catalog skill (name, source, group, path) and the
learned root's count and path. `show` prints one skill's detail and digest
as JSON; `read` prints the expanded skill or plugin command body.
`delete` removes one learned skill — the ones the server learned — and
requires `--digest` from `show` or the Skills page; a `409` means the file
moved since that read. Skills of every other root stay. See
[Skills](skills.md).

## Managing MCP servers: `nusashell mcp`

MCP servers every agent session and the model runtime share, beside the
built-in `conversation` and `browser` servers. `add` stores the definition
without launching it — prove a stdio server with the `mcp-creator` skill's
smoke client first. A running server picks changes up within half a
minute, and `--env`/`--header` values stay in the secret store, never
printed.

```text
nusashell mcp list [--json]
nusashell mcp show <name|id> [--json]
nusashell mcp add --name NAME [--transport stdio|http|sse] \
    [--command CMD] [--arg ARG]... [--env KEY=VALUE]... \
    [--url URL] [--header KEY=VALUE]... [--enabled=false]
nusashell mcp set <name|id> [--name NAME] [--transport T] [--command CMD] \
    [--arg ARG]... [--env KEY=VALUE]... [--env-rm KEY]... [--url URL] \
    [--header KEY=VALUE]... [--header-rm KEY]... [--enabled=BOOL]
nusashell mcp remove <name|id>
nusashell mcp run <conversation|browser>   # started by NusaShell for its agents
```

Names are 1–32 lowercase letters, digits, `-`/`_`, and may not take a
reserved built-in name (`conversation`, `browser`, `memory`, `chat`,
`board`, `skill`, `media`, `fusion`, `computer`, `owner_mcp`). `computer` is the built-in
computer-use server — present only while Optimus is installed and
`computer.enabled` is on — so the name stays reserved even when the
server is absent; see [Computer use](tutorials/computer-use.md). A provider room reaches a server's tools
through the harness's `mcp_search` and `mcp_call` tools — discovery by
keyword or `select:<ref>`, execution by ref — never by the tool's own
name; agent sessions get the server's tools directly over ACP. An agent that is
already working when a server is added or turned on reaches it in the same turn
through the built-in `owner_mcp` server: no restart of the agent is needed. Building a
server from scratch — runtime
probe, language choice, consent before installs, handshake proof — is the
builtin `mcp-creator` skill's job; see
[Extending NusaShell](extending.md#building-an-mcp-server).

Computer use — letting a thread see this computer's screen and drive its
mouse and keyboard through Optimus — is not an `mcp` command's job: it is
installed from **Settings → Computer use** in the WebUI. The Install
button checks prerequisites on the NusaShell host and shows any steps you
need to complete there. Enable and tune it on the same page or with the
`computer.*` config keys above. The [Computer use tutorial](tutorials/computer-use.md)
walks through it.

## Managing plugins: `nusashell plugin`

NusaShell installs plugin packages written for Claude Code, Codex, Cursor,
or the vendor-neutral Agent Plugins layout. The reader checks
`.claude-plugin/plugin.json`, `.codex-plugin/plugin.json`,
`.cursor-plugin/plugin.json`, then a root `plugin.json`; a package with no
manifest is read as a bare default layout. Enabled plugins contribute their
skills and MCP servers. Their command files are folded into the skill
catalog too, so a command appears as `<plugin>:<command>` in the `/` menu
and through the skill tools without a separate dispatch path. Provider
rooms see the full canonical catalog, plugin skills included, through the
`skills` and `read_skill` tools; agent sessions read the builtin, learned,
and plugin skills through the read-only `skill` MCP server, and workspace
and global entries are not served there.

```sh
nusashell plugin marketplace add <dir|git-url> [--ref R] [--path subdir]
nusashell plugin marketplace list
nusashell plugin marketplace show <name> [--search TEXT] [--all] [--json]
nusashell plugin marketplace refresh <name>
nusashell plugin marketplace remove <name>
nusashell plugin install <dir|git-url> [--ref R] [--sha S] [--path subdir]
nusashell plugin install <name>@<marketplace>
nusashell plugin list
nusashell plugin show <name@direct>
nusashell plugin config <name@direct>
nusashell plugin config <name@direct> KEY=VALUE … [--unset KEY]…
nusashell plugin enable <name@direct> [--yes]
nusashell plugin disable <name@direct>
nusashell plugin update <name@direct>
nusashell plugin hooks allow <name@direct> [--yes]
nusashell plugin hooks block <name@direct>
nusashell plugin program <name@marketplace> [--json]
nusashell plugin runtime <node|uv> [--install] [--yes] [--json]
nusashell plugin account list [--query Q] [--offset N] [--limit N] [--json]
nusashell plugin account add <account> KEY=VALUE… [--password-stdin] [--json]
nusashell plugin account edit <account> KEY=VALUE… [--password-stdin] [--json]
nusashell plugin account remove <account> --yes
nusashell plugin uninstall <name@direct> [--keep-data]
```

An existing directory is installed as a path source; anything else is
treated as a git URL (`https://`, `ssh://`, `git@…`, or `file://`). Direct
installs use the marketplace `direct`, so a plugin named `demo` is addressed
as `demo@direct`. New installs are disabled. `enable` prints each stdio MCP
command the plugin declares and asks before enabling on a terminal; use
`--yes` in scripts. Installed files are cached under
`<storage.dir>/plugins/cache`; persistent plugin data lives under
`<storage.dir>/plugins/data` and survives `uninstall --keep-data`.
Git sources use the host's Git. When it is missing, **Settings → Plugins** or
a conversation's **Git** tab can offer to install it or show host-specific
instructions. Local folder installs work without Git.
A recommended plugin may pin a program it needs (the email plugin pins
Himalaya); `plugin install` downloads it in the same command, `plugin
program <name@marketplace>` retries or installs it later, `plugin show`
reports its state, and `plugin config` runs the plugin's settings check
against the real program before storing — a refused check exits non-zero
and stores nothing.

The built-in email plugin keeps named accounts instead of one config, so it
has its own commands — they talk to the running server (`nusashell serve`),
never the database, and they are fixed to `email@nusashell-recommended`:

```sh
nusashell plugin account add work address=me@work.example imap_server=imap.work.example
nusashell plugin account add home address=me@home.example --password-stdin
nusashell plugin account list --query work
nusashell plugin account edit work imap_server=imap.new.example --password-stdin
nusashell plugin account remove work --yes
```

The alias is `^[a-z][a-z0-9_]{0,15}$` — how you will name the account in a
thread ("check work email"). `add` and `edit` take the manifest's settings
as `KEY=VALUE` (`address`, `imap_server`, `username`, `allow_write=true`,
`allow_send=true`, `smtp_server`); an address on a known provider fills the
rest. The password is never a `KEY=VALUE` — `--password-stdin` reads it
once, without echo on a terminal or bounded from a pipe, and an account
saved without one waits as `needs password` until the owner finishes it in
Settings → Plugins → Email or with `edit --password-stdin`. `list` pages
with `--query`/`--offset`/`--limit` and prints `id`, state, and address;
`--json` answers the API page. `remove` needs `--yes` and deletes only the
NusaShell record — the provider inbox is untouched.


Marketplaces are fetched catalogs in the Claude, Codex, or Cursor marketplace
formats, Hermes Agent's plugin catalog, or ClawHub (both below). `marketplace add` accepts a local directory or a git URL, caches the
catalog under `<storage.dir>/plugins/marketplaces/<name>`, and refreshes it
when the same source is added again. `show` lists the entries that install here;
`--search TEXT` narrows them and `--all` adds the ones that do not, with the reason; archive, command, unknown, escaping, and marketplace-blocked
entries stay visible with their reason. An `npm` entry installs when it pins an
exact version: the host `npm pack` fetches that version from the npm registry,
its bundled runtime is used as published, and no install script runs. `remove`
is refused while any plugin installed from that marketplace remains installed.

`nusashell-recommended` is the marketplace that ships inside the binary —
`marketplace list` marks it `built in` and `marketplace show` lists each
entry's title, declared needs, and what this machine is missing (a program
not on `PATH`, or an entry whose `systems` exclude this OS). It cannot be
added, refreshed, or removed. Install its entries like any other:
`nusashell plugin install home-assistant@nusashell-recommended`. Entries are
pinned — an update follows the catalog's new pin, and an entry the catalog
drops keeps the installed copy working and refuses further updates.
`marketplace list` also prints an `Also available:` line for each catalog the
embedded marketplace recommends but you have not added, with the
`marketplace add` command to fetch it.

Hermes Agent's catalog lists thousands of plugins, each pinned to a commit its
maintainers reviewed:

```sh
nusashell plugin marketplace add https://github.com/NousResearch/hermes-agent --path plugin-catalog
nusashell plugin marketplace show hermes-agent --search sqlite
```

Most of them are Python for Hermes Agent itself and cannot run in NusaShell. The
catalog does not say which, so adding or refreshing it looks at each plugin's
pinned commit on GitHub, for entries whose commit has not been looked at before.
One that gets no answer is listed as not checked yet, and its install looks
before anything is stored. A `limit:` line names what will not work in an entry
that does install, such as a server that needs a sign-in through the browser, and
`note:` lines are the catalog's own warnings. `plugin update` follows the
catalog's commit. A plugin the catalog took out keeps working and no longer
updates; `plugin update` gives the catalog's reason.

ClawHub, OpenClaw's registry, is asked over the internet each time and not
copied:

```sh
nusashell plugin marketplace add https://clawhub.ai
nusashell plugin marketplace show clawhub --search notes
nusashell plugin marketplace show clawhub --skills --category research
nusashell plugin install @publisher/name@clawhub
nusashell plugin install publisher/skills/name@clawhub --version 1.2.0
```

`show` prints one page; `--cursor` with the value it ends on prints the next.
`--all` adds the plugins made only for OpenClaw, which cannot run here. `install`
prints what ClawHub's security scan says about the version, and stops when the
scan is not clean. `--accept-scan` installs it anyway; the same goes for an update
whose new version is not clean. A version ClawHub withholds cannot be installed.
Each install keeps an exact version and a digest of its files, and a download that
does not match is refused. `marketplace refresh clawhub` looks up new versions of
what is installed and reads its scans again.

Many plugins start their servers with `npx` or `uvx`. `plugin runtime node` and
`plugin runtime uv` say whether those are there. With `--install` they list what
will change, ask, and install for your user only: Node.js through nvm (its
long-term version; a default version you chose stays), uv through its own
installer, and both through winget on Windows, where nvm-windows can ask for
administrator permission. `--yes` skips the question in scripts. An nvm or
Node.js you already have is used as it is.

`plugin install <name>@<marketplace>` resolves an entry from a known
marketplace. Relative plugin paths in a git marketplace install from the
marketplace repository at the marketplace's revision/ref and subdirectory. A
git URL that is not a marketplace-qualified id still follows the direct-install
behavior. A direct install whose root is a marketplace — a marketplace manifest
and no plugin manifest — is refused with "… is a marketplace … add it under
Marketplaces instead"; run `plugin marketplace add` with the same source and
install its entries. `plugin show` lists any component path the manifest
declares but the package lacks (for example `skills: ./skills` in a Git
checkout whose skills exist only in the published npm package). `plugin update` uses the plugin's stored source — except for entries whose marketplace pins them, which follow the catalog's pin as described above; if a marketplace
moves a plugin to another source, refresh the marketplace, uninstall the plugin,
and install the entry again to pick up the move.

Claude `userConfig` declarations are configured with `plugin config`.
Non-sensitive values are stored in the plugin row; sensitive values are
stored only in the secret store and are never printed in the table or JSON
value field. For a sensitive key, `KEY=-` reads the value from stdin —
without echo when stdin is a terminal — so the secret need not sit in shell
history. A required key with no value or default refuses `enable` until it
is set.

A plugin's hooks are off until you allow them, also when the plugin is on.
`plugin hooks allow` prints every command and asks on a terminal; use `--yes`
in scripts. The answer covers all of the plugin's hooks and holds for the files
as they are: when one changes, the hooks turn off and `plugin show` says
`hooks: changed`. `plugin hooks block` takes the answer back. Hook commands get
the root and data variables below and `CLAUDE_PLUGIN_OPTION_<KEY>` as
environment variables. See
[Allow a plugin's hooks](tutorials/plugins.md#allow-a-plugins-hooks).

Plugin text and launches can use `${CLAUDE_PLUGIN_ROOT}`,
`${PLUGIN_ROOT}`, `${CURSOR_PLUGIN_ROOT}`, `${CLAUDE_PLUGIN_DATA}`,
`${PLUGIN_DATA}`, and `${user_config.KEY}`. Stdio plugin processes also
receive those root/data variables plus `CLAUDE_PLUGIN_OPTION_<KEY>` for
each effective user-config value. Sensitive `${user_config.KEY}` values
expand for MCP launches but never expand into skill or command text — the
text sees an empty value there.

A stdio server declaration may also carry `"threadEnv": "VIRDES_SESSION"` —
the *name* of one environment variable, not a template. NusaShell then runs
one process per conversation and sets that variable to the conversation id,
so a server that scopes itself per thread (an agent's own session bridge,
for one) can tell rooms apart; the shared listing connection gets the
variable present but empty. The field is honored only on stdio servers —
a remote declaration that sets it is skipped — and owner-added MCP servers
have no equivalent.

## The threads' browser: `nusashell browser`

The Browser pane lets you find visited pages by title or URL and sends plain text to Google when you press Enter without picking a suggestion. Include `http://` or `https://` to open a single-label Docker hostname such as `http://my-container:8080` directly. This is address-bar behavior; browser tools still take addresses.

Threads drive a local Chrome or Chromium. `nusashell browser status` names
the executable that resolves (`browser.exec`, then PATH, standard install
locations, and `<storage>/chrome`) or lists the ways to install one;
`nusashell browser install [method]` runs one: `download` fetches Chrome for
Testing's headless shell into `<storage>/chrome` (no root), `pkg:<manager>`
installs `chromium` with the system package manager. Settings → Tools →
Browser offers the same. No server needs to run.

A browser counts only when it starts: one that was found and cannot start is
printed with the reason instead of being reported as the executable. On Linux
the check is `<path> --version`. On macOS and Windows that flag can open a
window, so `status` and `install` start the browser headless on an empty
profile instead; nothing is shown and your own browser is left alone. A method that needs an administrator — root, or
sudo without a password — prints its commands instead of running, and
`browser install` refuses it with the same commands. On the RHEL family
chromium is an EPEL package: `status` names the repository and its commands,
and enabling it is your choice. `download` needs the glibc loader, so a musl
system (Alpine) is offered its package manager alone; where `dnf` or `zypper`
installs by capability, `download` also installs the libraries its archive
reports missing (`dnf install -y 'libnss3.so()(64bit)'`); on Debian it hands
the archive's own `deb.deps` list to `apt-get satisfy -y --no-install-recommends`,
and on Ubuntu the apt method is not offered at all (apt's `chromium` there is
a snap stub) — the download is the way.

`nusashell browser login [profile]` sign-ins by hand. It opens the profile in a
visible window with no automation attached (no DevTools channel, no headless
mode), because Google and other sites refuse sign-ins from automated browsers.
The window runs the same keyring flags as the server's launch, so the cookies
it stores decrypt in the threads' sessions. It holds the storage lease
exclusively: the server cannot start, and no other command can run, until the
window closes. It needs a display. Enter the password yourself; the agent
never sees it.

Profile folders live under `<storage>/browser` unless `browser.dir` names
another place — one folder per profile, each keeping its logins across
restarts. Point it elsewhere when the data folder sits on a filesystem that
refuses symlinks (an NTFS mount without the `symlinks` option, for one):
Chrome keeps its process-singleton lock as a symlink and aborts the launch
when it cannot create it, with a message that reads like a missing folder.
An NTFS data folder therefore cannot host the profiles themselves, though
it can host everything else.

```json
"browser": { "dir": "~/.local/share/nusashell/browser" }
```

These commands operate on the Core browser's Chrome profiles. While the
Desktop app is open and registered, every room's browser calls —
including these — use the shell's native Chromium tabs instead; see
[Desktop native browser](./api/contract.md#desktop-native-browser) and
the [Electron README](https://github.com/jahrulnr/NusaShell/blob/master/desktop/README.md). The opt-in
[developer MCP preview](https://github.com/jahrulnr/NusaShell/blob/master/desktop/README.md#native-browser-developer-preview)
is a separate server and does not use Core's Chrome executable or profiles.

## Chat channels: `nusashell channel`

WhatsApp and Telegram run inside the server, so `nusashell channel` calls
the running server and its changes apply at once. It finds the server
through `--addr HOST:PORT`, else `$NUSASHELL_ADDR` (the server sets it for
the agents and shells it starts, whatever `--port` it was given), else the
configured port. When the server asks for a login, the command opens a
five-minute session in `nusashell.db` and ends it when done; whoever can
open that database is the owner.

```
nusashell channel list                          # each channel's state
nusashell channel whatsapp show                 # settings (JSON)
nusashell channel whatsapp set --group-policy mention --send-pacing 5
printf '%s' "$TOKEN" | nusashell channel telegram set --token-stdin
nusashell channel whatsapp groups               # JIDs for nusashell contacts group-set
nusashell channel whatsapp send --to 6281234567890 --text "Rapat jam 9"
nusashell channel whatsapp send --to 120363…@g.us --file report.pdf --caption "Laporan"
echo '{"target":"6281…","type":"poll","text":"Makan di mana?","options":["A","B"]}' \
  | nusashell channel whatsapp send
nusashell channel whatsapp search "rapat" -n 20 --chat 6281…@s.whatsapp.net
nusashell channel whatsapp contacts budi
nusashell channel whatsapp user 6281…@s.whatsapp.net
```

`--kind image` keeps only the messages that carry a picture, `video`, `audio`, or `document`; a message that quotes such media counts too, and each result lists its media under `media`.

`set` changes only the flags given: `--enabled`, `--group-policy`; WhatsApp
also takes `--read-receipts`, `--send-typing`, `--send-pacing N` (least
seconds between two sends to one chat, 0-60), `--queue-cap N` (most
messages waiting for one chat, 1-200), and `--retention-days N` (how long
kept messages stay searchable; 0 keeps them). Who may write in — the owner
included — is not a channel setting; it is `nusashell contacts` below.

`send` delivers one message apart from any room: `text`, `reply`, `edit`,
`revoke`, `reaction`, `image`/`video`/`audio`/`document`, `sticker` (WebP),
`location`, `contact`, `event`, or `poll` (`nusashell channel --help` lists
each type's fields). A `path` is read by the command and sent as data.
Sends to one chat are paced like a room's replies. In a WhatsApp group, a
`text` or `reply` that writes `@<digits>` — a participant's phone number or
LID — becomes a real person mention, and a standalone lowercase `@all`
becomes the native group mention; unknown digits and other spellings stay
plain text. Media captions and polls carry no mention. Votes on a poll sent
this way reach the chat's room as text (`[Poll vote: …]`), not as an
answer to a room's question.

Every message the WhatsApp account sees or sends — including chats from
people who are not contacts, and the history WhatsApp syncs when the device
pairs — is kept in `nusashell.db` for `search`; keeping a message neither
runs a room nor admits its sender. A message deleted for everyone is cleared,
an edit replaces the text. `contacts` searches what the linked device
synced and works while disconnected; `send`, `groups`, and `user` need the
connection.

## Who may talk: `nusashell contacts`

A contact is one person with their address on each channel — a WhatsApp JID
(`6281…@s.whatsapp.net`, or a `…@lid` the archive saw) or a Telegram user id
— and a policy: `owner`, `trusted`, `guest`, or `blocked`. A group the
assistant may answer in is a group record; a direct chat from a stranger
follows the channel's rule (`refuse`, `ask` — refuse and tell the owner — or
`guest`). Like `channel`, the command calls the running server (`--addr`)
and prints JSON. The rules, and how a sender is admitted, are in
[Channel contacts](./api/contract.md#channel-contacts).

```
nusashell contacts list                         # one page (50); --q searches, --limit N resizes, --all prints every page
nusashell contacts add --name "Me" --policy owner \
  --id whatsapp:6281234567890@s.whatsapp.net --id telegram:520213916
nusashell contacts add --name "Bos" --policy trusted --id whatsapp:6281111111111@s.whatsapp.net
nusashell contacts set contact_… --notes "formal Indonesian" --policy guest
nusashell contacts set contact_… --off-channels telegram   # Off on Telegram only; "" clears
nusashell contacts set contact_… --answer off       # Off everywhere; on turns it back on
nusashell contacts merge contact_INTO contact_FROM   # FROM's addresses move to INTO
nusashell contacts suggestions                      # same name; never merged on its own
nusashell contacts group-set --channel whatsapp --chat 120363…@g.us --ceiling trusted --member-default refuse
nusashell contacts rule telegram ask                # strangers' direct chats
nusashell contacts requests                         # senders turned away, newest first
nusashell contacts dismiss --channel whatsapp --id 1234…@lid
```

`--answer off` stops the assistant answering a person and keeps everything set
for them; `--off-channels` does it for the channels it lists (`whatsapp`,
`telegram`, separated by commas) and replaces the earlier list. Both work on
your own contact; NusaBoss's reports still reach you there.

`set --id` replaces a contact's addresses. `contacts list` prints one page —
`{ items, page }` — and when more pages exist it says so on stderr
(`showing X of N contacts; pass --all for every page`); `--q TEXT` searches
names and channel ids, `--limit N` resizes the page (1–200, default 50), and
`--all` walks every page at 200 per request into a single `items` array. The
owner's contact cannot be
removed or merged away. A group record is needed for every group, yours
included.

## Automation, model, and cross-thread CLI

These commands talk to the running server over its loopback API; they never
write the database directly. `--addr HOST:PORT` chooses the server (default
`$NUSASHELL_ADDR`, else the configured port), and `--json` prints the raw
response where the command supports it.

### `nusashell automation`

Scheduled and webhook prompts: `list`, `get <id>`, `add`, `set <id>`,
`pause <id>`, `resume <id>`, `remove <id>`, `history <id>`, `run <id>`, and
`webhook <id>`.

`add` requires `--name`, `--prompt`, exactly one of `--cron`/`--at`/`--webhook`,
and a runtime (`--agent A`, `--provider P --model M`, or `--fusion F` — the
fusion's lead runs each turn, and the three forms exclude each other).
Optional flags:
`--events LIST` (webhook-only, comma-separated `event` or `event.action`
entries; empty takes every event), `--tz ZONE` (IANA zone; default the
server's), `--thread new|same`, `--project P`, `--expires TIME`,
`--notify-channel C --notify-target T`, and `--enabled=false`. `TIME` is RFC
3339 or `YYYY-MM-DDTHH:MM` in `--tz`. `--check-url URL` or `--check-tcp
HOST:PORT` adds a check that runs before the model on a `--cron` automation,
with `--check-when change|match|fail` (default `change`) and
`--check-pattern RE` for `match`; without a reason to run, the firing passes
without a run. `set --no-check` removes it.

`set` reads the automation first, changes only the flags given, and writes it
back with its `updatedAt`; it never clears an unmentioned field. `pause` and
`resume` change only `enabled`; `run` fires immediately and prints the run id.
`webhook <id>` prints the hook path and current secret; `webhook <id> --rotate`
replaces the secret, after which senders using the old one are refused.

`--sandboxed` confines every run to the project's folders: file tools and
`exec` reach only those folders behind a private per-room folder, the network
stays open, and browser, computer use, plugins, memory, skills, and agent or
fusion runtimes are unavailable. It needs `--project` and a harness runtime —
an agent or fusion is refused — and a host that cannot confine answers
`sandbox_unavailable` with the reason. Flipping it in either direction starts
a new kept thread, so confined and unconfined history never share a room.
`set --no-sandboxed` turns it off; like every other field `set` carries the
current value when neither flag is given.

### `nusashell watcher`

NusaBoss watchers are server-run checks that never call a model. V1 has two
code-declared types: `--tcp HOST:PORT` dials the port directly (5 s timeout),
and `--url URL` GETs an HTTP(S) URL without following redirects (20 s timeout;
2xx/3xx passes). There is no `--command` and no shell fallback.

```sh
nusashell watcher list
nusashell watcher add --name database --tcp 127.0.0.1:5432 --every 1m --wake now
nusashell watcher add --name site-up --url https://example.com/health --every 5m
nusashell watcher set site-up --every 10m
nusashell watcher disable site-up      # enable / remove / run / get the same way
```

`add` requires `--name` and exactly one of `--tcp` or `--url`; `set` accepts
the same mutually exclusive flags. `--command` is refused. The existing
`--every`, `--fire-on`, `--pattern`, `--wake`, `--note`, and `--enabled=false`
flags remain. `fail` fires while the typed check fails; `match --pattern RE`
while its output matches; `change` when the output changes (first run is the
baseline). `wake:"heartbeat"` waits for the next heartbeat; `wake:"now"`
delivers an urgent event immediately. A check that cannot determine its result
is broken, not firing.

A command watcher stored before the no-free-shell correction is listed as
`unsupported` and disabled. Its original target stays readable, but it never
runs. `set`, `enable`, and `run` report a conflict; `remove` deletes it.
Recreate the intent with `--tcp` or `--url`. See
[Watchers](watchers.md) for the API catalog, migration, and UI behavior.

### `nusashell model`

`nusashell model <thread>` prints the thread's runtime binding.
`nusashell model <thread> <selector>` rebinds it:

- `agent:<id>` — run on that agent (its own default model);
- `agent:<id>/<model>` — run on that agent and the model it reports;
- `<provider>/<model>` — run on that provider's model. The split is at the
  first `/`, so `openrouter/openrouter/auto` means provider `openrouter`,
  model `openrouter/auto`.

`nusashell model list` prints the catalog a runtime can use. Pass
exactly one of `--agent <id>` and `--provider <id>`. It asks the
running server and does not start an agent process. `--json` prints
the `ModelCatalog` object in [the API contract](api/contract.md#read-only-model-list).

`known` lists each model (`id`, `name`, and `current` when it is the
one in force). A row with `members` prints its base id; its members
are not printed. A known empty catalog prints `no models`. `unknown`
prints `unknown`, the default that will apply, and the reason — it
does not print an empty list. A provider catalog lists only the models
a thread can use; when the provider's key or sign-in does not resolve,
the output starts with `credential: broken` (`"broken": true` with
`--json`). An agent that needs sign-in, or a provider that is missing,
prints that cause and no catalog.

`nusashell model <thread> <selector>` remains a runtime binding. It is
not NusaMation's ACP session-option selector (`value[k=v,...]`);
session options stay in Settings → Providers → ACP agents.

### `nusashell usage`

`nusashell usage` prints how much of each agent's and provider's plan
allowance is spent, as the running server last read it from the provider
(the same readings as the Usage panel in the WebUI and `GET /api/usage`). Each
window shows its percent used and when it resets — `5h`, `7d`, `30d`, or a
named bucket such as Cursor's `Auto` and `API`. Nothing is sent to a model,
so it costs no quota to ask; a refresh may start the Claude or Codex agent
to ask it for its usage, or run the configured Cursor command with `models` so Cursor renews an
expired sign-in.

- `nusashell usage agent:<id>` or `provider:<id>` prints one subject.
- `--refresh` reads from the provider again first: the named subject, or
  every agent and provider at once.
- `--json` prints `{"readings": [...]}` in the `PlanUsage` shape of
  `GET /api/usage`.

A subject whose provider reports no usage prints `no usage meter`. A
failed read prints its error, and the last good windows are marked stale.
A window whose reset time has already passed is from the previous window;
`--refresh` reads the new one. A named subject the server does not know,
or whose refresh fails, exits 1. A provider that is limiting usage
checks is not asked again until its wait is over, so `--refresh` fails
the same way until then.

The ChatGPT sign-in provider shows the same 5-hour and weekly windows as
the Codex agent, read with the sign-in NusaShell holds. The endpoint is
not documented by OpenAI.

The Antigravity agent shows its weekly Gemini quota, and any 5-hour
window the CLI reports, read through the Antigravity CLI's own `usage`
command. NusaShell never reads the sign-in token.

The Devin agent shows its daily and weekly quota, read with the sign-in the
Devin CLI keeps on this machine and sent only to the Devin server that
sign-in names. The endpoint is the one Devin's own apps use; it is not a
documented API. A Devin plan billed in credits or ACUs has no such windows
and shows no usage meter.

A billing-based provider shows its balance and, when set, its warn and
bad levels; `nusashell usage` prints `balance` and `spend` for these
providers. The balance is read live from the provider with the key
NusaShell holds. No window is shown for a key without a limit.

### `nusashell conversations`

A terminal client for the built-in `conversation` MCP tools — useful for an
agent whose only interface is a shell, and for debugging. It calls
`POST <url>/api/mcp/conversation` with a thread token:

- URL: `--url`, else `$NUSASHELL_MCP_URL`, else the configured loopback
  address;
- token: `--token`, else `$NUSASHELL_MCP_TOKEN`.

The token is minted per thread and exported on the **MCP child** NusaShell
starts (`nusashell mcp run …`), not on an arbitrary shell; pass `--token` (or
export it) when the shell did not inherit it. `--json` prints the raw MCP
result.

```sh
nusashell conversations list --limit 20
nusashell conversations read c_abc123 --limit 20
nusashell conversations wait c_abc123 --timeout 30
nusashell conversations send c_abc123 "check the failing test"
nusashell conversations spawn "summarize today's changes" --title "Daily summary"
nusashell conversations spawn "compare the three vendors" --persona researcher
nusashell conversations create-project /absolute/path/to/site --name "Site"
nusashell conversations export --project nusashell
```

The commands mirror the tools: `list`, `projects`, `create-project`,
`personas`, `search`, `export`, `read`, `wait`, `send`, `stop`, `spawn`, and
`report`. `search` finds messages by words first. When an embedding model
is set, it also lists messages that match by meaning, with `match: "meaning"`
and a `score`. Read around a meaning hit before you rely on it.
`create-project` calls `create_project`: its positional folders must
be absolute paths of existing directories, the first is primary, and the
command does not move the calling thread into the project. The memory gates and **Local models only** are WebUI-only project settings, like the memory gates before them. `spawn --persona` runs the new thread on that persona,
and on the model it brings when you name no `--agent` or `--provider`. With no runtime at all, it runs on the owner's default thread model (Settings → Models → New threads), which may be a fusion. `send`
does not wait for the reply; follow it with `wait`. `export` writes JSONL into
the calling thread's tool-output folder and prints the path. `read` cuts long text;
`read --seq N` answers that one message whole, with each tool call's input
and output. On a user message, `from` names who sent it: `owner`, another thread, an automation, a board ticket, or a system event. Project edit and delete are available through the resident conversation's
MCP `edit_project` and `delete_project` tools; there is no corresponding CLI command.
The owner-only **Enable global memory** and **Enable project memory** gates are
edited in the WebUI project dialog, not through the CLI or the agent-facing
project tools; agent-created projects keep both gates enabled.

## Media and utility calls: describe, embedding, rerank, create

These four commands call the running NusaShell server; use `--addr HOST:PORT`
to choose it, else `$NUSASHELL_ADDR` or the configured port. The server exposes
them at `/api/media/describe`, `/api/media/embeddings`, `/api/media/rerank`, and
`/api/media/generations`; see the [API contract](api/contract.md).

An optional `--model provider-id/model-id` is split at the first `/` and
selects a model for this call only; it never changes the configured role.
Results go to stdout, while model identity and diagnostics go to stderr.
Usage errors exit 2 before the command calls the server; runtime and server
errors exit 1. Ctrl-C cancels an in-flight call.

### `nusashell describe`

```sh
nusashell describe (--image PATH | --audio PATH | --video PATH) [--prompt TEXT] [--model PROVIDER/MODEL]
```

Reads one file through the configured role: `--image` and `--video` use
`models.vision`; `--audio` uses `models.transcription`. A vision model must
declare video input for `--video`. Image and video require `--prompt`; audio
prints the transcript and refuses `--prompt`. `describe --audio` requires a
speech-to-text model; it does not use the offline whisper engine. A file is
sent only when `media.reading_consent` is on in Settings → Models.

- `--image PATH`, `--audio PATH`, `--video PATH` — give exactly one input file.
- `--prompt TEXT` — question for an image or video.
- `--model provider-id/model-id` — one-call override; the role stays unchanged.

```sh
nusashell describe --image ./chart.png --prompt "Read the values" --model openrouter/google/gemini-2.5-flash
nusashell describe --audio ./voice.m4a
```

The answer text plus a newline is the only stdout output. `model: <identity>`
and errors go to stderr.

### `nusashell embedding`

```sh
nusashell embedding [--model PROVIDER/MODEL] [TEXT...]
```

Embeds 1–256 non-blank texts with the `models.embedding` role, or a one-call
`--model` override that does not change that role. If no `TEXT` arguments are
given, the command reads one text per stdin line. A blank line is an error; a
final newline does not create another text. If positional text is supplied,
stdin is not read.

```sh
nusashell embedding "first text" "second text"
printf 'alpha\nbeta\n' | nusashell embedding
```

Stdout is one JSON line with one vector per input in the same order:
`{"model":"provider/model","vectors":[[...],...]}`. The model identity and
diagnostics go to stderr; no result data is printed there.

### `nusashell rerank`

```sh
nusashell rerank --query TEXT --document TEXT [--document TEXT...] [--model PROVIDER/MODEL]
```

Requires a non-blank query and 1–256 non-blank documents. It uses
`models.rerank` unless a one-call `--model` override is supplied; the override
does not change the role. `memory.rerank` does not apply to this command.

```sh
nusashell rerank --query "reset password" --document "Account recovery steps" --document "Pricing table"
```

Stdout is one JSON line, with results in descending score order and ties kept
in input order:
`{"model":"provider/model","results":[{"index":0,"score":0.91,"document":"..."},...]}`.
The model identity and diagnostics go to stderr.

### `nusashell create`

```sh
nusashell create (--image | --video | --tts | --music) --prompt TEXT [--model PROVIDER/MODEL] [--output-dir DIR] [references...]
```

Creates one file using the matching role: `models.image`, `models.video`,
`models.speech` for TTS, or `models.music`. `--model provider-id/model-id`
overrides that role for one call only. `--prompt` is required and is the exact
text spoken by `--tts`.

- `--reference PATH` is repeatable for `--image` and accepts image files. For
  `--music`, it accepts at most one image that the track should follow.
- `--first-frame PATH` and `--last-frame PATH` each accept one image for
  `--video`.
- `--audio-reference PATH` is repeatable for `--video` and accepts audio files.
- References do not apply to TTS. The flags are rejected for other kinds too.
- `--output-dir DIR` must name an existing directory; the default is the
  current directory.

```sh
nusashell create --image --prompt "make it night" --reference ./day.png
nusashell create --tts --prompt "Words to speak" --output-dir ./out
```

A generated file is named `nusashell-<kind>-<YYYYMMDD-HHMMSS>-<8 hex>.<ext>`
using local time; existing files are never overwritten. Stdout contains only the saved path,
while `model: <identity>`, diagnostics, and video's `waiting for the video —
this can take minutes` line go to stderr. Video progress is not streamed.
A partial output file is removed if the response copy fails.

## Conversations

A turn persists your message first, then runs on the room's runtime. On a
provider, the agent loop runs — provider call, tool calls if the model
requests them, another provider call — until the model stops calling tools
or the step cap (`conversation.max_turn_steps`) hits. On an agent, the
agent runs its own loop and NusaShell records what it did. Text sent while
a turn runs queues and drains in order; steering lands in the running turn
at the next safe point. If the estimate reaches `compact_budget_pct` of the
model's input allowance, or the provider answers 413, the turn compacts
history once and retries rather than failing. Agents manage their own
context, so agent rooms do not compact.

A room can switch between a provider and an agent at any turn from the
model picker. A provider sees the agent's tool work as text, and each
agent reply opens with the agent and model that wrote it, so the model does
not take it for its own; an agent that
missed turns starts a fresh session with a recap of the conversation. The
recap labels each reply with the runtime and model that wrote it, lists
its tool calls one line each without output, dates every message, and says
how many older ones it left out. It also names `history/` in the room's
folder, which has the whole thread: short Markdown files for the dialogue
and each compaction's summary, and JSONL files with every tool call's input
and output. NusaShell brings it up to date before each agent turn, and the
agent searches it with its own `grep`, `sed`, or `jq` when it needs
something from earlier; [Persistence](./persistence.md#the-history-folder)
lists the files.

### Conversations on disk

Conversations persist under `storage.dir/conversations/<id>/` — a
`meta.json` (title, provider or agent, model, usage counters) plus
append-only JSONL history. A reply is written into that history while it
streams, at most a second after you see it, and so is a tool's live output. A
crash or restart therefore brings back what you watched, up to that last
second, as an interrupted reply. If you read `active.jsonl` with your own
tools, the text of a streamed reply stands in the `reply_stream` lines before
its `message` line. See [Persistence](./persistence.md) for the lines and for
the segment format compaction produces.

If an interrupted compaction leaves one extra sealed segment, stop the app,
back up the affected conversation directory, then use
`nusashell conversation repair <id> --discard-duplicate` when its messages
still lead `active.jsonl`, or `--commit` when the active rewrite removed
them. The command checks the chosen case and recalculates counters when
committing. A missing segment needs restoration from backup; see the
[recovery procedure](./persistence.md#compact-sealing-history).

An edit interrupted mid-commit is a different window: the merged stream
stays staged as `active.jsonl.rewrite` and every read fails naming the
fix. A crash there can leave a mix of files — the sealed segments are
parked as `*.jsonl.rewrite-old` in ascending order from `0.jsonl`, so
the archive shows a parked prefix plus any numbered suffix, or, once the
publish landed, a payload already equal to `active.jsonl`. Only that
layout is diagnosed as an interrupted edit: stop the app and run
`nusashell conversation repair <id> --finish-rewrite`; it validates the
staged stream, publishes it, and removes the leftovers. Any other
mismatch — a parked name with a gap below it, a numbered segment the
parked set has passed, an extra or missing numbered file — keeps the
mismatch's own guidance instead, never the repair verb. The
[state machine](./persistence.md#rewritefrom-editing-a-message) covers
what the crash can and cannot leave behind.

### Tools the model can call

Settings → Tools → Tool catalog lists the registered tools by the server that
provides them. The model is offered the `agent` and `general` ones and runs
them without a per-call approval step; `system` entries, marked "App only",
are harness-side and never offered to the model. The current wiring (`cmd/nusashell/wire.go`) registers:

| Tool | Permission | Scope |
|---|---|---|
| `read_file` | `agent` | read a UTF-8 text file under the workspace |
| `write_file` | `agent` | create or overwrite a text file under the workspace (dirs `0700`, files `0600`) |
| `apply_patch` | `agent` | literal search-and-replace inside a workspace file |
| `read_media` | `agent` | load a non-text media file so the model can inspect it — workspace-relative or absolute host path |
| `exec` | `agent` | run a shell command, merged stdout/stderr — **unsandboxed** |
| `exec_session` | `agent` | open a persistent terminal session — returns output or a session id |
| `write_stdin` | `agent` | write to / poll a session opened by `exec_session` |
| `stop_session` | `agent` | end a session opened by `exec_session`, with everything it started |
| `skills` | `general` | report the skills available to the bound workspace; the full catalog is hydrated at a conversation's start, after compaction, or on a workspace rebind and later changes arrive as `skills_changed` notices — call it when that catalog is missing from context |
| `read_skill` | `agent` | read the full `SKILL.md` of a listed skill by name |
| `web_search` | `agent` | search the web: the metasearch (Brave, Startpage, Wikipedia, GitHub, and Serper, Tavily, or Google opt-ins with a key) or the provider's own search; the `sources` argument can name an opt-in source — Serper news and Scholar, Google Developer Knowledge, Books, and Fact Check — registered by the configured keys; see `websearch.*` |
| `web_fetch` | `agent` | fetch one URL and return its readable text |
| `web_search_media` | `agent` | search licensed media (images, audio, video) metadata — Openverse, Wikimedia Commons, and Internet Archive, plus keyed Pixabay, Pexels, YouTube, and the opt-in Serper image/video source (licences unknown); always the built-in metasearch; see `websearch.*` |
| `web_search_products` | `agent` | search shopping offers with prices and ratings through Serper; offered only while Serper is enabled with a key; each call spends Serper credits; see `websearch.*` |
| `web_search_places` | `agent` | search businesses and other places through Serper — name the area in the query; offered only while Serper is enabled with a key; each call spends Serper credits; see `websearch.*` |
| `workspace` | `system` | harness-side record that pins the turn's working directory into history |

`summary` (`agent`) is offered only to the compaction request, so ordinary
turns never see it.

The file tools resolve a relative path inside the workspace and accept an
absolute path anywhere on disk (a plan under `~/.memory`, a file in
`/tmp`), so nothing they reach is off-limits to the agent; `read_media`
takes absolute host paths the same way. The thread keeps its own copy of
the media it read, in `<storage.dir>/conversations/<id>/tool-output/` and
named after the path (`/tmp/shot.png` becomes `--tmp--shot.png`), so
changing or deleting the original does not change what the model was shown. `exec` is not confined at all — it runs in
the launch environment for at most 4 minutes (the model may ask for less)
and spills oversized output to
`<storage.dir>/conversations/<id>/tool-output/`. While it runs, **Stop** on
its row ends that one command with everything it started; the model keeps the
output so far, is told that you stopped it, and goes on with the turn. Spill files remain available
until the user deletes the conversation; deleting the conversation removes
them together with its history. `exec` also accepts a `stdin` field —
one-shot input piped to the command, useful for prompts that read
scripted answers (`sudo -S`, `read`-driven installers).

For background work or actual back-and-forth, `exec_session` opens a
persistent terminal session: the tool waits `yield_time_ms`, then reports either the exit
code or `Process running with session ID N`. `write_stdin` continues
that session — `chars` feeds stdin (an empty `chars` polls output; a
single `\u0003` is Ctrl-C on either backend), so the model can answer prompts,
drive installers, or keep a dev server running across tool calls.
Interactive stdin requires `tty:true` — the default pipes backend gives
the child a closed stdin, and a write attempt fails with guidance to
respawn with `tty`. A running session stays in the owner’s composer tray
across turns. Give it a short `description`; otherwise the row shows the
command. **Stop** ends that session with everything it started, not the room’s
current turn.

A session has no time limit. It runs until it exits, you stop it, the model
ends it with `stop_session`, its thread is deleted, or NusaShell stops. One
exception: stopping the turn while `exec_session` is still waiting for its
first output ends that session too. A thread holds up to 64 running sessions;
one more is refused, and nothing running is ended to make room. After a
restart or a crash, the next start ends what a session left running and tells
the thread; the command is not run again.

Set `wake: true` to receive a completion when the process exits, fails, or
is stopped, without polling `write_stdin`. It wakes an idle room or waits
for the next turn of a busy room. An exit that the `exec_session` or
`write_stdin` result already returned is not repeated as a wake. The default
is off; opt-in is not needed for the tray. `tty:true` upgrades the backend to a real
pseudo-terminal (Linux) for programs that probe `isatty` — password
prompts reading `/dev/tty`, REPLs. One-shot `exec` stays the right tool
for commands that just run to completion.

Local `exec` and `exec_session` do not require NusaShell's CPU or memory
boundary. Owner shells and other supervised workloads still use it; see
[the workload limits](./adapters.md#exec-terminal-execution) for platform
behavior and limits. When the Linux boundary is unavailable, the WebUI
Terminal shows the diagnosis and **Check again**; the exec tools can still run.

On Linux, `serve install` deliberately does not copy the installer's shell
`PATH` into the service unit; the daemon receives the service manager's normal
environment instead of a frozen snapshot. Host programs NusaShell launches —
agent detection and launch, MCP stdio servers, plugin checks, terminal
commands, browser and sign-in helpers, and Git/npm helpers — reconstruct the
login `PATH` when they need it from the standard user and system bin
directories (`~/.local/bin`, `~/bin`, `~/go/bin`, `~/.local/go/bin`,
`~/.cargo/bin`, `~/.bun/bin`, `~/.opencode/bin`), the active
nvm Node, and the service environment as one additional source. A user who
keeps other directories in `~/.config/environment.d/*.conf` can add them there;
that file is optional and nothing requires it. On macOS the reconstruction also
adds `/opt/homebrew/bin` and `/opt/homebrew/sbin`, then `/etc/paths` and the
files in `/etc/paths.d`, because a launchd service gets only the bare system
`PATH`. On Windows the service
registration still carries a PATH because the Task Scheduler environment is
the process-only input to the registry merge.
`/help` says it plainly: *exec is
unsandboxed — review command activity.* Watch the `exec <tool>` phase in
the status line.

## Storage backup: `nusashell backup`

A live snapshot of this install's storage, built for agents and
operators. Unlike the `channel`/`automation` family it does not call the
running server — it opens the same storage directly under the shared
lease, so it works while `serve` is up (an exclusive holder such as a
migration refuses it with the usual lease error). Each unit is copied
consistently — rooms under the store's own lock, databases through
`VACUUM INTO` — but the snapshot is live, not frozen: data written while
the backup runs may be missing, while a corrupt room or database fails
the job rather than shipping damage.

```sh
nusashell backup preflight                      # size a full backup, JSON
nusashell backup preflight --categories settings,credentials
nusashell backup create --out ~/backup.nsbak --password-stdin
nusashell backup create --categories memory,logs
```

`preflight [--categories a,b,c]` prints the selection's per-category
sizes and unit counts, `whole`, `includesCredentials`, and `busyThreads`
as JSON. `create [--categories a,b,c] [--out FILE] [--password-stdin]`
runs the job in-process — one-line progress on stderr — then writes the
archive to `--out` (default `./nusashell-backup-<timestamp>.zip|.nsbak`,
the name the backup chose) and prints `{"file","size","sealed","skipped"}`
on stdout.

Categories: `settings` (config.json, providers, agents, projects,
automations, MCP servers, channel settings), `chats` (conversations),
`memory`, `uploads` (uploads + picks), `credentials` (secrets.db,
secrets.key, whatsapp.db, browser profiles), `logs`.
The default is all six — a full backup. Only a full backup copies
`nusashell.db` whole; any partial selection exports the DB-backed parts
of `settings` and `memory` as `domains/*.json` documents instead, so a
scoped archive never carries the database file. `--password-stdin` reads
the archive password from one stdin line — a password is never accepted
on argv — and seals the result as `.nsbak` (AES-256-GCM, scrypt key
derivation); without it the archive is a plain `.zip`. `manifest.json`
lands last in every archive with the per-file SHA-256 list, the
categories, app version, migration number, and running threads.

The WebUI's Settings → Backup & restore page is the primary surface;
this command exists for agents.

## Storage restore: `nusashell restore`

The other half of backup: staging an archive and confirming a restore
through the **running** server — the same use case the WebUI's
Settings → Backup & restore page drives. Unlike `backup` it never opens
storage directly: every command talks to the server's loopback API
(`--addr HOST:PORT`, else `$NUSASHELL_ADDR`, else the configured port),
so the server must be up. A confirmed restore applies at the next boot
the server requests — this command prints the confirm job's opening
progress and exits; it never polls through the restart.

```sh
nusashell restore preview --file ~/backup.nsbak --password-stdin
nusashell restore confirm --mode replace --yes
nusashell restore confirm --mode extend --categories settings,memory --yes
nusashell restore status
nusashell restore discard
```

`preview --file PATH` streams the archive to `POST
/api/restore/upload` — never buffered — then prints `GET /api/restore`
as JSON: the intake, the preview (modes on offer, thread collisions,
missing paths, login outcome), the last result, and confirm progress.
A plain `.zip` verifies in the same call; a sealed `.nsbak` answers
`locked` — pass `--password-stdin` to unlock with one stdin line (a
password is never accepted on argv, and never appears in output); without
it the locked state simply prints. An archive that fails validation
prints its reason and exits `1`.

`confirm --mode replace|extend [--categories a,b] [--restore-owner-password] --yes`
posts the exact confirm request — `categories` is required for `extend`
(a non-empty subset of the archive's declared categories), ignored for
`replace` — and prints the `202` progress JSON. `--yes` is required:
confirming requests a restart that interrupts running turns. The
command's client closes before it exits, releasing the shared storage
lease ahead of the boot's exclusive one.

`status` prints the same `GET /api/restore` JSON; `discard` DELETEs the
staged intake and prints the resulting state. Exit codes: `0` success,
`1` a server or runtime failure, `2` a usage error.

## Conversation import: `nusashell chat-import`

Imports one thread's export — the `{exportedAt, conversation, messages}`
document `GET /api/conversations/{id}/export` (or the WebUI's export
download) produces — into this install through the **running** server.
Like `restore` it never opens conversation storage itself: the file's
bytes stream to the import API unchanged, and the server owns every
planning, staleness, and busy decision.

```sh
nusashell chat-import preview --file ~/thread-export.json > preview.json
STATE=$(jq -r .state preview.json)
nusashell chat-import confirm --file ~/thread-export.json --state "$STATE" --yes
```

`preview --file PATH` POSTs the document to
`/api/conversations/import/preview` and prints the plan JSON verbatim:
the effective room (`id`, `title`, `label`, binding ids, `runtime`),
`existing`/`willOverwrite`/`noOp` verdicts, `renames` and `fallbacks`,
`warnings`, `missingUploads` (exported files this install does not
store — they import as unavailable), and `state`, the opaque token the
confirm needs. Read the plan before confirming: an overwrite replaces
the stored room — picks and their screenshots, the saved
thread view, and media descriptions are removed and nothing merges.

`confirm --file PATH --state STATE --yes` sends the **same file** to
`/api/conversations/import` with `If-Match: "<state>"`. `--state` is the
preview response's `state` value; `--yes` is required because an import
can overwrite a room. The server refuses changed bytes as
`409 conversation_import_stale` — re-run `preview` on the current file
and confirm with the new state — and a busy room as
`409 conversation_import_busy`, never preempted. An identical document
is a no-op: nothing is written and the room's generation stays. The
command prints the result JSON and exits; there is no local parser, no
implicit re-preview, and no retry.

`--addr HOST:PORT` selects the server (default `$NUSASHELL_ADDR`, else
the configured port). Exit codes: `0` success, `1` a server or runtime
failure (the coded API error prints on stderr), `2` a usage error.
Studio rooms are refused `400 conversation_import_unsupported` for now.

## Usage, logs, and diagnostics

Token accounting rides in three places: a dim `↳ N in · M out · T total`
line after each turn (cache counters appear when nonzero), the footer's
`~estimate/total` context gauge against the model's input allowance, and
`/usage` for cumulative per-conversation counters.

Provider diagnostics land in `storage.dir/logs/` as JSONL. `active.jsonl`
rotates every 2000 records into numbered `.jsonl.gz` archives, with at most
9 archives retained by default (10 log files total). Request, response, error, and stream bodies
are omitted; metadata and event counts remain without duplicating conversation
content in logs.

The server's own log is written beside them to
`storage.dir/logs/server-YYYY-MM-DD.log` (local date; rotated daily, the last
7 days kept) and still to standard error. On Windows the logon launcher has no
console and discards standard error, so read the file there.

## Exit codes and errors

`0` clean, `1` an operation failed, `2` usage error (bad flags, unknown
subcommand, `onboard` without a TTY). Errors print the public message
plus the underlying cause — `invalid provider` always says *why*. In the
WebUI, a failed turn shows a card with a retry; a failed turn
still leaves your user message in history, and the room keeps its
provider/model binding so a retry needs no flags.

## See also

- [../README.md](../README.md) — the pitch and a sixty-second start
- [./architecture.md](./architecture.md) — layers and boundaries
- [./domain-model.md](./domain-model.md) — conversations, providers, models, tools
- [./persistence.md](./persistence.md) — on-disk formats and compaction
- [./adapters.md](./adapters.md) — wire styles and provider translation
- [./extending.md](./extending.md) — adding commands, tools, and adapters
