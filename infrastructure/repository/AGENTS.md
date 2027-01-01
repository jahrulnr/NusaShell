# AGENTS.md — infrastructure/repository

Repositories implement the ports in `infrastructure/domain/repository`.
They own storage records, serialization, hydration, query projections,
atomic writes, and recovery from partial writes. They do not decide what a
valid conversation or provider means; use domain constructors and methods
for that.

Storage I/O is centralized here, including workspace-scoped file access,
conversation-owned spill output, config documents, the application
database, and directory metadata for workspace selection. These capabilities are injected
into their consumers; repository implementations may be swapped without
changing tool or use-case logic. Network transports and command execution are
not storage and remain outside this tree.

Storage comes in four shapes; pick the one the data's access pattern needs,
and say which in the package comment:

| Shape | Packages |
|---|---|
| Per-room directory (`meta.json` + segmented JSONL history) | `conversation/` |
| Application database (`nusashell.db`, opened by `store/`) | `auth/`, `automation/`, `approvalrule/`, `board/`, `browserhistory/`, `browserlogin/`, `channel/`, `chatindex/` (FTS5), `contact/`, `execsession/`, `fusion/`, `mcpserver/`, `memory/` (FTS5), `modelcall/`, `persona/`, `project/`, `sshtarget/`, `threadview/`, and `secret/` (its own SQLite, AES-GCM sealed) |
| One JSON document per record, written atomically | `agent/`, `provider/`, `boss/`, `pick/`, `config/` |
| Files and folders the record is | `upload/`, `mediadescription/`, `profile/` (user.md, soul.md), `skill/`, `plugin/`, `browserprofile/`, `binary/`, `runtime/`, `appicon/`, `log/` (rotating JSONL), `terminalhistory/` |

Package notes:

- `conversation/` stores metadata and JSONL history. `Compact` and
  `RewriteFrom` perform segment surgery while preserving the domain's
  message semantics. `rewriteCut` applies the shared editability rule
  (`entity.EditableMessage`) on storage tuples before hydration — the
  same rule `Message.Editable` delegates to. Extend it there rather
  than adding a repository-side variant. The stored turn outcome
  (terminal word, failure, interruption) is one triple written by
  `SaveOutcome`; a new outcome field goes into that triple. A stored
  `running` with no live turn hydrates as an interruption with cause
  `died` — reads synthesize the outcome. The boot-time death settle writes
  only the tool stamps (`interrupted — nusashell died before this tool
  finished`) into JSONL history so the tail becomes continuable; the
  outcome itself stays read-synthesized.
- `provider/` stores provider/model records, resolves key references for live
  loads, and offers raw-ref inspection for management. Keep key material out
  of read projections.
- `agent/`, `mcpserver/`, `browserlogin/`: literal secret values move into
  the secret store and the record keeps the reference.
- `store/` opens the application database and applies the embedded SQL
  migrations in the repository-root `migration/` directory. A schema change
  is a new `migration/NNNN_description.sql` with the next number; never edit
  a file that has shipped.
- `migration/` (here) is the NusaMation importer's storage side — source
  readers (`nusamation/`), target writers (`target/`), and run control —
  not the SQL schema.
- `storagelease/` coordinates whole-storage access across NusaShell
  processes; the OS lock is the authority.
- `secret/` and `log/` are storage implementations, not policy owners.
- `filetree/` reads and writes host files for the Files pane's actions
  (list metadata, create, rename, copy, move, trash, delete, streamed
  and text bodies); `hostcredentials/` reads agent CLI sign-in material.
- `workspace/` owns workspace-scoped file access and path confinement.

Boundary validation may protect a filesystem path or storage format (for
example, rechecking an ID before joining a path). Do not turn that check
into a competing business rule. When a persisted field changes, update
record encoding/decoding and the affected application input/projection.

Keep an operation's read/transform/write path together unless a step is
reused or has an independent storage contract. File length is not a reason
to split a one-use operation into pass-through helpers.
