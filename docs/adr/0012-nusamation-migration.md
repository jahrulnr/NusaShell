# ADR-0012: NusaMation migration through a neutral model

## Status

**Revision 1 — 2026-11-30 — slice-1 boundary amendment.** Reviewer finding 8 is accepted. Neutral semantic records and migration ports belong to the domain side; JSON control DTOs, SQLite reading, target admission, path adapters, and lease/error translation remain infrastructure. Application owns `Request`, `Report`, selection orchestration, and the canonical public `Error`. Receipt/map/ledger wire DTOs stay infrastructure-only; there is no application mirror. Findings 1–7 clarify the existing CLI/schema contract rather than changing its shape.

Proposed — 2026-11-30. BL-34 SA contract against NusaShell base `8ff10ab` / tree `b2240f78` and NusaMation `1cd5a24` / tree `c4f4746f`, amended against the current dirty slice-1 tree. Slice 1 is admission-only; no import writer or target mutation is implemented.

## Context

The owner wants a NusaMation installation moved to NusaShell without manually rebuilding conversations, files, agents, channel history, and settings. The systems share some SQLite concepts but not identities, secret encodings, transcript formats, runtime state, or every aggregate field.

A file copy is unsafe: NusaMation secret ciphertext cannot be opened by NusaShell's vault, source IDs do not satisfy all target conventions, browser history has incrementing write semantics, and live ACP/approval/channel state cannot be replayed. A direct cross-database importer is also unsafe: it bypasses NusaShell domain invariants and repository ownership.

BL-36 supplies the required storage-wide lease. Its generic marker blocks normal storage opens during migration. The frozen BL-36 code can create and read that marker but has no validated close operation; ADR-0007 requires marker closure after a durable terminal receipt. That missing lifecycle seam is a prerequisite for BL-34's first mutating slice.

## Decision

### 1. One command, one source reader, one neutral model, one target writer

The only source in this batch is NusaMation:

```text
nusashell migrate nusamation --from <dir> --into <storage> [--dry-run] [--verify] [--only <surface>]
```

The CLI/orchestrator selects a source reader. The reader emits a neutral migration model. A NusaShell writer consumes that model through domain constructors and repository ports. The migrator never inserts cross-package SQL, opens target repositories before the exclusive lease, or writes target storage formats behind repository boundaries.

A future `migrate openclaw` or `migrate hermes-agent` reader can emit the same neutral model without changing the command hierarchy or writer.

### 2. Source is an explicit offline snapshot

`--from` is mandatory and is never inferred from `NUSAMATION_DATA_DIR`, a home directory, or a running process. The caller supplies a frozen copy made after NusaMation is stopped. The reader opens SQLite with `mode=ro&immutable=1`, runs no migration/checkpoint, changes no mode, and creates no lock or sidecar in the source.

Preflight accepts schema versions 1–14. A database with WAL/SHM state is refused until the caller supplies a clean checkpointed copy. Source files are confined to their declared roots; traversal and symlink/junction escapes fail closed. A fingerprint is checked before and after each read phase and again immediately before target mutation.

The lease proves target ownership only for lock-aware NusaShell processes. It does not prove that an external writer or old binary is absent. The CLI never probes `:10994` or any other port.

### 3. Target admission is exclusive and receipt-bound

Every preflight, verify, and write lifecycle takes `storagelease.Acquire(target, Exclusive, RoleMigrator)` nonblockingly. Shared server/CLI holders cause `STORAGE_LEASE_BUSY`. Unsupported filesystems and no-op adapters fail closed.

The target is admitted only when it is absent/empty or has a valid receipt with the same target identity, source fingerprint, plan digest, selection, and migrator format. Any other populated target is refused as `TARGET_NOT_EMPTY` before mutation. There is no general merge.

Target identity is `(Volume, File)` from BL-36. `Identity.Path` is diagnostic and is compared only with the OS-native path-equality adapter; Windows case aliases of the same volume/file are the same target. Marker, receipt, and lease identity checks follow that rule.

Preflight releases its lease without writing target data. The write lifecycle reacquires exclusive and repeats source/target checks before creating the generic marker. The marker is durable before the first imported object.

### 4. IDs are mapped, not reused

Target IDs are minted through target domain rules and reserved durably before object writes. The ID map is keyed by `(source kind, source ID parts)`, so composite source identities such as `(chat_jid, message_id)` and `(profile, url)` cannot collide.

Every foreign key, transcript reference, attachment, recording reference, channel link, automation binding, and secret owner is rewritten through this map. Source IDs remain in the map/ledger for audit and deduplication, never as target path elements.

A reservation ledger entry is fsynced before an object write; a committed entry follows it. If a crash lands between those records, resume reconciles the deterministic target identity and object digest. This is deliberately not described as a distributed transaction across SQLite, JSONL, files, and the secret store.

### 5. Unknown and non-portable data is explicit

The neutral model carries typed records plus explicit `Unsupported` items naming source kind, source ID, field path, and reason code. Unknown JSON fields/enums are not silently discarded or coerced and produce partial results. Known fields with no target equivalent are skipped with an explicit `FIELD_NOT_PORTABLE` issue rather than silently lost. An object with unsupported required semantics is not written.

Expected policy exclusions (web sessions, live ACP/turns, pending approvals, browser profiles/grants/tokens, picks, executables/cache) appear as `excluded` in the receipt and do not make an otherwise complete migration partial. Selected item-level failures and unsupported imported-object fields do.

### 6. Secrets are decrypted in memory and sealed by the target

The reader validates the 32-byte Base64 `secret.key`, opens NusaMation AES-256-GCM values in memory, and supports the documented legacy plaintext-JSON fallback. A `SecretPayload` handle is opaque: it has no JSON/string/error representation and is consumed only by the writer or verifier.

The writer calls the target `SecretStore`/repository seam. NusaShell seals under its own `secrets.key` and associated-data name. Old ciphertext is never copied. Agent env, MCP env/headers, browser-login passwords, and Telegram tokens use their target repository-owned secret keys.

Legacy plaintext fallback is field-specific, not universal. Agent/MCP secret-list JSON and Telegram's `sealed:` token format may accept their documented legacy plaintext form. `browser_credentials.password_enc` is always raw Base64 AES-GCM with no prefix and has no plaintext fallback: it requires a valid source key and successful GCM open. Corrupt ciphertext or a wrong key is `SOURCE_SECRET_UNREADABLE`, never importable plaintext.

Plaintext never enters stdout, stderr, logs, temporary files, receipt, ID map, or ledger. Secret verification decrypts both sides in memory, compares in constant time, and records only `pass`/`fail` and counts. Best-effort memory zeroing is not claimed as a guarantee.

### 7. Import order follows dependency closure

`--only` accepts one comma-separated list of canonical surface IDs. Dependencies are added automatically and reported separately from requested surfaces.

Import order is:

1. receipt/marker/ID reservations;
2. agents, MCP servers, and their secrets;
3. settings that depend on agents, projects, and the selected workspace;
4. projects and workspace assets;
5. conversations and labels, uploads, historical recordings, then messages;
6. automations and historical runs, exact-equivalent approval rules, channel links and channel history;
7. browser history/logins/recordings;
8. opt-in WhatsApp device snapshot last.

No step starts a server, resumes an ACP session, runs an automation, recreates a pending approval, or sends an external message.

### 8. Receipt, ledger, resume, and verify are one lifecycle

Target control files live under:

```text
<storage>/migrations/nusamation/
  receipt.json
  id-map.json
  ledger.jsonl
  revisions/<revision>.receipt.json
```

`receipt.json` is the current terminal or in-progress summary. Prior terminal receipts are immutable revision files. The ledger is append-only and authoritative for recovery; the ID map is a materialized snapshot.

Control admission is fail-closed. Required scalar/object fields are presence-checked before typed validation, so absent `false`/`0` cannot masquerade as supplied values. Receipt per-surface `imported` counts must equal the number of committed ledger/ID-map bindings for that surface. In slice 1's zero-object mode, every effective surface must have zero imported count, zero committed binding, and no non-control target entry; otherwise verify/no-op is refused. Public parse errors are fixed safe messages and never interpolate raw decoder causes or field values.

A matching complete receipt makes a second normal run a no-op. A matching in-progress/partial/failed receipt permits validated resume of uncommitted or failed selected items. A changed source fingerprint, plan, selection, or target identity refuses merge/overwrite.

`--verify` is read-only and requires a matching terminal receipt. It first proves receipt/map/ledger/target consistency, then compares counts, mapped references, sequence/timestamps, file hashes, browser visit snapshots, FTS behavior, and secret round-trip. Source snapshot counts are planning evidence, never proof that target objects committed. It never repairs the target. WhatsApp device verification is structural only; a pairing claim requires real `win11` evidence.

### 9. Exact target import seams are required

Current target ports are sufficient for many records but not all migration semantics:

- conversation import must preserve source IDs, labels, counters, and timestamps instead of stamping `time.Now`;
- upload import must accept a reserved target ID and stream/hash rather than mint an ID after writing;
- browser history needs snapshot import with exact `visits`, not repeated `Record` calls;
- recordings need historical import with reserved ID, interrupted status, and exact files/timestamps, not live `Start`;
- any channel-link or other record whose current constructor stamps time needs an equivalent hydration/import path if its timestamp is verified.

These capabilities belong to target repository/domain seams. The migrator must not work around them with direct SQL or private struct mutation.

### 10. Application/domain/infrastructure boundary

The dependency direction is CLI composition → application → domain ports; infrastructure implements those ports and depends on domain records. Application never imports migration repository implementations, control DTOs, path adapters, or `storagelease`.

Domain owns the provider-independent semantic records and invariants: `SurfaceID`, `Selection`, `SourceRef`, `TargetRef`, `StorageIdentity`, `SourceFingerprint`, `Issue`, `Counts`, `SurfaceResult`, `VerifyCheck`, `VerifyResult`, `SourceDescriptor`, `TargetDescriptor`, `Artifacts`, `Receipt`, `IDBinding`, `IDMap`, `LedgerEntry`, `SourceSnapshot`, `TargetConfig`, `TargetInspection`, and `MigrationMarker`. Their JSON tags and storage paths are not domain concerns.

Domain repository ports are:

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

Application owns `Mode`, `Request`, `Report`, selection orchestration, lifecycle sequencing, and the canonical public error:

```go
type Error struct {
    Code     string
    Message  string
    ExitCode int
    Cause    error
}
```

Domain validation returns plain sentinel errors. Infrastructure adapters translate their own storage/lease/control failures into domain sentinels or a neutral adapter error at the port boundary; the composition root maps those to `application/migration.Error`. CLI renders only `Error.Code` and `Error.Message`; `Cause` stays internal. No application signature exposes `*storagelease.Error`, `*control.Error`, `*nusamation.Snapshot`, `control.Identity`, or `migrationtarget.Inspection`.

## Alternatives rejected

- **Copy SQLite/files directly:** incompatible secrets, IDs, schemas, and live state; bypasses invariants.
- **Probe the server port:** neither necessary nor proof of storage ownership.
- **Merge into any existing target:** unsafe across transcripts, SQLite, secrets, and shared files.
- **Replay browser visits/runs/messages as new events:** inflates counts and can cause external side effects.
- **Broaden approval rules to the nearest target action:** violates D-52 and can grant permission the owner never gave.
- **Persist plaintext secret in staging JSON:** violates the secret contract and creates durable exposure.

## Consequences

- Migration is resumable and auditable but intentionally refuses ambiguous targets.
- Some NusaMation fields have no target equivalent and produce explicit partial/excluded results.
- The first BE slice can prove all refusal paths with zero imported objects.
- BL-34 cannot complete a mutating lifecycle until BL-36 exposes validated marker closure.
- Windows acceptance requires a real `win11` migration; cross-compilation is insufficient.

## Acceptance trace

| Brief requirement | Contract section in `docs/migrate-nusamation.md` |
|---|---|
| Flags, exits, receipt, catalog, idempotency, preflight, lease, marker, verify | CLI contract; control schemas |
| Neutral model, source-qualified IDs, unknown fields | Neutral model; ID-map schema |
| Secret flow and Windows ACL measurement | Neutral model; acceptance |
| Import order and `--only` closure | Surface catalog |
| Crash/resume ledger and populated-target refusal | Lifecycle; ledger schema |
| Slice-1 layer ownership and exact ports | §0; ADR-0012 §10 |
| Windows proof | Acceptance |

The compact execution flow is maintained outside the repo at `~/.memory/media-jahrulnr-storage-workspace-nusashell/design/migrate-nusamation/`.
