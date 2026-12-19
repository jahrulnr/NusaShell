# NusaMation migration contract

Status: implemented BL-34 contract — 2026-12-01. **Revision 2:** import writer, resume, marker closure, and the
install-time offer. Base NusaShell `5b551ad`; NusaMation `1cd5a24` / tree `c4f4746f`. Architecture decision:
[ADR-0012](adr/0012-nusamation-migration.md).

What this revision implements:

- `nusashell migrate nusamation` imports; `--dry-run`, `--verify`, `--only`, resume, and the idempotent no-op work as
  specified below.
- Every selectable surface is implemented. `whatsapp-device` is an explicit Windows-only opt-in: it copies the
  whatsmeow device store so the same linked device can be recognised without a QR code. That transfer is not proven
  end to end yet, so a rejected device is re-paired and the default selection leaves the device alone.
- The lifecycle is real: generic marker (`migrations/in-progress.json`), receipt, ID map, append-only ledger, immutable
  receipt revisions, validated marker closure, crash resume.
- `nusashell serve install` offers the migration when NusaMation data is found in a pristine target, and prints the CLI
  command when it cannot ask (see `cli-guide.md`).

Deviations from the text below, chosen deliberately:

- **Derived surfaces.** `secrets`, `messages`, and `labels` are counted from the objects that carry them (owner
  records, room files, room metadata) instead of getting ledger lines of their own; a room and its messages are one
  atomic object. `ValidateBundle` exempts those three surfaces, and `--verify` checks them against the target itself
  (resolved secret values, message lines in `active.jsonl`, labelled rooms).
- **Natural target ids** for `setting`, `channel-link`, `channel-message`, `browser-history`, and
  `browser-recording` (their target identity is already the natural key); every other object gets a deterministic
  `prefix_<hash>` id derived from its source identity, so a resume mints the same ids.
- **Verify** compares receipt/ledger/ID-map consistency, re-reads each committed object through its owning repository
  and compares the recorded digest, re-reads imported secret values in memory, and checks the derived-surface counts.
  It is not the exhaustive per-field semantic comparison of §5; that remains the acceptance target for a later slice.
- **ID map and receipt snapshots are batched** (every 250 objects, at surface boundaries, and before the terminal
  receipt) while the ledger stays per-object and fsynced; a resume replays the ledger, which is authoritative.

Supported source schema: `user_version` 14, the schema NusaMation 0.3.x writes. Older databases are refused at admission with
`SOURCE_SCHEMA_UNSUPPORTED` and a message that names the found and the supported version; NusaMation upgrades its own database
when it starts, so the fix is to update NusaMation before exporting the snapshot.

Windows `win11` status (2026-12-03): a real schema-14 snapshot imported through the CLI on Windows 11 (14,545 messages,
34,014 channel-history rows, 551 workspace files, 24 uploads, 5 agents, 1 MCP server, 12 rooms, 4 browser logins, 312
browser-history rows), `--verify` passed, and a second run was an idempotent no-op. Lease refusal, target-not-empty,
schema refusal, case-alias identity, case collision, and the usage errors were exercised on the same guest. Still open:
A7 (canary scan), A9 (non-equivalent approval), A11 (crash/resume), the end-to-end WhatsApp device proof, the full A1–A17 matrix,
and a restricted Windows DACL for the secret store (§5 item 10 measured inherited, broad rights).

This document is the CLI, neutral-model, surface, lifecycle, schema, and acceptance contract BE must implement. It adds no HTTP/WebSocket/MCP endpoint.

## 0. Slice-1 layer boundary

The dependency direction is CLI composition → application → domain ports. Infrastructure implements those ports and depends on domain records. `application/migration` must not import migration `control`, `nusamation`, `pathutil`, `target`, or `storagelease` packages.

### Domain-owned semantic records

The domain owns these records and their invariants, without JSON tags or storage paths:

- identity/catalog: `SurfaceID`, `Selection`, `SourceRef`, `TargetRef`, `StorageIdentity`, `SourceFingerprint`;
- reporting: `Issue`, `Counts`, `SurfaceResult`, `VerifyCheck`, `VerifyResult`;
- control semantics: `SourceDescriptor`, `TargetDescriptor`, `Artifacts`, `Receipt`, `IDBinding`, `IDMap`, `LedgerEntry`, `MigrationMarker`;
- admission results: `SourceSnapshot`, `TargetConfig`, `TargetInspection`.

`SourceSnapshot` contains canonical source root, schema version, fingerprint, plan digest, per-surface counts/issues, and source-relative workspace paths. `TargetInspection` contains `Empty`, `OtherContent`, optional marker/receipt/ID map, and replayed ledger. `TargetConfig` contains config existence/path, canonical storage/workspace roots, source-named child, and child existence. `StorageIdentity` contains `Path`, `Volume`, and `File`.

Receipt/map/ledger JSON DTOs remain infrastructure-only in `repository/migration/control`; there is no application mirror. Infrastructure decodes presence-aware wire shapes, maps them to domain records, and calls domain validation. Domain validation returns plain sentinel errors.

### Domain repository ports

Exact logical signatures:

```go
type MigrationLease interface {
    Path() string
    Identity() StorageIdentity
    Close() error
}

type MigrationLeaseAcquirer interface {
    Acquire(ctx context.Context, storageRoot string) (MigrationLease, error)
}

type MigrationSourceReader interface {
    Read(ctx context.Context, root string, effective []SurfaceID) (SourceSnapshot, error)
}

type MigrationTargetRepository interface {
    ResolveConfig(ctx context.Context, storageRoot, configPath, sourceName string) (TargetConfig, error)
    Inspect(ctx context.Context, storageRoot string, identity StorageIdentity) (TargetInspection, error)
    PlanWorkspacePaths(ctx context.Context, workspaceChild string, relativePaths []string) ([]string, error)
}

type MigrationPaths interface {
    Canonical(path string) (string, error)
    IsRoot(path string) bool
    PathsEqual(a, b string) bool
    PathsOverlap(a, b string) bool
}
```

`MigrationPaths` is implemented by the OS-native path adapter. The application request does not carry a comparator function; tests inject a fake path port or exercise the Windows adapter's ordinal comparison directly.

### Application-owned contracts

Application owns `Mode`, `Request`, `Report`, selection orchestration, lifecycle sequencing, and this canonical public error:

```go
type Error struct {
    Code     string
    Message  string
    ExitCode int
    Cause    error
}

func (e *Error) Error() string
func (e *Error) Unwrap() error
```

`Request` contains source/target/config strings, mode, and `--only` value/presence only. `Report` contains mode, canonical source/target, schema/fingerprint, domain selection/surface results, result/receipt path, no-op flag, domain verify result, and exit code.

Application maps domain sentinels to `Error`. Domain sentinel names mirror the stable identifiers in the error table (for example `ErrTargetNotEmpty`, `ErrReceiptCorrupt`, `ErrLeaseBusy`); adapters preserve their internal cause with `%w`. Infrastructure adapters translate their own lease/control/source/target failures to those sentinels at the port boundary, and the composition root maps any neutral adapter failure to `Error`. CLI renders only `Code` and `Message`; `Cause` remains internal. No application signature exposes `*storagelease.Error`, `*control.Error`, `*nusamation.Snapshot`, `control.Identity`, or `migrationtarget.Inspection`.

## 1. CLI contract

### Grammar

```text
nusashell migrate nusamation --from <dir> --into <storage> [--dry-run] [--verify] [--only <surface[,surface...]>]
```

- `--from` and `--into` are required exactly once.
- Paths are OS-native absolute paths. Windows drive-relative paths such as `C:folder` are rejected; drive letters, UNC paths, spaces, and case aliases use native path APIs.
- `--from` and `--into` must not be equal or nested inside one another after canonicalization.
- `--dry-run`, `--verify`, and `--only` occur at most once each.
- `--dry-run` and `--verify` are mutually exclusive.
- `--only` is one comma-separated list of canonical IDs from section 4. Empty items, duplicates, whitespace-padded IDs, and unknown IDs are usage errors.
- No positional argument, environment-selected source, interactive prompt, force flag, port flag, or plaintext-secret flag exists.
- `--help` prints usage without opening source or target and exits `0`.

```bash
nusashell migrate nusamation --from "/home/me/NusaMation snapshot" --into "/home/me/nusashell-data" --dry-run
nusashell migrate nusamation --from 'C:\Users\me\NusaMation Copy' --into 'C:\Users\me\AppData\Local\nusashell' --only agents,mcp,secrets
nusashell migrate nusamation --from '/home/me/NusaMation snapshot' --into '/home/me/nusashell-data' --verify
```

### Modes

| Mode | Behavior | Writes target data? |
|---|---|---|
| default | Preflight, reacquire lease, import/resume, internal verify, terminal receipt | Yes, after admission and marker |
| `--dry-run` | Exclusive read-only preflight and per-surface report; no receipt/marker/ID map/ledger | No |
| `--verify` | Read-only comparison against a matching terminal receipt; no repair | No |
| `--only` | Restricts requested surfaces; dependency closure is automatic | Depends on mode |

`--verify` without a matching terminal receipt fails with `MIGRATION_RECEIPT_MISSING`. A second default run against a matching complete receipt is an idempotent no-op. A matching in-progress, partial, or failed receipt enters validated resume.

`--only whatsapp-device` is the explicit WhatsApp identity opt-in: it is valid only on Windows, from a clean offline
snapshot, and copies `whatsapp.db` (the whatsmeow device store) into the target storage so NusaShell can connect as the
same linked device. The default selection excludes it, and a target without a copied store asks for a QR code. A
snapshot whose store holds no paired device is reported as a `WHATSAPP_DEVICE_UNPAIRED` item and nothing is copied. The
same-device/no-QR behaviour is not proven end to end yet: if WhatsApp rejects the copied device, re-pair it.

### Preconditions and admission

Before any target data write, the orchestrator proves:

1. Source exists, is a directory, is not a filesystem root, and is canonically disjoint from target/workspace.
2. `nusamation.db` is regular SQLite with `user_version` 14 (NusaMation 0.3.x) and no unresolved WAL/SHM snapshot state. An
   older schema is refused here, before any target write, with a message naming both versions.
3. Every selected source file is confined to its declared root; no traversal, symlink, or junction escape.
4. Source key exists when any selected encrypted value exists, decodes as exactly 32 Base64 bytes, and opens successfully. Plaintext legacy values may migrate without a key but are still sealed by the target.
5. Target lease is exclusive and nonblocking; the OS lock call must succeed on the target filesystem.
6. Target is absent/empty or has a matching valid receipt and target identity.
7. Any generic migration marker is absent or belongs to the same validated resumable lifecycle.
8. Selected dependency closure has no unresolved required parent.
9. Target paths have no Windows case-fold collision and no planned path escapes its root.
10. Resolve target config read-only. If a config file exists, it must be valid and its canonical `storage.dir` must equal `--into`; if absent, `--into` is authoritative and the default `boss.workspace` (`~/nusashell/workspace`) is used. Resolve the source-named child as absent or receipt-owned. Never overwrite workspace root or create config.

The write repeats source fingerprint, lease, target, marker, collision, and workspace checks after preflight releases and reacquires exclusive. Successful preflight is not a reservation.

### Output

stdout is a human summary safe for capture:

```text
NusaMation migration
Mode: dry-run
Source: /canonical/source
Target: /canonical/target
Source schema: 14
Source fingerprint: sha256:<64 lowercase hex>
Selection: agents, mcp, secrets
Effective: agents, mcp, secrets

Surface          Source  Import  Skip  Unsupported  Failed  Blocked
agents                4       4     0            0       0        0
mcp                   2       2     0            0       0        0
secrets               9       9     0            0       0        0

Result: ready
Receipt: not written (dry-run)
```

No output contains a secret value, decrypted field, environment value, header value, password, token, key bytes, or raw decryption error. stdout has no ANSI color when not a TTY.

stderr carries one stable identifier and actionable public message:

```text
nusashell: TARGET_NOT_EMPTY: target contains data without a matching NusaMation receipt; choose a new empty storage or resume the matching migration. No target data was changed.
```

The receipt path is printed on every import/resume and successful verify:

```text
<storage>/migrations/nusamation/receipt.json
```

### Exit codes

| Code | Meaning |
|---:|---|
| `0` | Complete, verified, idempotent no-op, help, or dry-run ready with no selected item-level blockers |
| `1` | Operational refusal/failure: lease, path, source, target, marker, receipt, fingerprint, verify mismatch, or write failure |
| `2` | Usage/configuration error: missing/duplicate/unknown flags, invalid selection, mutually exclusive modes, non-absolute path |
| `3` | Completed with durable partial receipt, or dry-run found selected item-level unsupported/failed/blocked records |

A policy-excluded surface or known non-portable field alone does not produce exit `3`; it is reported as excluded/skipped. An unknown selected field, failed import, missing required file/reference, non-equivalent approval rule, or known semantic gap that changes behavior does. Fatal failure after marker creation exits `1`, writes a failed receipt when possible, and leaves the marker.

SIGINT/SIGTERM stop at a durable object boundary, close target handles, release the lease, preserve marker/ledger, and exit nonzero. They never simulate success.

### Stable errors

| Identifier | Exit | Rule |
|---|---:|---|
| `MIGRATION_USAGE` | 2 | CLI grammar/selection error |
| `SOURCE_PATH_INVALID` | 1 | Source missing/root/non-directory/canonicalization failure |
| `SOURCE_TARGET_OVERLAP` | 1 | Source, target, or workspace overlap dangerously |
| `SOURCE_SCHEMA_UNSUPPORTED` | 1 | `user_version` is not 14 (NusaMation 0.3.x) or a required schema object is absent |
| `SOURCE_SNAPSHOT_NOT_CLEAN` | 1 | WAL/SHM or unstable source requires a clean offline copy |
| `SOURCE_FINGERPRINT_MISMATCH` | 1 | Source changed or differs from receipt |
| `SOURCE_SECRET_UNREADABLE` | 1 | Key/ciphertext invalid; generic message only |
| `SOURCE_FILE_MISSING` | 3 | Selected upload/workspace/recording file absent; item partial |
| `SOURCE_PATH_ESCAPE` | 1 | Traversal/symlink/junction leaves source root |
| `STORAGE_LEASE_BUSY` | 1 | BL-36 active holder; no storage open |
| `STORAGE_LEASE_UNSUPPORTED` | 1 | storage directory could not be locked |
| `STORAGE_LEASE_PATH` | 1 | BL-36 sidecar/path failure |
| `TARGET_NOT_EMPTY` | 1 | Populated target without matching receipt |
| `TARGET_CONFIG_INVALID` | 1 | Effective target config/workspace cannot resolve safely |
| `WORKSPACE_NAME_INVALID` | 1 | Source directory basename is not a safe target path component |
| `TARGET_OBJECT_CONFLICT` | 1 | Existing target object differs from reserved digest |
| `PATH_CASE_COLLISION` | 1 | Planned target paths collide after target case-fold |
| `DEPENDENCY_MISSING` | 1 | Required selected parent cannot resolve |
| `MIGRATION_INCOMPLETE` | 1 | Generic marker requires validated resume |
| `MIGRATION_MARKER_CORRUPT` | 1 | Marker malformed; never hand-edit/remove |
| `MIGRATION_RECEIPT_MISSING` | 1 | Verify/no-op requires absent receipt |
| `MIGRATION_RECEIPT_CORRUPT` | 1 | Receipt/schema/identity invalid |
| `MIGRATION_STATE_CONFLICT` | 1 | Receipt, marker, ledger, or target states disagree |
| `MIGRATION_SELECTION_CONFLICT` | 1 | Requested/effective selection differs from receipt |
| `UNSUPPORTED_FIELD` | 3 | Unknown selected field; per-item partial |
| `FIELD_NOT_PORTABLE` | — | Known field skipped explicitly; no exit change by itself |
| `NON_EQUIVALENT_APPROVAL` | 3 | Approval rule cannot map without broadening |
| `WHATSAPP_TRANSFER_UNPROVEN` | 1 | Device opt-in outside Windows |
| `WHATSAPP_SNAPSHOT_REQUIRED` | 1 | Device DB is not a clean offline snapshot |
| `SECRET_VERIFY_FAILED` | 1 | Target secret does not round-trip; no value output |
| `VERIFY_FAILED` | 1 | A read-only verification check differs |
| `MIGRATION_WRITE_FAILED` | 1 | Fatal writer/receipt/ledger failure |

BL-36 identifiers/messages remain authoritative for lease and generic-marker errors.

### Idempotency/resume matrix

| Target state | Source/selection | Action |
|---|---|---|
| absent/empty | valid | new migration |
| absent/empty | invalid source/dependency | refuse before marker |
| matching complete receipt | same fingerprint/selection | validate receipt/map/ledger/target evidence; no-op only if consistent, exit `0` |
| matching complete receipt | different fingerprint/selection | refuse, exit `1` |
| matching receipt + unexplained non-control content | any | `MIGRATION_STATE_CONFLICT` before verify/no-op |
| matching partial/failed receipt | same | resume uncommitted/failed selected items |
| matching in-progress receipt + marker | same | reconcile ledger and resume |
| terminal receipt + marker | same lifecycle | verify receipt/target, then validated marker close |
| populated without receipt | any | `TARGET_NOT_EMPTY` before mutation |
| corrupt marker | any | `MIGRATION_MARKER_CORRUPT`; no repair |
| marker without receipt/map/ledger | otherwise empty target | repeat preflight and bootstrap control bundle with same migration ID |
| marker without receipt/map/ledger | any other target content | `MIGRATION_STATE_CONFLICT`; no mutation |

`--verify` returns `0` when expected checks pass, including an expected durable partial receipt; stdout says `verified partial`. Any unexpected difference returns `1`. It never creates a receipt, changes counts, rebuilds FTS, rewrites files, or closes a marker.

Verification evidence comes from the receipt, ID map, ledger, and target admission. Source snapshot counts are planning evidence only. For each surface, receipt `counts.imported` must equal the number of source identities whose final ledger replay state is committed and whose ID-map binding is committed. A terminal receipt cannot retain reserved/pending final states. In slice 1's zero-object mode, every effective surface must have `imported=0`, zero committed bindings, and no non-control target entry. A complete receipt claiming imports without that evidence is `MIGRATION_STATE_CONFLICT`, never `verified complete` or an idempotent no-op.

## 2. Neutral migration model

The NusaMation reader emits this model. The NusaShell writer alone knows target aggregates/repositories. Shapes are logical, not implementation signatures.

### Common rules

- `SourceRef = {kind, idParts[]}` is the only source identity. Single IDs use one part; composite keys preserve every part in order. Canonical encoding is length-prefixed UTF-8, never delimiter guessing.
- `TargetRef = {kind, id}` is allocated through target domain rules by the ID-map owner.
- Source timestamps are Unix milliseconds; zero means absent. Target nanoseconds are exactly `ms * 1_000_000`, with no rounding or wall-clock substitution.
- `SecretPayload` is an opaque in-memory handle with no JSON/string/format/log/error representation. Marshaling a neutral record containing it fails closed.
- `AssetRef` names a confined source-relative file plus size/SHA-256. Large assets stream; the model does not require whole-file buffers.
- `Unsupported = {source, field, code, detail}` is explicit data. `detail` is a safe field/reason description, never a source value.
- Records stream in dependency order; the reader does not hold the whole DB/transcript/file set in RAM.
- Unknown JSON fields, shapes, enums, and required semantics produce `Unsupported` or block the item. They are never silently dropped, defaulted, or coerced.
- Known fields with no target equivalent are skipped with an explicit `FIELD_NOT_PORTABLE` issue. Only unknown fields or semantic gaps that change imported behavior make the result partial.

### Envelope and fingerprint

```text
MigrationPlan
  formatVersion: 1
  sourceKind: "nusamation"
  sourceSchemaVersion: 14
  sourceFingerprint: SourceFingerprint
  requestedSurfaces: SurfaceID[]
  effectiveSurfaces: SurfaceID[]
  records: stream<Record>
  unsupported: stream<Unsupported>
  policy: MigrationPolicy
```

`MigrationPolicy` fixes WhatsApp exclusion, exact approval equivalence, workspace destination, schedule recalculation, and no-external-effect behavior. It contains no credential.

`SourceFingerprint` contains SHA-256 of exact offline `nusamation.db` bytes, SHA-256 of the canonical selected-file manifest, `secretKeyPresent`, and schema version. When a key exists, it also contains HMAC-SHA-256 over domain `nusashell/bl34/source-key/v1` keyed by source key bytes; when absent, the HMAC is the digest of an empty input and `secretKeyPresent` is false. It contains no plaintext secret/message text/environment value/key bytes. It covers the whole DB even under `--only`.

`planDigest` is SHA-256 over canonical non-secret neutral records, unsupported items, mapping policy, and effective surfaces. Secret records contribute only source-qualified owner/name and a keyed/opaque ciphertext digest, never plaintext. The digest excludes minted target IDs and is fixed before ID reservation.

### Records

| Record | Required shape and mapping |
|---|---|
| `Setting` | `{source,key,value,updatedAtMs}`; `channel.telegram.token` becomes `SecretPayload`; allowlist only |
| `Agent` | `{source,name,slug,description,command,args[],env SecretNamed[],cwd,icon,color,enabled,autoStart,approvalPolicy,defaultModel,configOptions,models,capabilities,authMethods,status,lastError,lastProbeAtMs,createdAtMs,updatedAtMs}` |
| `MCPServer` | `{source,name,transport,command,args[],env SecretNamed[],url,headers SecretNamed[],enabled,createdAtMs,updatedAtMs}`; global scope |
| `Project` | `{source,name,rootPaths[],pinned,createdAtMs,updatedAtMs}`; first root is primary |
| `WorkspaceAsset` | `{source:{kind:"workspace",idParts:[relativePath]},asset}` |
| `Conversation` | `{source,title,label,agent?,project?,model,configOptions,cwd,routing,pinned,archived,plan,usage,metadata,createdAtMs,updatedAtMs,lastMessageAtMs}` |
| `Message` | `{source,conversation,turn?,seq,role,kind,text,content,status,channel,externalID,acpMessageID,toolCallID,metadata,createdAtMs,updatedAtMs}` |
| `Upload` | `{source,conversation?,message?,name,mediaType,size,asset,createdAtMs}` |
| `Automation` | `{source,name,prompt,agent,schedule,cron?,runAtMs?,timezone,sessionMode,conversation?,expiresAtMs?,enabled,sourceNextRunAtMs,notifyChannel?,notifyTarget?,createdAtMs,updatedAtMs}` |
| `AutomationRun` | `{source,automation,scheduledAtMs,startedAtMs,endedAtMs?,conversation?,sourceTurn?,status,error}` |
| `ApprovalRule` | `{source,scope,agent?,conversation?,toolName,toolKind,action,createdAtMs}` |
| `ChannelLink` | `{source,conversation,channel,externalID,threadID,displayName,isGroup,createdAtMs}` |
| `ChannelHistory` | `{source:{kind:"channel-message",idParts:[channel,chatJid,messageID]},channel,chatID,sender,senderName,chatName,atMs,fromMe,group,text,raw,live,receipt}` |
| `BrowserHistory` | `{source:{kind:"browser-history",idParts:[profile,url]},profile,url,title,visits,visitedAtMs}` |
| `BrowserLogin` | `{source,profile,origin,username,password SecretPayload,createdAtMs,updatedAtMs}` |
| `BrowserRecording` | `{source,sessionID,conversation,profile,status,env,createdAtMs,startedAtMs,endedAtMs?,lastSeq,counts,interruptedReason?,truncated,events,network?,summary?,artifacts[]}` |
| `WhatsAppDevice` | `{source:{kind:"whatsapp-device",idParts:["whatsapp.db"]},asset,whatsmeowVersion,cleanSnapshot:true}`; a store with no `whatsmeow_device` row is a `WHATSAPP_DEVICE_UNPAIRED` issue, not a record |

`SecretNamed = {name,payload SecretPayload,hasValue}`.

### Field semantics

**Agent.** Command/args/env/name, exact policy, auto-start, and valid session defaults map. `slug`, description, icon/color, probe/model/capability/auth catalogs, status/error, and timestamps are known non-portable metadata: skip with `FIELD_NOT_PORTABLE`, not silent loss. `enabled=false` imports with auto-start off plus `AGENT_ENABLED_UNSUPPORTED`; this semantic gap is partial because target has no disabled state. `cwd` moves to imported rooms/workspace. `defaultModel` is not a target agent default; room model choices may preserve it.

**MCP.** Only `stdio`, `http`, and `sse` map. Names must satisfy target lowercase/reserved-name rules; invalid/colliding names block that server. Target repository seals canonical `mcp/<id>` values.

**Project.** Paths must be absolute on the target OS. Missing external paths are preserved and reported, never redirected. Paths inside source `workspace/` map to the selected target workspace child. Imported projects start with both memory gates enabled — the only state a source or a pre-gate NusaShell row could have. The project object digest encodes that enabled/default state exactly as the released pre-gate digest did, so receipt/ID-map/ledger control data written before migration `0065` remains valid for resume and verify; a non-default gate state is part of the digest and is still detected as an object change.

**Workspace.** Destination is `<effective boss.workspace>/<source-directory-name>/<relativePath>`. The source basename must be one safe component: no separators/control characters, not `.`/`..`, no Windows reserved device name, trailing dot, or trailing space. Invalid names fail `WORKSPACE_NAME_INVALID`; they are not silently renamed. The child is absent or receipt-owned; workspace root is never overwritten. Browser state, generated docs/logs, executable/install cache, and denied paths are excluded. Symlinks/junctions are not followed.

**Conversation.** Mapped agent/project, title, label, pin, routing, supported usage, cwd/workspace, model/options, and exact timestamps use an import seam. `archived`, runtime status, ACP handle, plan, and unknown metadata lack exact target state: known fields skip with `FIELD_NOT_PORTABLE`; unknown fields are partial. ACP is never restored. An empty source label receives a generated `room-<last six characters of the target id>` label, recorded as `FIELD_NOT_PORTABLE`; the room stays complete. A source label already held by another room is renamed with a numeric suffix (`-2`, `-3`, …) and counted as unsupported, so the import is partial.

**Message.** Rows order by `(conversation,seq)` and receive `m_…` IDs. `createdAtMs` is exact; unsupported updated/status/channel/external/ACP metadata remains in the ledger.

| Source kind | Target representation |
|---|---|
| `text` | same role/content; user is origin unless metadata proves system/relay |
| `thought` | assistant reasoning part, never ordinary assistant text |
| `tool` | target tool call from recognized `toolCallId/title/name/kind/status/rawInput/rawOutput/_meta`; unknown fields partial |
| `error` | system-role historical error, not a live retry |
| `notice` | system-role historical notice |
| `system` | system-role content only when recognized |

Unknown role/kind/content blocks the message and produces partial. Tool output is historical; no execution/live patch/pending state. Attachments/references use the ID map; orphan required refs block.

**Upload.** Target ID is reserved before write. File is regular, confined, and size/SHA-256 matched. Target repository alone sanitizes stored names; source name stays in map/ledger. Missing files/orphan refs are partial.

**Automation.** Definition/timestamps map. `next_run_at` recalculates from migration time; past one-time imports disabled/expired without catch-up. Unknown schedule/timezone/notify blocks or disables and is reported. Oversize prompt blocks; never truncate.

**Automation run.** Only terminal history maps. `queued`, `running`, and `waiting_approval` become `interrupted` with a safe note. Nothing starts/resumes.

**Approval rule.** Exact equivalence requires conversation scope, mapped conversation, empty or matching agent, `action=="allow"`, empty `tool_name`, and `tool_kind` exactly one target action. Empty wildcard/unknown kind, agent/global scope, non-allow, and tool-name-specific rules are non-equivalent and not written. Exact duplicates collapse to newest; older duplicates skip.

**Channel link/history.** Link maps to `ChatRef` and mapped room; unknown channel/invalid chat blocks. History maps by `(channel,chat,id)`; raw stays opaque; FTS is target-built. No outbound event.

**Browser history.** Snapshot imports exact `visits`. Repeated target `Record` calls are forbidden because they increment.

**Browser login.** Target normalizes origin; password goes directly to target SecretStore through repository. Profile/grant/token state remains excluded. `password_enc` is raw Base64 AES-256-GCM with no `sealed:` prefix and no plaintext fallback. It requires a valid source key and successful GCM open; wrong key/corrupt ciphertext is `SOURCE_SECRET_UNREADABLE`.

Legacy fallback is field-specific: agent/MCP secret-list JSON and Telegram `sealed:` tokens may accept their documented legacy plaintext form; browser credentials may not.

**Browser recording.** Files/hashes and room IDs preserve through historical import. `recording`/`paused` becomes `interrupted`; no recorder starts. Unknown event schema is explicit partial.

**WhatsApp device.** Excluded by default. Explicit selection is Windows-only and clean-offline-snapshot-only: the
store is copied byte for byte, must contain the `whatsmeow_device` table, and a store without a paired row is skipped
with `WHATSAPP_DEVICE_UNPAIRED`. Verify re-reads the target file digest and opens it structurally without network; it
does not claim that WhatsApp still accepts the device.

### Secret ownership

| Owner | Target secret key |
|---|---|
| agent env | `agent/<target-agent-id>/env/<NAME>` |
| MCP env + headers | `mcp/<target-mcp-id>` (repository JSON value) |
| browser login | `browser-login/<target-login-id>` |
| Telegram | `channel/telegram/token` |

Writer uses a repository that seals internally or `SecretStore.Set` where a prewritten ref is required. Source ciphertext is never copied. Verification reads in memory and compares constantly; receipt/CLI carry counts/status only, not secret names/values.

### Source stability

Hash exact DB and selected manifest before reads; read via immutable read-only SQLite/confined handles; rehash after the phase; repeat before first mutation under reacquired exclusive. Resume/verify require exact receipt fingerprint. This detects change but cannot prove an external process absent; offline snapshot creation remains a caller precondition.

Required-parent validation fails closed. Query, scan, row-iteration, and row-close errors are returned from the reader as `SOURCE_SCHEMA_UNSUPPORTED` (or the original cancellation error); they are never ignored. A successfully queried orphan is a per-item `DEPENDENCY_MISSING` blocker. Readiness is reported only after every selected reference query completes successfully.

## 3. Lease, marker, receipt, ledger, resume

### Lease lifecycle

1. Canonicalize target and acquire `storagelease.Exclusive` nonblockingly with `RoleMigrator`.
2. Inspect source/target/marker read-only. Dry-run releases without target data writes.
3. Write lifecycle reacquires exclusive and repeats admission/fingerprint checks.
4. Create generic `migrations/in-progress.json` durably before first imported object.
5. Create receipt skeleton, ID map, and append-only ledger.
6. Write through target repository/domain seams; close handles before lease release.

BL-36 coordination sidecars live outside target. Preflight/dry-run may create only those, never target root/data/key/marker/map/receipt.

Before reading any marker/control file, the target adapter rejects symlink, junction/reparse, or non-directory components from the canonical storage root through `migrations/` and `migrations/nusamation/`. Final files must also be regular, non-symlink, confined, size-bounded, and identity-stable across open. A symlinked `migrations` parent is `MIGRATION_MARKER_CORRUPT` or `MIGRATION_STATE_CONFLICT`; it never authorizes control state outside the lease.

### Marker interaction

The marker has BL-36's generic shape and `in_progress` state. Presence blocks normal reads/writes. A crash leaves it. Only this validated lifecycle may resolve it.

Marker and receipt admission compare `Volume` and `File` exactly. `Path` is diagnostic and uses `MigrationPaths.PathsEqual`; Windows case aliases of the same volume/file are accepted as the same target. Byte-for-byte `Path` comparison is not identity.

Terminal receipt must be durable and internal verification acceptable before marker closure. Closure is the last target metadata operation. Fatal failure leaves marker and failed receipt. A terminal receipt plus marker is recovered by validating target/receipt then closing.

The frozen BL-36 package exposes create/read/check but no validated close operation. ADR-0007 requires closure; BL-34/BL-36 must expose that lifecycle before the first mutating run. Direct unlink/force-clear is forbidden.

### Control files

```text
<storage>/migrations/nusamation/
  receipt.json
  id-map.json
  ledger.jsonl
  revisions/<revision>.receipt.json
```

`receipt.json` is current in-progress/terminal summary. Prior terminal receipts are immutable revisions. Ledger is append-only/fsynced and authoritative for recovery; ID map is its materialized snapshot.

Required control fields are presence-checked before typed validation. A missing `secretKeyPresent`, `issue.retryable`, `counts.imported`, or any other schema-required key is invalid even when its Go zero value would pass. Unknown fields and trailing JSON values remain invalid.

Public control parse errors use fixed messages such as `receipt is invalid; no target data was changed.` Raw decoder/parser causes and offending values stay in internal `Cause` only and never appear in CLI stderr/logs.

Per object: fsync reservation, write object, fsync commit. `operation` and `state` must agree: `reserve/reserved`, `commit/committed`, `skip/skipped`, `fail/failed`. Crash between object and commit reconciles deterministic target ID/digest. Same digest skips; different digest is `TARGET_OBJECT_CONFLICT`. This is not a distributed transaction across stores.

### Resume

Require same migration ID, target identity, source fingerprint, plan digest, selection, and valid marker/control state. Replay ledger; committed matching objects skip; pending absent objects reuse reserved ID; pending present/same digest reconcile; present/different digest refuses. Retry only uncommitted/failed selected work. Never recreate pending approvals, ACP sessions, queued turns, or external sends.

### Verify

Read-only, matching terminal receipt required. Compare fingerprint/identity/schema/plan, ID-map cardinality, per-surface counts, room/message counts and FK closure, seq/timestamps, supported bindings/options/labels, upload/workspace/recording hashes and refs, automation definitions/history/replanned policy, exact browser visits, target FTS corpus, and in-memory secret round-trip. No repair. WhatsApp device is structural only.

## 4. Surface catalog and `--only` closure

### Selectable surfaces

| ID | Source | Target | Class | Dependencies |
|---|---|---|---|---|
| `settings` | `settings` allowlist | channel settings; agent defaults | transform | `agents`,`secrets` |
| `agents` | `agents` | agent JSON + secret refs | transform | `secrets` |
| `mcp` | `mcp_servers` | global MCP + sealed values | transform | `secrets` |
| `secrets` | key + encrypted columns | SecretStore/repositories | transform | owner surface required |
| `projects` | `projects` | project folders | transform | — |
| `workspace` | `workspace/` | source-named workspace child | transform | — |
| `conversations` | `conversations` | room meta/bindings | transform | `agents`,`projects`,`workspace`,`secrets` |
| `messages` | `messages` | room JSONL | transform | `conversations`,`uploads`,`browser-recordings` |
| `labels` | `conversations.label` | room label | transform | `conversations` |
| `uploads` | uploads table/files | upload store + refs | transform | — |
| `automations` | `automations` | definitions | transform | `agents`,`projects`,`conversations`,`channel-links` |
| `automation-runs` | `automation_runs` | historical runs | transform | `automations`,`conversations` |
| `approval-rules` | `approval_rules` | exact room/action rules | exact-only | `conversations`,`agents` |
| `channel-links` | `channel_links` | room chat links | transform | `conversations`,`settings` |
| `channel-history` | `whatsapp_messages` | chat index/FTS | transform | — |
| `browser-history` | `browser_history` | exact visit snapshot | conditional 1:1 | — |
| `browser-logins` | `browser_credentials` | login + sealed password | transform | `secrets` |
| `browser-recordings` | `browser-recordings/` | historical recording | transform | `conversations` |
| `whatsapp-device` | `whatsapp.db` | device store | opt-in conditional 1:1 | Windows + clean snapshot |

`secrets` requires an owner surface (`agents`, `mcp`, `browser-logins`, or `settings`); `--only secrets` is a usage error. Dependencies are transitive and reported in `selection.effective`. Zero-record dependencies still appear complete.

### Excluded surfaces

Reported in receipt, invalid as `--only` values:

| ID | Source | Reason |
|---|---|---|
| `web-sessions` | `sessions` | different auth model; log in again |
| `live-runtime` | ACP/active/queued/inbound | handles cannot replay safely |
| `pending-approvals` | unresolved approvals | never recreate/auto-approve |
| `browser-profiles` | browser profiles | OS/process-bound |
| `browser-grants` | grants/tokens | re-establish credentials |
| `picks` | file/historical picks | temporary live-page state |
| `executables-cache` | binaries/cache/generated docs/logs | setup/diagnostic artifacts |

Expected exclusions do not make a complete migration partial; counts/reasons remain visible.

### Settings allowlist

| Source key | Target behavior |
|---|---|
| `channel.whatsapp.settings` | target channel settings; common fields exact. `ownerNumber`, `allowedNumbers`, and `allowedGroups` become contacts as migration `0028_contacts.sql` carries them (owner contact, trusted contacts, `*` → guest stranger rule, groups admitting members as guests; existing contacts and groups kept) and leave the stored document; absent `ownerNumber` + `CHANNEL_OWNER_UNMAPPED` |
| `channel.telegram.settings` | target settings; common fields exact. `ownerUserId`, `allowedUserIds`, and `allowedGroupIds` become contacts the same way; absent `ownerUserId` + warning |
| `channel.telegram.token` | decrypt to `channel/telegram/token` |
| `agent.defaults` | mapped agent ID/selections to target defaults |
| `channel.telegram.offset` | excluded runtime cursor |
| `routing.defaults` | skipped known non-portable global; room `routing_json` maps per room |
| `notify.enabled` | skipped with manual-action warning; BL-34 does not mutate unleased config outside storage |
| `app.installed_at`,`auth.*`,`update.notified` | excluded |
| any other | `UNSUPPORTED_FIELD`; never blind-copy |

`boss.workspace` is read to select destination, never written. `storage.dir`, listener, auth bootstrap, and credential config are never copied.

### Import order

1. marker/receipt/ID reservations;
2. agents/MCP/secrets;
3. dependent settings;
4. projects/workspace;
5. conversations/labels;
6. uploads/recordings;
7. messages by `(conversation,seq)`;
8. automations/runs/approvals/links/history;
9. browser history/logins/recordings;
10. optional WhatsApp device last.

All edges resolve through the ID map. Missing required parent blocks dependent write.

## 5. Acceptance and evidence

### Isolation and sample

Use scratch source/target outside repo. Set/verify `CONFIG_PATH`, `HOME`, port, and `storage.dir`; never inherit owner config. Target is a persistent filesystem (tmpfs is lost at reboot). Hash source before/after. Keep guest credentials out of all artifacts.

Real sample includes: two agents with encrypted env; MCP with encrypted env/header; two projects/workspace tree; two conversations with text/thought/tool/error/notice/labels/refs; two referenced uploads; Telegram token/browser password; repeating automation + terminal run + exact and non-equivalent approval; WhatsApp history; browser row with `visits>1`; recording; unknown field/enum; device DB excluded by default. Use synthetic canary secrets never printed.

### Required proof

| ID | Criterion | Evidence |
|---|---|---|
| A1 | dry-run writes no source/target data and reports counts/blockers | before/after hashes; stdout/stderr |
| A2 | active target refused by lease without port probe | shared holder; `STORAGE_LEASE_BUSY`; unchanged target |
| A3 | populated target without receipt refused before mutation | sentinel unchanged; `TARGET_NOT_EMPTY` |
| A3b | complete receipt with false imported count/empty map/ledger or unexplained target sentinel is refused | `MIGRATION_STATE_CONFLICT`; no verified-complete/no-op |
| A3c | missing required false/zero control fields are rejected | malformed receipt fails before admission |
| A3d | malformed control parse canary never reaches stderr | fixed safe message; canary absent |
| A4 | source byte-identical | recursive path/size/SHA-256 manifest |
| A5 | real migration and second run no duplicates | counts/receipt/ID map/ledger |
| A6 | verify compares counts/refs/timestamps/hashes/secrets | pass checks; tamper fails without repair |
| A7 | no plaintext canary in output/log/temp/control files | zero hits |
| A8 | unsupported/non-portable explicit | receipt states/issues |
| A9 | non-equivalent approval partial, not broadened | absent target rule; issue; exit `3` |
| A10 | `--only` closure and refs correct | requested/effective lists; resolved map |
| A11 | crash/resume idempotent at marker/object/receipt boundaries | injected stops; no duplicates/conflicts |
| A12 | no external effect | zero sends/server/ACP/automation/approval |
| A13 | corrupt browser ciphertext/wrong key fails closed | `SOURCE_SECRET_UNREADABLE`; never plaintext |
| A14 | required-parent query/row failure fails closed | error propagated; no readiness |
| A15 | symlinked `migrations` parent rejected | no outside control accepted |
| A16 | Windows same volume/file case alias accepted | marker/receipt identity matches through path adapter |
| A17 | application dependency boundary is clean | `go list ./application/migration` has no migration repository/control/path/target/storagelease imports; ports use domain records only |

### Windows `win11`

One real NTFS migration is mandatory; cross-build is insufficient.

0. Source is NusaMation 0.3.1 or newer (schema 14). Update NusaMation, start it once so its own migrations run, stop it, and
   export from there; an older database is refused with `SOURCE_SCHEMA_UNSUPPORTED` before any target write.
1. Explicit `CONFIG_PATH`; prove config and migrator canonical `storage.dir` match.
2. Source/target paths with spaces, quoted as single argv values.
3. Dry-run source/target hashes unchanged; only BL-36 sibling coordination allowed outside target.
4. Lock-aware scratch server causes `STORAGE_LEASE_BUSY`, no port probe/data open.
5. Two source names differing only by case cause `PATH_CASE_COLLISION` before copy.
6. Same BL-36 `Volume`/`File` with a different Windows path-case alias is accepted as the same marker/receipt target.
7. `--verify` passes exact timestamps and `visits>1`.
8. Second default run creates no duplicates.
9. Console/stderr/log/temp/receipt/map/ledger canary scan is clean.
10. Measure effective DACL for `secrets.db`, `secrets.key`, and parent via Windows security APIs or `Get-Acl`/`icacls` plus effective-access check. Record owner SID, inheritance, allow entries. `0600` is not evidence. Broad non-system principals have no read/write; Administrator/SYSTEM exceptions are recorded.
11. Default excludes `whatsapp.db`; the opt-in copies the store. Migration/verify sends nothing, and verify never
    claims pairing: run NusaShell and confirm the same device connects without a QR, or re-pair it. That confirmation is
    still outstanding (`WHATSAPP_TRANSFER_UNPROVEN` covers the non-Windows refusal only).

### Surface verification

| Surface | Comparison |
|---|---|
| settings/agents/MCP/secrets | definitions, exact policies/transports, secret round-trip; no values |
| projects/workspace | folders, source-named child, path/size/SHA-256, no root overwrite |
| conversations/messages/labels | counts, refs, seq, exact ms→ns, options/routing/labels, attachments/recordings |
| uploads | map, name/type, size/hash, transcript refs |
| automations/runs | definitions, timezone/schedule, replanned next run, historical/interrupted status |
| approval rules | exact room/action set; non-equivalent absent |
| channel links/history | chat refs, composite rows, FTS corpus, zero outbound |
| browser history/logins | exact visits/timestamp; metadata/password round-trip |
| recordings | mapped room, interrupted status, file hashes |
| WhatsApp device | file digest plus a structural read-only open; pairing not claimed |

Done requires real sample, A1–A17, `win11`, and QA verdict. Unproven Windows/WhatsApp claims remain unverified.

Known Windows gap (2026-12-03): item 10 is measured but not met. The secret store creates `secrets.db` and `secrets.key`
with mode `0600`, which Windows does not translate into a restricting DACL: both files inherit the parent directory's
entries, so `BUILTIN\Users` can read and `NT AUTHORITY\Authenticated Users` can modify them (owner `WIN11\jahrulnr`,
inheritance on, no explicit entries). Restricting the DACL is a target-storage task, not a migration task, and it is not
done yet.

## 6. Delivered slices

**Slice 1 — admission (implemented).** CLI/orchestrator + source/target preflight + exclusive lease + receipt/ID-map/
ledger schemas and serializers with zero imported objects and zero target mutation, plus the §0 boundary: domain
semantic records and ports; infrastructure-only JSON DTOs/adapters; application-owned `Request`/`Report`/`Error`; no
application imports of migration infrastructure.

**Slice 2 — import (implemented).** `storagelease.CloseMarker` (validated, exclusive-only), the control store that
writes/reads receipt, ID map, ledger, and revisions atomically, the neutral import records and per-surface reader
methods, per-owner `Import`/`ImportDigest` seams in the target repositories, the target writer (deterministic ids,
reserve/commit ledger, per-object digest, batched snapshots, marker closure), the application orchestrator (import
order, resume, idempotent no-op, internal verify), real `--verify`, and the install-time offer.

**Next.** The §5 evidence matrix on Windows (`win11`), the exhaustive per-field semantic verification of §5, and
the end-to-end WhatsApp device transfer proof (the code exists as an opt-in).

## 7. Control schemas

The following JSON Schemas are normative. Implementations may use equivalent typed validation but must reject unknown fields and preserve these shapes.

### 7.1 Receipt

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://nusashell.local/schemas/bl34/receipt.schema.json",
  "title": "BL-34 NusaMation migration receipt",
  "type": "object",
  "additionalProperties": false,
  "required": ["formatVersion", "migrationId", "revision", "status", "source", "target", "selection", "planDigest", "startedAt", "updatedAt", "surfaces", "verify", "artifacts"],
  "properties": {
    "formatVersion": {"const": 1},
    "migrationId": {"type": "string", "pattern": "^[0-9a-f]{32}$"},
    "revision": {"type": "integer", "minimum": 1},
    "status": {"enum": ["in_progress", "complete", "partial", "failed"]},
    "source": {
      "type": "object", "additionalProperties": false,
      "required": ["kind", "root", "schemaVersion", "fingerprint"],
      "properties": {
        "kind": {"const": "nusamation"},
        "root": {"type": "string", "minLength": 1},
        "schemaVersion": {"type": "integer", "minimum": 1, "maximum": 14},
        "fingerprint": {"$ref": "#/$defs/fingerprint"}
      }
    },
    "target": {
      "type": "object", "additionalProperties": false,
      "required": ["identity", "storageRoot", "workspaceRoot", "workspaceChild"],
      "properties": {
        "identity": {"$ref": "#/$defs/identity"},
        "storageRoot": {"type": "string", "minLength": 1},
        "workspaceRoot": {"type": "string", "minLength": 1},
        "workspaceChild": {"type": "string", "minLength": 1}
      }
    },
    "selection": {
      "type": "object", "additionalProperties": false,
      "required": ["requested", "effective"],
      "properties": {
        "requested": {"type": "array", "uniqueItems": true, "items": {"$ref": "#/$defs/surface"}},
        "effective": {"type": "array", "minItems": 1, "uniqueItems": true, "items": {"$ref": "#/$defs/surface"}}
      }
    },
    "planDigest": {"$ref": "#/$defs/digest"},
    "startedAt": {"type": "string", "format": "date-time"},
    "updatedAt": {"type": "string", "format": "date-time"},
    "finishedAt": {"type": "string", "format": "date-time"},
    "surfaces": {
      "type": "object", "additionalProperties": false, "minProperties": 26, "maxProperties": 26,
      "properties": {
        "settings": {"$ref": "#/$defs/surfaceResult"},
        "agents": {"$ref": "#/$defs/surfaceResult"},
        "mcp": {"$ref": "#/$defs/surfaceResult"},
        "secrets": {"$ref": "#/$defs/surfaceResult"},
        "projects": {"$ref": "#/$defs/surfaceResult"},
        "workspace": {"$ref": "#/$defs/surfaceResult"},
        "conversations": {"$ref": "#/$defs/surfaceResult"},
        "messages": {"$ref": "#/$defs/surfaceResult"},
        "labels": {"$ref": "#/$defs/surfaceResult"},
        "uploads": {"$ref": "#/$defs/surfaceResult"},
        "automations": {"$ref": "#/$defs/surfaceResult"},
        "automation-runs": {"$ref": "#/$defs/surfaceResult"},
        "approval-rules": {"$ref": "#/$defs/surfaceResult"},
        "channel-links": {"$ref": "#/$defs/surfaceResult"},
        "channel-history": {"$ref": "#/$defs/surfaceResult"},
        "browser-history": {"$ref": "#/$defs/surfaceResult"},
        "browser-logins": {"$ref": "#/$defs/surfaceResult"},
        "browser-recordings": {"$ref": "#/$defs/surfaceResult"},
        "whatsapp-device": {"$ref": "#/$defs/surfaceResult"},
        "web-sessions": {"$ref": "#/$defs/surfaceResult"},
        "live-runtime": {"$ref": "#/$defs/surfaceResult"},
        "pending-approvals": {"$ref": "#/$defs/surfaceResult"},
        "browser-profiles": {"$ref": "#/$defs/surfaceResult"},
        "browser-grants": {"$ref": "#/$defs/surfaceResult"},
        "picks": {"$ref": "#/$defs/surfaceResult"},
        "executables-cache": {"$ref": "#/$defs/surfaceResult"}
      }
    },
    "verify": {
      "type": "object", "additionalProperties": false,
      "required": ["status", "checks"],
      "properties": {
        "status": {"enum": ["not_run", "pass", "partial", "fail"]},
        "checks": {"type": "array", "items": {"$ref": "#/$defs/verifyCheck"}}
      }
    },
    "artifacts": {
      "type": "object", "additionalProperties": false,
      "required": ["receipt", "idMap", "ledger", "previousReceipts"],
      "properties": {
        "receipt": {"const": "migrations/nusamation/receipt.json"},
        "idMap": {"const": "migrations/nusamation/id-map.json"},
        "ledger": {"const": "migrations/nusamation/ledger.jsonl"},
        "previousReceipts": {"type": "array", "items": {"type": "string", "pattern": "^migrations/nusamation/revisions/[1-9][0-9]*\\.receipt\\.json$"}}
      }
    },
    "warnings": {"type": "array", "items": {"type": "string", "maxLength": 500}}
  },
  "$defs": {
    "digest": {"type": "string", "pattern": "^[0-9a-f]{64}$"},
    "identity": {
      "type": "object", "additionalProperties": false,
      "required": ["path", "volume", "file"],
      "properties": {
        "path": {"type": "string", "minLength": 1},
        "volume": {"type": "string", "minLength": 1},
        "file": {"type": "string", "minLength": 1}
      }
    },
    "fingerprint": {
      "type": "object", "additionalProperties": false,
      "required": ["dbSHA256", "manifestSHA256", "secretKeyHMAC", "secretKeyPresent", "schemaVersion"],
      "properties": {
        "dbSHA256": {"$ref": "#/$defs/digest"},
        "manifestSHA256": {"$ref": "#/$defs/digest"},
        "secretKeyHMAC": {"$ref": "#/$defs/digest"},
        "secretKeyPresent": {"type": "boolean"},
        "schemaVersion": {"type": "integer", "minimum": 1, "maximum": 14}
      }
    },
    "surface": {"enum": ["settings", "agents", "mcp", "secrets", "projects", "workspace", "conversations", "messages", "labels", "uploads", "automations", "automation-runs", "approval-rules", "channel-links", "channel-history", "browser-history", "browser-logins", "browser-recordings", "whatsapp-device"]},
    "sourceRef": {
      "type": "object", "additionalProperties": false,
      "required": ["kind", "idParts"],
      "properties": {
        "kind": {"type": "string", "minLength": 1, "maxLength": 80},
        "idParts": {"type": "array", "minItems": 1, "items": {"type": "string", "maxLength": 2048}}
      }
    },
    "issue": {
      "type": "object", "additionalProperties": false,
      "required": ["code", "field", "message", "retryable"],
      "properties": {
        "code": {"type": "string", "pattern": "^[A-Z][A-Z0-9_]{2,79}$"},
        "source": {"$ref": "#/$defs/sourceRef"},
        "field": {"type": "string", "maxLength": 300},
        "message": {"type": "string", "minLength": 1, "maxLength": 500},
        "retryable": {"type": "boolean"}
      }
    },
    "counts": {
      "type": "object", "additionalProperties": false,
      "required": ["source", "imported", "skipped", "unsupported", "failed", "blocked"],
      "properties": {
        "source": {"type": "integer", "minimum": 0},
        "imported": {"type": "integer", "minimum": 0},
        "skipped": {"type": "integer", "minimum": 0},
        "unsupported": {"type": "integer", "minimum": 0},
        "failed": {"type": "integer", "minimum": 0},
        "blocked": {"type": "integer", "minimum": 0}
      }
    },
    "surfaceResult": {
      "type": "object", "additionalProperties": false,
      "required": ["state", "counts", "issues"],
      "properties": {
        "state": {"enum": ["not_selected", "pending", "complete", "partial", "excluded", "failed", "blocked"]},
        "counts": {"$ref": "#/$defs/counts"},
        "issues": {"type": "array", "items": {"$ref": "#/$defs/issue"}}
      }
    },
    "verifyCheck": {
      "type": "object", "additionalProperties": false,
      "required": ["surface", "name", "status"],
      "properties": {
        "surface": {"type": "string", "minLength": 1, "maxLength": 80},
        "name": {"type": "string", "minLength": 1, "maxLength": 120},
        "status": {"enum": ["pass", "fail", "skipped"]},
        "expected": {"type": ["string", "integer", "boolean"]},
        "actual": {"type": ["string", "integer", "boolean"]}
      }
    }
  }
}
```

### 7.2 ID map

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://nusashell.local/schemas/bl34/id-map.schema.json",
  "title": "BL-34 source-qualified ID map",
  "type": "object",
  "additionalProperties": false,
  "required": ["formatVersion", "migrationId", "planDigest", "updatedAt", "bindings"],
  "properties": {
    "formatVersion": {"const": 1},
    "migrationId": {"type": "string", "pattern": "^[0-9a-f]{32}$"},
    "planDigest": {"type": "string", "pattern": "^[0-9a-f]{64}$"},
    "updatedAt": {"type": "string", "format": "date-time"},
    "bindings": {
      "type": "array",
      "items": {
        "type": "object", "additionalProperties": false,
        "required": ["source", "target", "status"],
        "properties": {
          "source": {
            "type": "object", "additionalProperties": false,
            "required": ["kind", "idParts"],
            "properties": {
              "kind": {"type": "string", "minLength": 1, "maxLength": 80},
              "idParts": {"type": "array", "minItems": 1, "items": {"type": "string", "maxLength": 2048}}
            }
          },
          "target": {
            "type": "object", "additionalProperties": false,
            "required": ["kind", "id"],
            "properties": {
              "kind": {"enum": ["agent", "mcp", "project", "workspace", "conversation", "message", "upload", "automation", "automation-run", "approval-rule", "channel-link", "channel-message", "browser-history", "browser-login", "browser-recording", "whatsapp-device", "setting", "secret"]},
              "id": {"type": "string", "minLength": 1, "maxLength": 2048}
            }
          },
          "status": {"enum": ["reserved", "committed"]},
          "objectDigest": {"type": "string", "pattern": "^[0-9a-f]{64}$"}
        }
      }
    }
  }
}
```

### 7.3 Ledger line

One JSON object per line in `ledger.jsonl`; append-only and fsynced.

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://nusashell.local/schemas/bl34/ledger.schema.json",
  "title": "BL-34 migration ledger line",
  "description": "One JSON object per line in migrations/nusamation/ledger.jsonl; lines are append-only and fsynced.",
  "type": "object",
  "additionalProperties": false,
  "required": ["formatVersion", "migrationId", "seq", "at", "surface", "source", "target", "operation", "state", "planDigest"],
  "properties": {
    "formatVersion": {"const": 1},
    "migrationId": {"type": "string", "pattern": "^[0-9a-f]{32}$"},
    "seq": {"type": "integer", "minimum": 1},
    "at": {"type": "string", "format": "date-time"},
    "surface": {"type": "string", "minLength": 1, "maxLength": 80},
    "source": {
      "type": "object", "additionalProperties": false,
      "required": ["kind", "idParts"],
      "properties": {
        "kind": {"type": "string", "minLength": 1, "maxLength": 80},
        "idParts": {"type": "array", "minItems": 1, "items": {"type": "string", "maxLength": 2048}}
      }
    },
    "target": {
      "type": "object", "additionalProperties": false,
      "required": ["kind", "id"],
      "properties": {
        "kind": {"enum": ["agent", "mcp", "project", "workspace", "conversation", "message", "upload", "automation", "automation-run", "approval-rule", "channel-link", "channel-message", "browser-history", "browser-login", "browser-recording", "whatsapp-device", "setting", "secret"]},
        "id": {"type": "string", "minLength": 1, "maxLength": 2048}
      }
    },
    "operation": {"enum": ["reserve", "commit", "skip", "fail"]},
    "state": {"enum": ["reserved", "committed", "skipped", "failed"]},
    "planDigest": {"type": "string", "pattern": "^[0-9a-f]{64}$"},
    "objectDigest": {"type": "string", "pattern": "^[0-9a-f]{64}$"},
    "code": {"type": "string", "pattern": "^[A-Z][A-Z0-9_]{2,79}$"},
    "message": {"type": "string", "maxLength": 500}
  }
}
```
