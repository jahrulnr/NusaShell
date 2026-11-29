# ADR-0011: NusaBoss watcher checks are a code-declared catalog

## Status

**Accepted — 2026-11-30 — SA correction for BL-31 blocker F-BL31-1.**
Base `8ff10abb822ce6957fdf39154bd55e2a84f082b7`, tree
`b2240f780795d4a21ead9ac24b4c6f1e65a32086`.

This replaces the free-form `command` portion of the BL-31 watcher contract.
It keeps the existing watcher CRUD, persistence, scheduler, incident keys,
delivery, UI shell, and no-model-per-poll behavior.

## Context

QA registered a watcher through the public CLI/API with arbitrary shell text
and proved that run-now executed it in the NusaBoss workspace. The executor was
`/bin/sh -c` on Linux and `cmd /C` on Windows. That violates the owner's
BL-31 direction: watcher types are declared by code, validated by the harness,
and never execute owner- or model-supplied shell.

The rest of BL-31 passed: persistence, scheduling, incident dedupe, recovery,
delivery, production wiring, UI behavior, and no model process per poll. The
correction must remove the execution boundary without rebuilding those parts.

## Decision

### 1. V1 is a two-check catalog

The smallest coherent v1 is:

| Check | Validated `target` | Typed probe | Pass | Firing failure | Broken |
|---|---|---|---|---|---|
| `tcp` | `host:port`; numeric port `1..65535`; bracketed IPv6 allowed | Direct TCP dial, 5 s timeout | Connection established | Connection refused | Timeout, DNS failure, network unreachable, or another dial error that could not establish the port state |
| `url` | Absolute `http` or `https` URL | Direct HTTP GET, 20 s timeout, redirects not followed | HTTP 2xx/3xx | HTTP 4xx/5xx | DNS, TLS, transport, or timeout failure |

A successful TCP probe closes the connection immediately. Its stable output is
`connected`; a refused connection reports `connection refused`. A URL probe
keeps the existing `HTTP <code>` line and capped body. Probe output remains
capped at 16 KiB and watcher `detail` at 2000 bytes.

`path`/disk, systemd units, journal patterns, and battery/thermal are deferred.
They are not silently approximated with a fixed executable or shell wrapper:
path/disk needs a bounded cross-platform filesystem contract; systemd/journal
are Linux- and permission-specific; battery/thermal are OS-specific. Adding any
of them later is a code, ADR, OpenAPI, CLI, and UI change.

### 2. The catalog is server-declared

`GET /api/boss/watchers/catalog` returns the safe check ids and the labels,
placeholders, and hints the UI renders. V1 returns only `tcp` and `url`. The
catalog is code, not stored configuration and not model output. A new check
cannot appear through `POST` or `PATCH`.

`BossWatcherInput.check` accepts only `tcp` or `url`. `target` remains a string,
but its meaning and validation are closed per check. There is no command flag,
command input enum, command target grammar, or shell fallback. The response
enum retains `command` only to render a stored legacy record.

### 3. Existing command watchers migrate to unsupported

On load, every stored `check:"command"` record is retained with its `id`,
`name`, original `target`, schedule, fire condition, wake mode, note, and
timestamps. The harness then:

- forces `enabled:false`;
- sets `status:"unsupported"` and a readable `detail` explaining that command
  watchers were disabled and must be recreated from the catalog;
- clears `lastRunAt`, `firingSince`, digest, and `nextRunAt`;
- resolves any open `watch.<name>` or `watch.<name>.broken` incident without a
  new event;
- persists the migrated record when possible.

A failed migration write does not re-enable execution: the in-memory record is
already unsupported and the next start retries the migration. Migration is
idempotent.

Unsupported records never enter the due set, never reach a probe, and never
open an incident. `GET` and `list` return them so the owner can read and delete
them. `DELETE` remains available. `PATCH`, `enable`, and `run` return `409`
`conflict` with a detail that says the watcher is unsupported. A create or edit
that names `check:"command"` returns `400` `invalid_argument` before any write.

### 4. Severity and incidents stay producer-owned

No request field names severity. The watcher runner derives it from the typed
result and the existing `wake` policy:

- a broken check opens `watch.<name>.broken` as `routine`;
- a holding condition uses `watch.<name>`;
- `wake:"heartbeat"` records a `routine` incident for the next heartbeat;
- `wake:"now"` emits an `urgent` event immediately.

Repeated runs update the same incident; recovery resolves it. `fireOn:"fail"`,
`"match"`, and `"change"` keep their current meanings over the typed output.
The first `change` run is a baseline. Editing the check, target, fire condition,
or pattern, renaming, or disabling still resets the watcher and closes its old
incidents. Output and the owner's note remain data, not instructions.

### 5. Ownership and flow

Registration from Settings, CLI, or NusaBoss crosses the same HTTP/application
validation. The domain aggregate owns valid check kinds, target grammar, and
unsupported state. The application owns migration sequencing, scheduling,
incident transitions, and delivery. The repository owns the JSON record and
atomic hydration/save. The service adapter owns direct TCP/HTTP I/O. No layer
may translate a target into a shell command.

Poll flow:

1. The scheduler selects a due, enabled, supported watcher.
2. The application snapshots its definition and calls the typed probe.
3. The probe returns pass/fail output or a broken reason.
4. The aggregate observes the result and computes fire/clear/broke/mend.
5. The repository saves the whole watcher collection atomically.
6. The application resolves or emits the existing incident keys and applies
   the existing delivery policy.

A deleted or edited watcher discards a late result from its old definition,
exactly as today.

### 6. Failure and timing

- Invalid check/target input is `400` and changes nothing.
- A duplicate name remains `409`.
- A legacy command create/edit is `400`; a legacy run/enable/edit is `409`.
- TCP and URL have the hard timeouts in the catalog table. Other dial/transport
  errors are broken, not firing.
- Each watcher still runs independently; a slow URL cannot hold another
  watcher or the scheduler.
- Restart hydrates supported watchers normally and command watchers through
  the idempotent unsupported migration.
- The catalog route is read-only and does not touch storage or start a model.

## Public surface migration

### HTTP

- Add `GET /api/boss/watchers/catalog`.
- `POST` and `PATCH` accept `check:"tcp"|"url"` only.
- `BossWatcher.check` in responses may still be `"command"` for a stored legacy
  record; `BossWatcherInput.check` never may.
- `BossWatcher.status` adds `"unsupported"`.
- `run` on an unsupported record is `409`; `delete` is unchanged.

### CLI

`nusashell watcher add` requires `--name` and exactly one of `--tcp` or
`--url`. `--command` is removed and refused. `set` uses the same flags. List/get
show unsupported legacy records; set/enable/run report the server conflict;
remove deletes them. Existing `--every`, `--fire-on`, `--pattern`, `--wake`,
`--note`, and `--enabled=false` remain.

### UI

The add/edit dialog loads the catalog endpoint and renders only returned check
kinds and parameter hints. A legacy command card is read-only except Delete:
it shows `Unsupported`, the preserved command text, and the migration reason;
it has no Run, toggle, or Save action. Supported cards keep their current
states and actions. Loading, error, empty, firing, broken, off, and unavailable
model states remain intact. The exact UI migration is in
[`docs/watchers.md`](../watchers.md).

## Not covered

- No custom command, fixed executable wrapper, or model-generated probe.
- No path, systemd, journal, battery, or thermal check in v1.
- No change to NusaBoss event routing, incident dedupe, delivery retry, chat
  channels, automations, notifications, migration, or owner-profile behavior.
- No model call per poll.

## Acceptance

1. No public CLI/API/UI path can register `command` or arbitrary shell text.
2. A stored command watcher is listed as unsupported and disabled, never runs
   on schedule or run-now, and survives restart in that state.
3. Legacy run/enable/edit returns `409`; delete succeeds; create/edit with
   `command` returns `400` and writes nothing.
4. TCP and URL checks use direct typed probes with the pass/fail/broken rules
   above; no `os/exec`, shell, or command interpreter exists on the watcher
   probe path.
5. Existing supported-watcher CRUD, persistence, scheduler, incident,
   delivery, UI, and no-model-per-poll behavior still pass.
6. The catalog endpoint drives the UI form; legacy command UI has no execution
   action.
7. A mutation that restores command registration or probe execution makes an
   assertion fail.

## Handoff boundaries

BE owns only:

- `infrastructure/domain/{enum,aggregate,valueobject,service}/watch*.go` and
  their tests;
- `infrastructure/repository/boss/watcher.go` and its tests;
- `infrastructure/service/watch/` and its tests;
- `application/boss/watcher.go` and its tests;
- `infrastructure/delivery/http/boss/` and its tests;
- `infrastructure/delivery/cli/admin/watcher.go` and its tests;
- composition wiring only if the existing probe constructor changes.

FE owns `web/components/watchers.js`, `web/lib/api.js`, and watcher web tests.
Register the catalog route before the `/{ref}` route. Do not touch notification,
migration, profile, automation, or unrelated NusaBoss files.
