# ADR-0019: Sandboxed exec on the operating system's own primitives

## Status

**Accepted — 2026-12-20, ticket #318.** Chapter 2 ships the Linux backend
and chapter 2c the Windows backend (§3). macOS (2b) is deferred: the owner
has no Mac to verify it on. Until a platform's backend ships,
`sandbox.Probe` reports it unavailable there and no caller runs an
unconfined command in its place.

Amended 2026-12-24, ticket #395: §8 adds sandboxed automation runs as the
second user.

This ADR does not change ADR-0015: the owner's `exec` and a contact's
granted `exec` still run unconfined as the owner's account. It adds a
second, confined way to run a command. An automation the owner switched to it
uses it (§8). It was first built for the skill builder (#318), which #512
removed.

## Context

The skill builder researched, wrote scripts, and ran them by trial and
error. It had to be able to execute code, but nothing it runs may reach the
owner's storage (`~/.config/nusashell`, secrets, the live databases), their
keys (`~/.ssh`, cloud credentials), or the rest of their home. The exec tool
today has no sandbox (ADR-0015 §2). At the time of this decision, the workload
supervisor capped memory and CPU; the later amendment in §6 changes that for
exec.

Requirements set by the owner:

- No root or administrator rights at runtime, and no extra package to
  install.
- Linux, macOS, and Windows.
- Network on inside the sandbox (#318 D1): scripts may install packages and
  probe public APIs.

## Decision

### 1. One package confines one child command, never the caller

`infrastructure/system/sandbox` builds an `*exec.Cmd` that runs a command
under a `Policy`. The policy is applied to the child only. The NusaShell
server process is never restricted, because Landlock and Seatbelt are
irreversible for the process they bind.

```go
type Policy struct {
	ReadOnly     []string // absolute paths the command may read and execute
	ReadWrite    []string // absolute directories it may read, create, write, and delete in
	Env          []string // KEY=VALUE pairs added to the minimal environment (§4)
	ConnectPorts []int    // TCP ports it may connect to where the backend can confine the network (§5)
	Path         []string // directories put ahead of the copied PATH (§7)
}
```

### 2. Linux: Landlock through a re-executed child

- **Library.** `github.com/landlock-lsm/go-landlock`, from the Landlock
  maintainers' organisation. It is pure Go and needs no privilege.
- **Re-exec.** `sandbox.Command` starts the NusaShell binary as
  `nusashell sandbox-exec -- <command> <args…>`, passing the policy in the
  environment variable `NUSASHELL_SANDBOX_POLICY` (JSON). That child applies
  Landlock to itself, then `execve`s the command. The restriction carries
  through exec and into every descendant.
- **ABI.** The Landlock ABI must be at least 1. With ABI 0 (Landlock
  disabled or absent), the backend is unavailable. Best-effort mode is used
  only to step down between ABI versions, never down to "no restriction":
  the child checks the ABI before restricting and exits with an error if it
  finds 0.
- **Filesystem: deny by default.**
  - Read-only: `/usr`, `/bin`, `/sbin`, `/lib`, `/lib32`, `/lib64`,
    `/etc`, `/opt`, `/sys`, `/dev`, plus `Policy.ReadOnly`. The file that
    `/etc/resolv.conf` points to is granted too, and nothing else beside it:
    systemd-resolved keeps it under `/run`, and without it a confined command
    cannot resolve a name.
  - `/proc` is **not** granted whole: `/proc/<pid>/environ` and
    `/proc/<pid>/cmdline` of every process of the same user, the server
    included, would be readable, and the server's environment can hold
    provider keys. Granted read-only instead: the system-wide files
    `/proc/cpuinfo`, `/proc/meminfo`, `/proc/stat`, `/proc/loadavg`,
    `/proc/uptime`, `/proc/version`, and `/proc/filesystems`; the directory
    `/proc/sys`; and `/proc/self` as resolved by the `sandbox-exec` child.
    That last one is the child's own pid directory, which the command keeps
    across `execve`.
  - Read-write files: `/dev/null`, `/dev/zero`, `/dev/full`, `/dev/tty`,
    `/dev/random`, `/dev/urandom`. Read-write directories: `/dev/pts`,
    `/dev/shm`, plus `Policy.ReadWrite`.
  - Paths that do not exist on the host are skipped.
  - `/tmp`, `/run`, `/var`, and the whole of `$HOME` are not granted. The
    shared `/tmp` holds other processes' files, so the command gets its own
    `TMPDIR` instead (§4).
- **Unix sockets: refused by a seccomp filter.** (Added by #395.) Landlock's
  filesystem rules do not cover `connect` on a socket file, which an earlier
  version of this ADR got wrong: a confined command could talk to
  `/var/run/docker.sock`, which is as good as root for a user in the `docker`
  group, or ask the user's `systemd` to run a program outside the sandbox.
  After Landlock and before `execve`, the child installs a filter on all its
  threads:
  - `socket(AF_UNIX, …)` fails with `EACCES`. `socketpair` stays allowed.
  - `io_uring_setup` fails with `ENOSYS`, because a ring can open sockets
    without the `socket` call.
  - A call through another architecture's table (32-bit, x32) fails with
    `EPERM`, because its numbers would pass the checks above.
  - Everything else is allowed. The filter closes this one gap; it is not a
    second sandbox.

  It covers amd64 and arm64. On any other architecture `Probe` reports the
  sandbox unavailable.
- **Signals.** Where the ABI is at least 6, signals and abstract sockets are
  scoped to the sandbox.

### 3. Windows: an AppContainer launched by a re-executed helper

- **Mechanism.** Windows applies an AppContainer when a process is
  created, not afterwards, and Go's `os/exec` cannot pass the
  `SECURITY_CAPABILITIES` attribute. So `sandbox.Command` builds the same
  `nusashell sandbox-exec -- <command> <args…>` command as on Linux, and
  that helper stays unconfined: it creates the confined child with
  `CreateProcess`, an extended startup info carrying
  `PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES` and a handle list of its
  three standard handles, waits for it, and exits with the child's exit
  code. The child is assigned to a job object with
  `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` before it is resumed, so killing the
  helper kills the child and everything it started.
- **Profile.** One AppContainer profile, `NusaShell.Sandbox`, created with
  `CreateAppContainerProfile` on first use and found with
  `DeriveAppContainerSidFromAppContainerName` afterwards. Its only
  capability is `internetClient` (S-1-15-3-1). No administrator rights are
  needed for either call.
- **Filesystem: deny by default.** An AppContainer process opens an object
  only when the object's DACL grants its package SID or ALL APPLICATION
  PACKAGES. Windows grants the latter on its own system trees
  (`C:\Windows`, and `C:\Program Files` where a folder keeps the inherited
  ACE), and not on user profiles, the root of a drive, or folders an
  installer gave its own DACL. The helper adds explicit ACEs for the profile's SID:
  - each `Policy.ReadWrite` directory: read, write, execute, and delete,
    inherited by files and subdirectories;
  - each `Policy.ReadOnly` path: read and execute, inherited by children
    when the path is a directory.
  A grant is written with `SetNamedSecurityInfo`, which propagates it down
  the tree, and is skipped when the path already carries an explicit ACE
  for the SID with at least that access and inheritance. Grants are never
  removed (see Known limitations).
- **Network.** `internetClient` allows outbound connections to the
  internet. Without the `privateNetworkClientServer` capability and without
  a loopback exemption (which only an administrator can add), loopback and
  private-network addresses are refused, so the loopback NusaShell API is
  out of reach. `ConnectPorts` is not enforced: AppContainer has no port
  rule. `Probe().NetworkConfined` is true, because what that field
  guarantees — the command cannot reach the loopback API (§5) — holds.
- **Availability.** `Probe` reports `Backend: "appcontainer"` when
  `userenv.dll` exports `CreateAppContainerProfile` (Windows 8 and later).
- **The shell.** A sandboxed exec runs `sh -c <command>` on Linux and
  `cmd /S /C "<command>"` on Windows, matching the unconfined exec of each
  platform. `cmd.exe` does not split its command line by the C runtime's
  rules that `os/exec` escapes for: a `\"` it receives stays a literal
  backslash and quote, so `node -e "…"` would reach node as a string
  literal and do nothing. So the helper passes the arguments of a program
  whose base name is `cmd.exe` verbatim, joined by spaces, after the quoted
  program path; `/S` makes cmd strip exactly the outer pair of quotes and
  keep the command inside as written. The unconfined exec builds the same
  line with `SysProcAttr.CmdLine`.

macOS (deferred, 2b) would use `/usr/bin/sandbox-exec` with a generated SBPL
profile under this same decision, with its own amendment when it ships.

### 4. The environment is built from scratch

The child never inherits the server's environment, because that is where
provider API keys live. Its environment is exactly:

- copied from the server when set: on Linux `PATH`, `LANG`, `LC_ALL`,
  `TERM`, and `TZ`; on Windows `PATH`, `PATHEXT`, `SystemRoot`,
  `SystemDrive`, `windir`, `ComSpec`, `NUMBER_OF_PROCESSORS`,
  `PROCESSOR_ARCHITECTURE`, `OS`, `LANG`, and `TZ` (Winsock does not start
  without `SystemRoot`);
- the home and temporary directories, all inside the first ReadWrite
  directory and created when missing: `HOME=<dir>/home` and
  `TMPDIR=<dir>/tmp`; on Windows also `USERPROFILE=<dir>\home`,
  `APPDATA=<dir>\home\AppData\Roaming`,
  `LOCALAPPDATA=<dir>\home\AppData\Local`, and `TEMP` and `TMP` equal to
  `TMPDIR`;
- `Policy.Env`.

`Command` refuses a policy with no ReadWrite directory.

### 5. Network

The network stays on (#318 D1). One local service matters, though: the
NusaShell API listens on loopback, and with no owner password set it admits
any local process (`infrastructure/delivery/http/auth` `Middleware`). A
sandboxed command that can reach it could tell an owner thread to run
anything.

- **Landlock ABI ≥ 4 (kernel 6.7+):** the child handles
  `LANDLOCK_ACCESS_NET_CONNECT_TCP` and `LANDLOCK_ACCESS_NET_BIND_TCP`. It
  may connect only to `ConnectPorts`, which default to `80` and `443`, and
  it may bind to nothing. `Probe().NetworkConfined` is true.
- **Windows:** the AppContainer refuses loopback (§3); `NetworkConfined`
  is true.
- **Landlock ABI below 4:** TCP cannot be confined and `NetworkConfined` is false.
  A consumer whose command could reach the loopback API must gate on this.
  A sandboxed automation runs there only when an owner password is set (§8).

Windows itself also points `LOCALAPPDATA`, `TEMP`, and `TMP` of an
AppContainer process at `%LOCALAPPDATA%\Packages\nusashell.sandbox\AC`;
because `LOCALAPPDATA` is already inside the first ReadWrite directory, that
folder lands there too.

### 6. Limits and failure

Amended for ticket #546: `exec` and `exec_session` do not use the workload
supervisor's CPU or memory limits. Sandboxed `exec` remains confined by the
sandbox policy, and any limits imposed by the operating system or an enclosing
container still apply. Other workload-supervisor consumers retain their limits.
- When `Probe().Available` is false, callers report that exec is unavailable. They
  never fall back to an unconfined command.

### 7. Language runtimes are found, not assumed

The server's `PATH` is not a reliable map of the host: a service manager or
the desktop app may start NusaShell with a minimal one, and on Windows the
usual Python install lives under the profile, which the sandbox cannot
read. `infrastructure/system/toolchain` therefore finds Python and Node.js
itself, and a consumer grants what it finds.

- **What it returns.** At most one runtime per language:
  `Runtime{Name, Command, Exe, Bin, Root}`. `Exe` is the executable with
  symlinks resolved. `Bin` is its directory, which the consumer puts ahead
  of the copied `PATH` (`Policy.Path`). `Root` is the install directory the
  sandbox must read: `Bin`, or its parent when `Bin` is named `bin`.
  `Command` is the name to call it by (`Exe`'s base name without `.exe`).
- **Search order.** For each language, the first candidate that passes
  every rule below wins:
  1. `exec.LookPath` on the server's `PATH` (`python3`, then `python`;
     `node`);
  2. the version managers and installers of each platform, newest version
     first:
     - Linux and macOS: Python under `$PYENV_ROOT` or `~/.pyenv/versions`,
       `~/.local/share/uv/python`, `~/.asdf/installs/python`,
       `~/miniconda3`, `~/anaconda3`, `~/miniforge3`, then
       `/opt/homebrew/bin`, `/usr/local/bin`, `/usr/bin`. Node.js under
       `$NVM_DIR` or `~/.nvm/versions/node`, `$FNM_DIR`,
       `~/.local/share/fnm` or `~/.fnm` `node-versions`,
       `~/.volta/tools/image/node`, `~/.asdf/installs/nodejs`, then the
       same three system directories;
     - Windows: Python from the PEP 514 registry keys
       (`Software\Python\PythonCore\<tag>\InstallPath`, current user then
       machine), `%LOCALAPPDATA%\Programs\Python\Python3*`,
       `%ProgramFiles%\Python3*`, `%SystemDrive%\Python3*`,
       `%USERPROFILE%\miniconda3`, `anaconda3`, `miniforge3`, and
       `%USERPROFILE%\.pyenv\pyenv-win\versions`. Node.js from the
       `Software\Node.js` `InstallPath` registry value (current user then
       machine), `%NVM_SYMLINK%`, `%NVM_HOME%\v*`, `%ProgramFiles%\nodejs`,
       `%APPDATA%\fnm\node-versions\*\installation`, and
       `%LOCALAPPDATA%\Volta\tools\image\node`.
- **Rules a candidate must pass.**
  - It is a regular file after symlinks are resolved.
  - It is not a shim: no path segment named `shims`, nothing under
    `Microsoft\WindowsApps`, nothing in Volta's own `bin`.
  - Its `Root` is not a filesystem or drive root, and it neither equals nor
    contains the owner's home directory or NusaShell's storage directory.
  - A `Root` inside the home directory must lie inside one of the version
    manager or installer directories listed above. A `python3` found on
    `PATH` in `~/.local/bin` would otherwise grant all of `~/.local`,
    keyrings included.
  - The sandbox can read it: `sandbox.CanRead` holds for both `Root` and
    `Exe`. On Linux that is any path this user can open. On Windows the
    path either already grants ALL APPLICATION PACKAGES read and execute
    (Windows stores its own inherited entries as generic rights, `GR,GE`,
    which count), or this user may rewrite its DACL. `Exe` is checked on
    its own because an installer may give it a protected DACL that no
    inherited grant reaches: the Node.js installer does this to `node.exe`.
    A runtime that fails the check is skipped rather than making every
    command fail on a grant it cannot write.
- **Windows grants.** The helper skips a grant when an ACE for ALL
  APPLICATION PACKAGES, explicit or inherited, already covers it, so a
  runtime under `C:\Program Files` that kept its inherited ACE needs no
  write to its DACL.
- **Node.js on Windows.** The sandbox cannot read `C:\`, and Node.js
  resolves the real path of every module it loads, which reads the drive
  root. The Windows environment therefore carries
  `NODE_OPTIONS=--preserve-symlinks --preserve-symlinks-main`.
- **A sandboxed run** grants each found `Root` and `Exe` read-only and puts
  each `Bin` ahead of `PATH`.

### 8. Sandboxed automation runs (#395)

An automation can read text written by strangers (a webhook payload, a web
page, mail) with nobody watching. Its owner can switch it to run confined.

- **Opt-in.** Off by default, because many automations need `git`
  credentials, `ssh`, or tools under the home folder. The form suggests it for
  webhook automations.
- **It closes more than `exec`.** A confined command next to an open
  `exec_session` or `computer` tool would only look safe. The run gets the file
  tools and `exec` inside its project's folders, web search, and web fetch.
  Everything else is neither offered nor executed: terminal sessions, computer
  use, the browser, MCP servers and plugins, memory, the board, other
  conversations, media, and skills. It does not receive the owner's profile or
  the project's instructions, as for any turn below the owner's access.
- **Provider models only.** An ACP agent runs its own tools, which this sandbox
  does not cover, and a fusion may lead or delegate to one. The switch is refused
  for both.
- **A project is required**, and its folders are what the run may write. These
  folders are refused: the home folder or a parent of it, and the storage folder,
  a parent of it, or anything inside it. An ordinary folder below home is fine.
- **The room carries the mark, not the run.** The run marks the room it creates
  and the mark never comes off, because the room keeps the strangers' text. Every
  later turn is confined too: retries, resumes, automatic continuation, and what
  the owner writes there by hand. Changing the switch starts a new room.
- **HOME and TMPDIR** are a private folder per room under the storage folder,
  listed first in `ReadWrite` (§4), so neither appears in the owner's project.
- **Only outermost folders count.** A project folder inside another project
  folder adds nothing, and the run could replace it with a link to somewhere
  else before the next turn. Folders are resolved to their real path first,
  and the refusals above apply to that path.
- **Nothing is learned from it.** A marked room feeds no memory suggestions and
  is not told to write skills, because its text comes from strangers.
- **No fallback.** Where the host cannot confine, or cannot confine the network
  and has no owner password (§5), saving the switch is refused and a stored
  automation fails its run before any model call.

It does not stop data from leaving over the internet: web ports stay open. It
also does not protect the project itself. A run can change any file there,
including Git hooks and scripts the owner runs later without a sandbox.

## Known limitations

### Linux

- **Signals before Landlock ABI 6 (kernel 6.12).** A sandboxed process can
  send signals to other processes of the same user.
- **No Unix sockets.** The filter in §2 stops a command from opening one, so
  Docker, `ssh-agent`, the desktop bus, a database's local socket, and
  Python's `multiprocessing` servers do not work inside. Pipes and socket
  pairs do.
- **Metadata stays visible.** Landlock controls opening, reading, writing,
  and executing, but not `stat` or directory traversal. A command can learn
  that a path exists and how large it is, but not what it contains.
- **Ports, not addresses.** `ConnectPorts` is a port allow-list. A service
  on loopback port 80 or 443 is reachable.
- **UDP is not confined.** DNS works, and UDP egress is open.
- **ptrace** is governed by the host's Yama setting, not by this package.
- **`/proc/self` covers the first process only.** Processes the command
  forks get new pids, and their own `/proc/self` is not granted. A tool
  that needs `/proc/self` (its own maps, fds, or status) works when it is
  the command itself, and fails when it runs as a child of a shell.

### Windows

- **Grants persist and are shared.** The ACEs the helper adds stay on the
  owner's folders, and every sandboxed command runs under the same profile
  SID, so a later command can read every folder an earlier policy granted
  and write every directory an earlier policy made read-write. Removing
  one is the owner's call: `icacls <path> /remove *<SID> /t`, where the SID
  is the one `DeriveAppContainerSidFromAppContainerName` returns for
  `NusaShell.Sandbox`.
- **Only the runtimes §7 finds are reachable.** A program under the
  owner's profile is readable only when a policy grants it — §7 does that
  for Python and Node.js, nothing else (`%APPDATA%\npm` global tools, for
  example, stay out); Linux has the same rule for programs under `$HOME`.
  A file with a protected DACL that grants ALL APPLICATION PACKAGES
  nothing (the Node.js installer's `node.exe`) runs only when this user may
  rewrite that DACL.
- **The root of a drive is unreadable.** `C:\` grants ALL APPLICATION
  PACKAGES nothing, so a query on the root itself fails: `dir` (it reads the
  volume) is denied even inside a granted folder, and Node.js fails at
  start-up resolving its entry script's real path (`EPERM: lstat 'C:\'`)
  unless run with `--preserve-symlinks-main`. Opening a file by its full
  path works, because traversal is not checked.
  Measured on Windows 11 for #395, in a granted folder under a user
  profile: a program reads, writes, lists, and creates by full path, and
  `cmd` handles relative `type`, `copy`, `mkdir`, `cd`, `for`, `if exist`,
  and redirection. What fails with "Access is denied" is `cmd`'s own `dir`
  and `del` anywhere, and its `type` and `cd` when given a full path.
- **A single granted file is opened, not listed.** `type <file>` lists the
  parent folder first and fails when only the file is granted; a program
  that opens the file directly reads it.
- **No port rule.** `ConnectPorts` is ignored; any internet port is open.
- **Network isolation depends on the Windows Filtering Platform.** A host
  with the Base Filtering Engine service stopped does not enforce it.
- **The first grant on a large tree is slow**, because Windows writes the
  inherited ACE onto every file below it. Later runs skip it.

## Alternatives considered

| Option | Why not |
|---|---|
| bubblewrap | Linux only, and needs a package. |
| `@anthropic-ai/sandbox-runtime` | Needs Node. On Windows it needs a one-time elevated install. |
| `veypi/vbox` (Go: bwrap, Seatbelt, restricted token) | Created 2026-09 with no adoption yet: too young to serve as a security boundary. Used as a design reference. |
| `greatliontech/sandbox` (Go) | The macOS and Windows backends are skeletons. |
| `arapuca` (Rust) | Covers all three platforms, but would mean shipping a helper binary. Used as a design reference. |
| Windows write-restricted token (Codex "unelevated") | Restricts writes only, so the owner's files stay readable. |

## Consequences

- One new dependency: `github.com/landlock-lsm/go-landlock` (and its
  `golang.org/x/sys` / `libcap/psx` requirements).
- A new internal entry point, `nusashell sandbox-exec`. It is not listed in
  `--help`, and it refuses to run without `NUSASHELL_SANDBOX_POLICY`.
- On a Linux kernel without Landlock, and on macOS until chapter 2b ships,
  no sandboxed run starts (§8).
