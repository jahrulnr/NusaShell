# NusaBoss watchers

Watchers are server-run checks that never call a model. They report through the
existing NusaBoss incident and delivery path only when their condition holds.
The no-free-shell decision is
[ADR-0011](adr/0011-watcher-check-catalog.md); the wire contract is in
[`docs/api/contract.md`](api/contract.md#nusaboss) and
[`docs/api/openapi.yaml`](api/openapi.yaml).

## V1 check catalog

The server declares the catalog. V1 has two checks:

| Check | Target | Pass | Firing failure | Broken | Timeout |
|---|---|---|---|---|---|
| `tcp` | `host:port`, port `1..65535` | TCP connection opens | Connection refused | DNS, timeout, network unreachable, or indeterminate dial failure | 5 s |
| `url` | Absolute HTTP(S) URL | 2xx/3xx | 4xx/5xx | DNS, TLS, transport, or timeout failure | 20 s |

Redirects are not followed. Probe output is capped at 16 KiB; the watcher's
visible `detail` is capped at 2000 bytes. `fireOn`, `pattern`, `wake`, and
`note` keep their existing behavior. There is no command check and no shell
fallback.

`GET /api/boss/watchers/catalog` returns the rows the UI renders:

```json
{
  "data": [
    {
      "id": "tcp",
      "label": "TCP port",
      "description": "Connect directly to a host and port. No command is run.",
      "targetLabel": "Host and port",
      "targetPlaceholder": "127.0.0.1:5432"
    },
    {
      "id": "url",
      "label": "URL health",
      "description": "GET a URL without following redirects; 2xx and 3xx pass.",
      "targetLabel": "URL",
      "targetPlaceholder": "https://example.com/health"
    }
  ]
}
```

Adding a check kind is a code and contract change, not a stored setting.

## API registration

Create with exactly one safe check:

```http
POST /api/boss/watchers
Content-Type: application/json

{
  "name": "database",
  "check": "tcp",
  "target": "127.0.0.1:5432",
  "every": "1m",
  "fireOn": "fail",
  "wake": "now",
  "note": "If the database port is closed, report before retrying imports."
}
```

```http
POST /api/boss/watchers
Content-Type: application/json

{
  "name": "site-up",
  "check": "url",
  "target": "https://example.com/health",
  "every": "5m",
  "wake": "heartbeat"
}
```

`name`, `check`, and `target` are required on create. `PATCH` changes only the
fields given. `check:"command"` is `400` `invalid_argument` with detail
`check is tcp or url`; an unknown check is the same. A refused request changes
no watcher and writes no file.

`fireOn:"fail"` fires while the typed check fails. `match` applies `pattern`
to the typed output. `change` fires when the output digest changes; the first
run is a baseline. `wake:"heartbeat"` records a routine incident for the next
heartbeat. `wake:"now"` emits an urgent event immediately. Broken checks use a
separate routine incident and never masquerade as the watched condition.

## CLI migration

```sh
nusashell watcher list
nusashell watcher add --name database --tcp 127.0.0.1:5432 --every 1m --wake now
nusashell watcher add --name site-up --url https://example.com/health --every 5m
nusashell watcher set site-up --every 10m
nusashell watcher disable site-up
nusashell watcher run database
nusashell watcher get database
nusashell watcher remove database
```

`add` requires `--name` and exactly one of `--tcp` or `--url`. `set` accepts the
same mutually exclusive flags. `--command` is removed and refused before a
request is sent. The existing schedule, fire, pattern, wake, note, and enabled
flags remain.

## Legacy command records

A command watcher created before this correction stays readable but cannot run:

```json
{
  "id": "wa_…",
  "name": "old-check",
  "check": "command",
  "target": "printf old > proof.txt",
  "enabled": false,
  "status": "unsupported",
  "detail": "Command watchers are disabled. Recreate this check from the TCP or URL catalog."
}
```

On load the harness preserves the record, forces it off, clears runtime state,
closes old incidents without a new event, and persists the migration when
possible. It never reaches the scheduler or probe. List/get return it; delete
removes it. Patch, enable, and run return `409` `conflict` with detail
`this watcher is unsupported; delete it and recreate it from the catalog`. The
owner recreates the intent with `tcp` or `url` and then deletes the old record.

## UI migration

The Settings → NusaBoss watcher surface keeps its current list and dialog
structure, with these changes:

| Surface | Required behavior |
|---|---|
| Loading | Existing skeleton remains; catalog failure does not fabricate check kinds. |
| Error | Existing retry block remains; a catalog error says the check catalog could not load. |
| Empty | Existing empty state remains; examples mention a service port or URL, never a command. |
| Add/Edit | Load `GET /api/boss/watchers/catalog`; render returned `id`, `label`, `description`, `targetLabel`, and `targetPlaceholder`. No local command option. |
| Supported card | Keep status, output, run-now, toggle, edit, and delete behavior. Render `tcp` as `host:port`, not with a shell prompt prefix. |
| Legacy card | Show `Unsupported`, preserved `check:"command"` and `target` as read-only text, and `detail`. No Run, toggle, or Save; Delete remains. |
| Firing/Broken/Off | Keep existing labels, tones, output disclosure, and incident timing. |
| Unavailable model | Unchanged: watcher polling itself never starts a model. |

The add dialog defaults to the first catalog row. Changing check clears the
old target. `pattern` appears only for `fireOn:"match"`. Client validation is
convenience only; the server remains authoritative.

## Incident and delivery behavior

- Condition key: `watch.<name>`.
- Broken key: `watch.<name>.broken`.
- Repeat runs update one incident; recovery resolves it.
- `wake:"heartbeat"` is routine and appears in the next heartbeat.
- `wake:"now"` is urgent and uses the existing immediate event path.
- Editing the definition, renaming, or disabling resets state and closes old
  incidents.
- A legacy unsupported record opens no incident and performs no delivery.
- No poll starts an ACP/model process.

## Implementation boundaries

BE implements the domain validation/unsupported state, repository migration,
typed probe adapter, application guards, HTTP catalog/CRUD, and CLI flags in
the packages listed by ADR-0011. FE implements the catalog-driven dialog and
legacy card in `web/components/watchers.js`, `web/lib/api.js`, and watcher
tests. Do not change notification, migration, profile, automation, or unrelated
NusaBoss behavior.
