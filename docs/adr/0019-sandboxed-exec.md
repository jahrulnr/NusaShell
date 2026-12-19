# ADR-0019: Sandboxed exec on the operating system's own primitives

## Status

**Accepted — 2026-12-20, ticket #318.** Chapter 2 ships the Linux backend;
macOS (2b) and Windows (2c) follow under this same decision. Until a
platform's backend ships, `sandbox.Probe` reports it unavailable there
and no caller runs an unconfined command in its place.

This ADR does not change ADR-0015: the owner's `exec` and a contact's
guarded `exec` still run unconfined as the owner's account. It adds a
second, confined way to run a command, which the skill builder (#318) is the
first to use.

## Context

The skill builder researches, writes scripts, and runs them by trial and
error. It must be able to execute code, but nothing it runs may reach the
owner's storage (`~/.config/nusashell`, secrets, the live databases), their
keys (`~/.ssh`, cloud credentials), or the rest of their home. The exec tool
today has no sandbox (ADR-0015 §2). The workload supervisor caps memory and
CPU only.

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
    `/etc`, `/opt`, `/sys`, `/dev`, plus `Policy.ReadOnly`.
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

### 3. macOS and Windows (later chapters)

- **macOS:** `/usr/bin/sandbox-exec` with a generated SBPL profile: file
  reads denied by default, the same system paths and `Policy` paths allowed,
  writes allowed only in `Policy.ReadWrite`, and outbound network limited to
  `ConnectPorts` on non-loopback addresses.
- **Windows:** an AppContainer (`CreateAppContainerProfile` with the
  `internetClient` capability) launched through `golang.org/x/sys/windows`,
  with an ACE on each `Policy.ReadWrite` and `Policy.ReadOnly` path granting
  the container SID. AppContainer denies loopback by default.

Neither needs administrator rights. Each backend gets its own amendment to
this ADR when it ships.

### 4. The environment is built from scratch

The child never inherits the server's environment, because that is where
provider API keys live. Its environment is exactly:

- `PATH`, `LANG`, `LC_ALL`, `TERM`, and `TZ`, copied from the server when
  set;
- `HOME=<first ReadWrite dir>/home` and `TMPDIR=<first ReadWrite dir>/tmp`,
  both created when missing;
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
- **ABI below 4:** TCP cannot be confined and `NetworkConfined` is false.
  A consumer whose command could reach the loopback API must gate on this.
  The skill builder runs sandboxed exec there only when an owner password
  is set (#318 chapter 3).

### 6. Limits and failure

- The workload supervisor's memory and CPU caps wrap the sandboxed command
  as they wrap any exec.
- When `Probe().Available` is false, callers report that exec is unavailable. They
  never fall back to an unconfined command.

## Known limitations

- **Signals and abstract sockets before Landlock ABI 6 (kernel 6.12).** A
  sandboxed process can send signals to other processes of the same user,
  and can connect to abstract Unix sockets (an X11 display listens on one).
  Wayland and the D-Bus session bus use path sockets, which the filesystem
  rules already block.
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
- On a Linux kernel without Landlock, or on macOS and Windows until
  chapters 2b and 2c ship, the skill builder works with files and web only.
