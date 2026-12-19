# ADR-0007: Cross-process storage lease

## Status

Implemented — the shared/exclusive lease, holder records, and migration marker protocol below are in force in `infrastructure/repository/storagelease`; `serve` and every storage-opening CLI command acquire the lease before opening storage.

## Context

NusaShell has locks around individual conversation files, not around the whole storage root. The Unix implementation uses `flock`; Windows uses `LockFileEx`; the fallback build can be a no-op. That does not prevent a migration from racing with `serve`, another storage-opening CLI command, or initialization of `secrets.db`.

The current `serve` path calls `admin.LoadBoot(true)` before composing the server. `LoadBoot` opens the secret store, which can create `secrets.db`, its key, and directories. Therefore the server must acquire its storage lease before `LoadBoot` and before opening any repository or database. A lease acquired later in `compose` is too late.

The migration target may be an existing or not-yet-created storage directory. The migrator must establish that no lock-aware NusaShell process is using that path without probing an HTTP port. A lock-file's existence is not evidence that a process is alive: the sidecar must remain in place permanently, while the operating system's lock state is authoritative.

## Decision

### 1. Lease identity and paths

The lease protects one resolved `storage.dir` directory. Every participant derives the same identity from the same resolved path:

1. Resolve the configured or explicit storage path to an absolute path and clean `.` and `..` components. A relative `storage.dir` uses the current config resolver's existing working-directory semantics; it is not silently rebased to the config file. `~` and environment expansion are performed only by the existing config resolver; the lease layer does not reinterpret path strings.
2. Resolve existing symlinks/junctions/reparse points to their physical path. For a not-yet-existing storage directory, resolve the nearest existing parent and append every missing path component. The configured directory's parent must be creatable and writable before any storage file is opened.
3. On Unix, resolve symlinks and use the filesystem's native path lookup; do not lowercase paths because Unix filesystems can be either case-sensitive or case-insensitive. On Windows, volume identity and path comparison follow native Windows rules: drive-letter aliases normalize to one volume, components compare ordinal case-insensitively, and existing reparse points resolve to the final path. Do not implement Windows case-folding with the process locale. A path with spaces remains an ordinary path component.
4. The storage directory itself cannot be a filesystem root. If canonical identity cannot be established, fail closed before creating/opening storage data.

The path identity recorded in holder/marker metadata is the operating-system identity of the opened main sidecar file, not a hash of the raw input string:

- Unix: filesystem device ID plus sidecar inode/file identity.
- Windows: volume identity plus the sidecar file ID. Before the sidecar exists, derive its path from the final path returned by the OS for the parent and the leaf under native ordinal case-insensitive lookup.

This makes case-only drive/path spellings and symlink/junction aliases identify the same sidecar on Windows and on case-insensitive filesystems, while preserving distinct names on case-sensitive filesystems. If the OS cannot resolve a stable volume/file identity, reject the path instead of hashing an unnormalized string.

For a canonical storage directory `<parent>/<leaf>`, use these stable coordination paths beside (outside) the storage root:

```text
<parent>/.<leaf>.nusashell.lock
<parent>/.<leaf>.nusashell.server.lock
<parent>/.<leaf>.nusashell.lock.holders/<holder-id>.json
```

The main sidecar is a permanent regular file. It is opened/created without truncation, validated not to be a symlink or directory, and **never unlinked or renamed** by server, CLI, migration lifecycle, or shutdown. Native path resolution makes case-only spellings reach the same sidecar on case-insensitive filesystems and remain distinct on case-sensitive filesystems. Resolving the storage path before deriving the sibling path makes existing symlink/junction aliases share the same sidecar. If the sidecar or holder directory cannot be safely opened/created, report a lease-path error and do not access storage.

The server sidecar `<parent>/.<leaf>.nusashell.server.lock` is a second permanent regular file with the same creation and validation rules as the main sidecar. Only `serve` locks it, exclusively.

The sidecar's contents do not encode whether a process is alive and are not a lock token. The kernel lock on the sidecar is authoritative. Its file identity must remain stable; never delete it to “clear” a lock.

### 2. Process holder records

Every process that attempts a storage lease registers a separate holder record before acquiring the main lease:

- Generate a cryptographically random 128-bit holder ID, rendered as 32 lowercase hexadecimal characters, and create the record file with exclusive-create semantics; never reuse a name.
- Take a nonblocking exclusive OS lock on that holder file before writing it. Write immutable diagnostic metadata: protocol version, holder ID, canonical storage identity, PID, process start time in UTC, executable/command name, NusaShell version, and requested role (`server`, `storage-cli`, or `migrator`). Do not write secrets, owner message content, or database data.
- Keep the holder file handle and its lock for the full lifetime of the main lease. The handle must not be inherited by agent/child processes. The file's content is diagnostic only; a PID or timestamp never proves liveness by itself.
- If holder registration or the holder lock fails, do not attempt storage access.

The unique holder lock lets another process identify active NusaShell holders without trusting PID reuse. A process that can acquire a holder file's OS lock has no live owner holding that handle; its record is stale. Stale records are removed only while the caller holds the main exclusive lease. The main sidecar itself is never considered stale.

### 3. Shared and exclusive protocol

All file locking is nonblocking. Contention returns a readable error; it never waits indefinitely and never panics.

| Participant | Main sidecar lock | Lifetime |
|---|---|---|
| `serve` process | Shared on the main sidecar, plus Exclusive on the server sidecar | From before `LoadBoot` through shutdown, after every repository/database is closed and the final storage flush has completed |
| Any CLI command that opens or reads storage | Shared | Before the first storage open through the last close; includes admin commands and conversation repair, not only mutators |
| Any CLI command that writes/replaces/removes storage | Shared while it uses normal repositories; an operation replacing the whole storage root uses exclusive | Through its last durable write and close |
| Read-only migration preflight | Exclusive, nonblocking | From target preflight through its last read-only check |
| Executing migration lifecycle | Exclusive, nonblocking | Acquired immediately before the first target mutation and held through all target handles closing and the lifecycle's durable terminal outcome |

All nested repository opens in one process/storage use one lease instance/handle; they must not independently convert or release the process's lock. A regular server/CLI lease is shared so ordinary work may continue under existing repository/SQLite concurrency rules. A migrator's exclusive lease excludes every participating shared holder and every other migration.

The server sidecar keeps one server per storage. SQLite treats a closing connection as the last one when it wins the WAL dead-man-switch lock, and a second server whose shutdown wins it unlinks `-wal` and `-shm` under the first (ticket #317). A second `serve` therefore fails with `STORAGE_LEASE_BUSY`, listing the serving holder, before it opens secrets, SQLite, or any repository; its only write is the refusal line appended to the server log. CLI commands take only the shared main lease.

#### Registration and release ordering

1. Resolve the canonical path and verify the local filesystem support described below.
2. Ensure only the parent needed for the sibling sidecars exists; do not create or open the storage root/data files yet.
3. Create and lock the process holder record, then attempt the appropriate nonblocking lock on the permanent main sidecar. A server then takes the server sidecar exclusively, nonblocking.
4. Only after the main lock succeeds may the process open storage. On failure, collect verified holder diagnostics, remove its own holder record, and return.
5. On normal shutdown, stop admitting storage work, flush and close all storage handles, release and delete this process's holder record while still holding the main lease, then release the main lease last. The record file may be deleted after its own handle is closed; the main sidecar may not. A server releases the server sidecar immediately before the main lease.

On Unix the adapter may use whole-file `flock` shared/exclusive locks; on Windows use a shared/exclusive `LockFileEx` range on the permanent sidecar. The primitive may differ, but all supported adapters must provide the same nonblocking shared/exclusive behavior. A platform adapter that currently implements locking as a no-op is unsupported for this lease and must return an error instead of claiming success.

### 4. Server startup and shutdown

The server startup sequence is:

1. Read and resolve config without opening storage data; derive canonical `storage.dir`.
2. Acquire the shared lease and the exclusive server lock. Only the server log file opens earlier, so a refused server can record why it stopped.
3. Inspect `<storage.dir>/migrations/in-progress.json` before `LoadBoot`, secret-store creation, SQLite open/migration, seeding, or repository construction.
4. If an incomplete marker exists or is malformed, release the lease and fail startup with `MIGRATION_INCOMPLETE` or `MIGRATION_MARKER_CORRUPT`. Do not open or repair the application store.
5. Otherwise call `LoadBoot`, initialize and serve while holding the lease.
6. Shut down using the existing barrier; close/flush all storage consumers, then release the lease last.

If migration acquires the exclusive lease first, server startup fails promptly with `STORAGE_LEASE_BUSY`. If a server acquires shared first, migration fails before writing. No port check, including `:10994`, participates in this protocol.

Every ordinary CLI command that opens the target storage follows the same order: acquire shared lease, inspect the marker, then open a repository. A marker blocks reads as well as writes. Only a validated migration lifecycle holding the exclusive lease may inspect or resolve an incomplete target; BL-34 defines its commands and source-specific recovery semantics. Config-only commands that never open the storage root do not need this lease.

### 5. Generic migration marker

Only a migration orchestrator holding the exclusive lease may create or update the marker. It validates the target identity, then atomically writes and flushes:

```text
<storage.dir>/migrations/in-progress.json
```

The generic marker contains only control metadata: format version, a cryptographically random 128-bit migration ID rendered as 32 lowercase hexadecimal characters, canonical target identity, start time, and status (`in_progress`). It contains no secret values, imported message bodies, or other migration payload. Source fingerprints, source kind, phase/checkpoint, ledgers, and receipts are source-migrator data owned by BL-34; this ADR does not define their shape or semantics.

The marker must be durable before the first target data mutation. It remains `in_progress` while any migration work is incomplete or its terminal outcome is not durable. The marker may be closed only by the migration lifecycle that has validated completion and durably recorded its own terminal outcome. Marker closure is the last target metadata operation before closing storage and releasing the exclusive lease. The exact receipt format and partial-result policy belong to BL-34.

The marker has one state, `in_progress`. Its presence blocks normal storage use. A crash leaves that state unchanged. The server does not infer completion from marker age, PID, or unrelated receipt existence.

- A crash releases the OS lease automatically but leaves the marker in place. Server startup then refuses before `LoadBoot`; only the originating migrator's validated lifecycle may complete or recover that target. No general storage command may bypass or clear an incomplete marker.

If marker creation fails, the migration stops before the first target data write. If the migrator cannot durably record its terminal outcome or close the marker, the marker remains and server startup stays blocked. Marker closure is owned by a validated migrator lifecycle; BL-36 defines no force-clear or direct marker-removal path.

### 6. Read-only migration preflight guarantee

The read-only migration preflight acquires the same exclusive lease, holds it while reading the resolved target and source copy, and performs no target data writes. Existing target SQLite files may only be opened read-only, with schema migration and write pragmas disabled; if they cannot be inspected in read-only mode, preflight fails without changing them. An absent `nusashell.db` is treated as absent, never materialized. It does not create `storage.dir`, `nusashell.db`, `secrets.db`, `secrets.key`, a migration marker, an ID map, or a receipt. It may create the parent directory required for coordination, the permanent sibling lock sidecar, and a temporary holder record outside `storage.dir`; it deletes its holder record on exit and never deletes the main sidecar.

A successful preflight proves only that, **during the interval in which it held the exclusive lease**, no lock-aware NusaShell process had the shared lease for that canonical path on a supported filesystem. After preflight releases the lock, a server or CLI may start. Therefore the actual migration lifecycle must acquire exclusive again and repeat all target/live-state checks immediately before its first write. Preflight does not reserve the storage, prove that an external writer is absent, or detect an older NusaShell binary that does not implement this protocol.

If exclusive acquisition fails, preflight returns `STORAGE_LEASE_BUSY` and does not describe the target as offline. If filesystem support cannot be established, it returns `STORAGE_LEASE_UNSUPPORTED` and does not continue. An incomplete marker is reported as `MIGRATION_INCOMPLETE`; the source migrator owns any further validation or recovery behavior.

### 7. Filesystem support and fail-closed errors

The lease is supported only when the platform adapter and filesystem provide reliable cross-process shared/exclusive file locking. The initial allowlist is local NTFS on Windows; local ext4, xfs, btrfs, f2fs on Linux; and local APFS or HFS+ on macOS. Add another filesystem only after cross-process contention has been verified on that platform. f2fs was verified on Android 11 `/data` (ASUS ROG Phone 2, cross-process contention through the lease tests). Android mounts it with `fsync_mode=nobarrier`, so a power loss can drop writes the device cache had not flushed; this is accepted because it is the filesystem Android gives app data. NFS/NFSv4, SMB/CIFS/network shares, FAT/exFAT, **tmpfs**, FUSE/unknown filesystems, ReFS until separately verified, and builds whose lock adapter is a no-op are rejected. `tmpfs` is rejected even if its locks work: its RAM-backed contents, including user storage and migration markers, disappear at reboot, so it cannot satisfy NusaShell's durable-storage and interrupted-migration recovery contract. A successful `open` alone is not proof of locking support. An OS lock call failure or unknown filesystem type fails closed; no panic and no storage access.

Stable stderr error identifiers and messages:

- `STORAGE_LEASE_BUSY`: `nusashell: STORAGE_LEASE_BUSY: storage "<canonical-path>" is in use by <verified active holder list>; stop the listed NusaShell server/command normally and retry. Do not delete the lock sidecar.` Holder entries show PID, process start time, command, version, and role; holder liveness is established by the OS lock on that holder file, not PID alone. If no verifiable NusaShell holder exists: say an unknown/old NusaShell process or external writer may hold the lock; stop all users of the storage and retry.
- `STORAGE_LEASE_UNSUPPORTED`: `nusashell: STORAGE_LEASE_UNSUPPORTED: storage "<canonical-path>" is on <filesystem>, which does not meet NusaShell's durable-storage and certified cross-process locking requirements. Move storage to a persistent local filesystem supported for storage leases; no storage was opened.`
- `STORAGE_LEASE_PATH`: sidecar/holder path is inaccessible, a symlink, non-regular, or cannot be canonicalized. Explain the path/operation and stop without opening storage.
- `MIGRATION_INCOMPLETE`: `storage opening refused because migration marker <id> remains; this command did not open storage. The migrator that created it must complete or recover it through its validated lifecycle. Do not remove the marker manually.`
- `MIGRATION_MARKER_CORRUPT`: marker cannot be parsed/validated; server remains stopped. Only the originating migrator's validated recovery lifecycle may handle the target. Do not edit or remove the marker manually.

Use the existing CLI exit convention: `0` success, `1` operational/storage/lease failure, `2` usage/configuration error. The stable stderr identifier distinguishes busy, unsupported, incomplete, and corrupt states. Do not map OS lock errors to panic or silently continue without a lease.

To clear a genuinely active holder, stop the owning service/process through its normal service manager or close its CLI command, wait for it to exit, then retry; the OS releases its handle. Do not kill a PID merely because a stale file lists it, do not delete the main sidecar, and do not tell the owner to remove an active lock file. Once exclusive lock is held, unlocked stale holder records can be removed automatically. If the main lock is still busy but holder records are absent/unverifiable, report an unknown writer and fail closed.

### 8. Scope boundary and guarantees

The lease covers NusaShell processes that have adopted the shared protocol and point at the same canonical storage identity. It cannot detect:

- an older NusaShell binary that opens storage without acquiring the lease;
- third-party programs, direct SQLite clients, backup/restore tools, or external writers that ignore the sidecar;
- another host using a filesystem whose lock semantics are not certified.

These are limitations, not cases to infer from PID lists or a port probe. BL-34 must require the lock-aware NusaShell build for a reliable live-target refusal and must re-acquire the exclusive lease for the actual write even after a successful read-only preflight.

This contract is local process coordination only. It adds no HTTP, WebSocket, MCP, or browser-visible surface; no endpoint is proposed and `docs/api/openapi.yaml` / `docs/api/contract.md` do not change.

## Acceptance criteria for implementation

1. On a certified filesystem, with no holder and no marker, startup succeeds without waiting; new behavior appears only for lease conflict, an incomplete marker, or an unsupported filesystem/path.
2. A lock-aware server holds shared lease before `LoadBoot`; shutdown releases it after every storage handle closes.
3. Every storage-opening CLI path holds shared lease for its full access interval; a validated migration lifecycle holds exclusive lease.
4. Main sidecar name/path resolves consistently for relative/absolute, dot segments, Windows drive-letter/case variants, existing symlink/junction aliases, and paths containing spaces; the file is never unlinked.
5. Competing shared holders prevent exclusive acquisition and the error names verified holders; process death releases OS locks without PID-based stale-lock guessing.
6. Read-only preflight never creates target data/marker/receipt and reports “offline” only while it owns the exclusive lease; the actual migration lifecycle rechecks.
7. Server refuses before `LoadBoot` when an incomplete marker exists, including after the migrator process crashed and OS locks were released.
8. A marker is never cleared by a general storage open or force path; only a validated migrator lifecycle may close it.
9. Unsupported/no-op lock adapters and NFS, SMB/CIFS, FAT/exFAT, tmpfs, and unknown filesystems fail with a readable error, not a panic or false success.
10. A legacy binary or external writer is documented as undetected; no port is probed.

## Non-goals

- A distributed lock across machines or an exactly-once guarantee for processes that ignore the lease.
- Changing per-conversation lock behavior or introducing a new API endpoint.
- Deciding BL-34 data mappings, source-specific receipts, source fingerprints, ledger/checkpoint, resume, or quarantine semantics beyond the generic marker/lease boundary.

## References

- `docs/persistence.md` — current per-conversation lock is best-effort and documents the NFS limitation.
- `cmd/nusashell/serve.go` — current server boot order.
- `infrastructure/delivery/cli/admin/admin.go` — `LoadBoot` opens the secret store.
- `infrastructure/repository/conversation/lock_unix.go` and `lock_windows.go` — existing platform lock primitives; they are per-conversation, not storage-wide.
