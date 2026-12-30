# ADR-0025: NusaShell opens the local page a turn's own work serves

## Status

**Accepted — 2026-12-30 — #520.** In force for the agent-page watcher
(`application/browser/agentpages.go`, `infrastructure/domain/service/agentpage.go`),
the `NUSASHELL_WORK` environment marker, the `browser.showAgentPages` setting, and
the stopped-server state (`application/browser/agentstop.go`).

## Context

The owner's principle: agents rarely show their work unless asked, and a prompt
rule gets ignored because it is not part of the task. When a thread's tool starts
something with a web page — a dev server, a design tool — the owner should see it
without asking. The harness must find the page itself, for every tool, with
nothing to approve or remember.

Prior art is VS Code's port forwarding (MIT): it combines loopback URLs matched
in terminal output — including `0.0.0.0` binds and Python's "HTTP on … port …"
line — with listening ports read from `/proc/net/tcp` and `/proc/*/fd`, rescanned
on a short interval, excluding the Node inspector port and opening each port
once.

The hard part is attribution. A printed URL may be a callback parameter, a log
line quoting someone else's server, or a database's port. A listening port may
belong to another thread, to the owner, or to NusaShell itself. And one agent
process serves many threads, so "the agent started it" is not "this thread did".

## Decision

1. **Built in, not a plugin hook or a prompt rule.** For API (provider) and ACP
   turns, `application/job` reports what each call printed and started;
   `application/browser` decides and opens. Plugin hooks stay owner-approved and
   cannot see a port that does not exist yet at `PreToolUse` time.

2. **One watcher per qualifying turn, with a baseline.** A watcher begins when a
   `web`-origin turn starts on a local environment in an owner-facing, unsandboxed
   room — never an automation, channel, board, contact, relay, or event turn, and
   never over SSH. It records the listening ports at turn start, then scans about
   every 2 s while the turn runs and for a short tail after. A detached server
   usually listens only after its call returned, so a per-call watcher would miss
   it; the turn is the unit that lives long enough.

3. **An address may open only with proof.** Loopback only (`localhost`, loopback
   literals, and the unspecified bind rewritten to `127.0.0.1`). The port must be
   held by work this turn owns, and the page must answer a GET with a 2xx and an
   HTML content type — no proxy, redirects followed only back onto the same
   loopback port, debugger endpoints (`/json/version` answering
   `webSocketDebuggerUrl`) never opened, NusaShell's own ports never opened. The
   browser re-walks any redirect itself, so a key-for-cookie hop still happens
   where cookies live.

4. **Attribution is the `NUSASHELL_WORK` marker, not the workload scope.** Every
   process NusaShell spawns for a turn carries `NUSASHELL_WORK` in its environment:
   `conv:<id>` on `exec` and `exec_session` children and ACP client terminals,
   `agent:<id>` on the ACP agent process itself, `mcp:<server>` on stdio MCP
   servers NusaShell launches (stamped after the configured env merge, so a server
   cannot override it; inherited values are stripped at spawn because the port
   table reads the first environ entry). The marker survives `setsid`, needs no
   cgroup or Job Object, and works where workload isolation does not exist. The
   workload scope was rejected: #546 was reshaping it, a server started by the
   agent's own shell is outside any per-call lease anyway, and macOS has no
   workload isolation at all.

5. **What may open.** A loopback URL the turn's output printed, on a port held by
   `conv:<this thread>`; a printed URL on a port held by `agent:<this agent>`; or
   — when nothing usable was printed — an unprinted port held by this thread's
   marker that survives several scans. An `mcp:<server>` marker admits a baseline
   port only for a URL that server's own tool result printed, and never for a URL
   printed by anything else; NusaShell's built-in MCP servers carry no marker. A
   port named inside another URL — a `redirect_uri=` or callback parameter — is
   never probed: one GET could spend a sign-in listener's single use. On macOS and
   Windows, where the port table is not traced, only a printed URL whose port was
   not listening at the baseline may open.

6. **Once per (thread, port), and once per (thread, file).** A restarted server
   does not reopen a page the owner closed; a tab already on that port means
   nothing opens. At the end of a qualifying turn, exactly one file the turn's
   tools wrote or its reply links — existing, with a visual viewer, modified after
   the turn began, inside the room's allowed folders — opens through the same
   path; two or more open none, and a turn that already opened a server page opens
   no file.

7. **Never disturb the owner.** The page always opens in a new tab (or the blank
   one), in the background while the owner drives the tab, has unsaved input, is
   on a second server of the same turn, or — on Desktop, where driving cannot be
   detected — the thread already has a page. The foreground open marks the state
   `agentOpened` so the client can bring the Browser pane forward once; the owner
   closing the page or navigating away clears nothing server-side but the
   once-per-port rule keeps it closed.

8. **The agent is told, the result is not delayed.** A page that opens earns one
   appended harness reminder before the thread's next prompt — only while the
   server still listens — saying the page is open in the thread's tab; history
   already sent never changes. The probe never sits inside a tool call's answer.

9. **A stopped server is a state, not an error.** While the thread holds pages
   the watcher opened, a 5 s poll — running only while such pages exist — marks
   the tab `stopped` when its port stops listening and clears when it listens
   again; the web client shows "The server for this page has stopped." with a
   Reload that uses the existing reload path, on phone layout and under the
   Desktop native slot alike.

10. **One switch.** `browser.showAgentPages` (Settings → Browser, default on) is
    read when each turn's watch starts; off means nothing is probed or opened.

## Consequences

- The owner sees a dev server, a generated page, or a single produced document
  without asking; the agent continues in that tab instead of starting a second,
  headless browser.
- NusaShell itself now GETs and opens, in the thread's browser profile, a page a
  task's code serves. The page's scripts run with that profile's sign-ins; the
  bounds are loopback-only, turn-owned ports only, the 2xx HTML probe, and the
  room/origin gates — recorded in `docs/risk-surfaces.md`.
- Known limits: a server that overwrites its own environment is not recognised;
  an `exec` (non-session) server lives only as long as its call, so its page
  opens during the call and reports stopped when the call ends — `exec_session`
  and detached servers are the long-running paths; on macOS and Windows only a
  printed, previously-unheard-of URL can open.
- Ports are attributed by environment marker, so a process that scrubs or
  replaces its environment escapes detection — accepted, since the alternative
  (workload scopes) does not exist on two of three platforms.
