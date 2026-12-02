# Move your NusaMation data to NusaShell

This tutorial imports an existing NusaMation installation into NusaShell: agents, projects, conversations with their messages, uploads, automations, approval rules, channel history, and saved browser logins. Run the import once, into an empty NusaShell storage directory. NusaShell never merges imported data into data it already has.

The import only reads NusaMation's data directory and never changes it, so the original stays in place as your fallback. The full flag list and exit codes are in the [CLI guide](../cli-guide.md#migrating-from-nusamation).

Some things do not come over. WhatsApp's message history always comes over, but the linked device itself is left alone by default: pair it again after the import. On Windows you can copy the device store instead (see *Keep the WhatsApp device paired* below). Sessions, live browser profiles, pending approvals, and generated caches are excluded by design, so log in and approve again when asked.

If you are installing NusaShell on this machine right now, the installer can run this import for you. See [Install and open NusaShell](first-run.md#if-you-used-nusamation).

## Before you start

1. **Update NusaMation to 0.3.1 or newer first.** The import accepts only the database schema that release writes (`user_version` 14). NusaMation upgrades its own database when it starts, so install the update, start NusaMation once, then continue here. An older database is refused with `SOURCE_SCHEMA_UNSUPPORTED`, and the message names both versions.
2. **Stop NusaMation after its agents go idle.** The import reads what NusaMation has saved, so a turn that is still running would come over half-finished. While NusaMation runs, `nusamation.db-wal` and `nusamation.db-shm` sit next to its database, and the import refuses that state (`SOURCE_SNAPSHOT_NOT_CLEAN`).
3. **Stop NusaShell.** The import takes an exclusive lock on the storage directory. A running server holds a shared lock, so the import fails with `STORAGE_LEASE_BUSY` until you stop it. For the installed service, run `nusashell serve stop`. If you run NusaShell in a terminal, press Ctrl+C there.
4. **Find both directories.**
   - NusaMation's data directory is `~/.nusamation` by default, or the path in `$NUSAMATION_DATA_DIR`. It holds `nusamation.db`, `secret.key`, `workspace/`, `uploads/`, `browser-recordings/`, and `whatsapp.db`.
   - NusaShell's storage directory is the `storage.dir` in your config file. Run `nusashell config path` to see the file. An installed binary uses `~/.local/share/nusashell` by default. The directory must be empty or not exist yet.
5. **Import from wherever the data directory really is.** Since NusaMation 0.3.x, each upload path is stored relative to the data directory, so a copy or a moved directory imports fine. A database written by an older NusaMation keeps the absolute path of every upload it recorded at the time; those still point inside the original data directory. If any of them points outside the directory you pass to `--from`, the import stops with `SOURCE_PATH_ESCAPE` and tells you to import from the original directory. That is a refusal, not a partial import: nothing is written. Import from the original directory in that case, and keep a separate backup if you want one.

Pass both paths as absolute paths, quoted, with `$HOME` in place of `~`, because `~` is not expanded inside quotes. On Windows PowerShell, use `$env:USERPROFILE` in place of `$HOME`, and take the storage directory from the `storage.dir` setting in the config file. Projects whose folders were recorded with paths from another operating system cannot be represented on Windows: they are reported as unsupported items and the rest of the import continues, so check the projects surface in the dry run. Keep the NusaMation directory until you have checked the result.

## 1. Dry run

Start with a dry run. It reads both sides, checks them, and reports what each surface would import. It writes nothing and does not create the storage directory.

```sh
nusashell migrate nusamation --from "$HOME/.nusamation" --into "$HOME/.local/share/nusashell" --dry-run
```

The summary looks like this. It is shortened, and its numbers come from a small test database:

```text
NusaMation migration
Mode: dry-run
Source: /home/me/.nusamation
Target: /home/me/.local/share/nusashell
Source schema: 14
Source fingerprint: sha256:…

Surface          Source  Import  Skip  Unsupported  Failed  Blocked
agents                1       1     0           0       0        0
projects              2       2     0           0       0        0
conversations         2       2     0           0       0        0
labels                2       2     0           0       0        0
messages              3       3     0           0       0        0
…

Result: ready
Receipt: not written (dry-run)
```

`Result: ready` (exit 0) means no item is blocked. `Result: partial` (exit 3) means at least one item would be skipped or cannot be represented, and the surface lines name the issue codes. Refusals (exit 1 or 2) stop the run before anything is written. The import summary can also list notes such as `FIELD_NOT_PORTABLE`. Those mean a field has no NusaShell equivalent and is skipped.

## 2. Import

When the dry run looks right, run the same command without `--dry-run`:

```sh
nusashell migrate nusamation --from "$HOME/.nusamation" --into "$HOME/.local/share/nusashell"
```

The import writes each surface, then a receipt. It ends with `Result: complete` (exit 0), or with `Result: partial` (exit 3) when some items were recorded as unsupported or failed. The receipt lists them.

The receipt and its control files live in `<storage>/migrations/nusamation/`. Keep them. Verify and any resumed run read them, so never edit or delete them by hand.

If the run is interrupted, by Ctrl+C, a crash, or a power cut, run the same command again. NusaShell resumes the unfinished objects with the same IDs.

## Optional: keep the WhatsApp device paired (Windows)

By default the import leaves `whatsapp.db` alone and NusaShell asks for a QR code. On Windows you can copy the store
instead, so NusaShell connects as the same linked device:

```powershell
nusashell migrate nusamation --from "$env:USERPROFILE\.nusamation" --into "C:\Users\me\AppData\Local\nusashell" --only whatsapp-device
```

Requirements and expectations:

- NusaMation must be stopped, and `whatsapp.db-wal` / `whatsapp.db-shm` must not exist next to the store; otherwise the
  import refuses with `WHATSAPP_SNAPSHOT_REQUIRED`.
- The store must contain a paired device. A store with no paired row is reported as `WHATSAPP_DEVICE_UNPAIRED` and
  nothing is copied.
- Do not run NusaMation and NusaShell with the same device at the same time: WhatsApp sees two clients with one identity
  and disconnects one of them.
- This transfer is new and not yet proven end to end. If WhatsApp rejects the copied device, open Settings → Channels
  and pair it again — the import is not rerun.

## 3. Verify

```sh
nusashell migrate nusamation --from "$HOME/.nusamation" --into "$HOME/.local/share/nusashell" --verify
```

Verify compares the storage with the receipt, the ID map, and the ledger. It is read-only and never repairs anything. If you passed `--only` to the import, pass the same list here. A good result ends with `Result: verified complete`, or `Result: verified partial` after a partial import, and exit 0.

## 4. Start NusaShell and check it

Start NusaShell again with `nusashell serve start` for the installed service, or run `nusashell` in a terminal. Then open <http://127.0.0.1:10994> and check the following:

- **Projects and conversations:** projects keep their folders, and conversations keep their labels and transcripts. A room that had no label in NusaMation gets a generated one, `room-` followed by six characters, and the import records that as a `FIELD_NOT_PORTABLE` note.
- **Agents:** the records come over, but the agent CLI must still be installed and signed in for the user who runs NusaShell.
- **Automations:** they keep their schedules, and their next run is recalculated. The import runs nothing. Once NusaShell is running, the schedules run as usual.
- **Channels:** pair WhatsApp again in Settings → Channels. The imported WhatsApp message history is already searchable. Telegram credentials are re-sealed in NusaShell's secret store, and no secret is printed.
- **Browser:** saved logins come over with their passwords re-sealed. Live sessions do not, so a site may ask you to sign in again.
- **Recordings:** imported recordings keep their original timestamps, so the normal seven-day recording retention can remove old ones at the next start.

Running the same import again after a complete run changes nothing. It reports `Result: idempotent no-op`.

## When the command refuses

| Error | Cause | Fix |
|---|---|---|
| `MIGRATION_USAGE` | A path is not absolute, `--dry-run` and `--verify` were both given, or a flag is unknown. | Pass absolute paths, such as `"$HOME/.nusamation"`. Use one mode per run. |
| `SOURCE_SNAPSHOT_NOT_CLEAN` | `nusamation.db-wal` or `nusamation.db-shm` exists next to the database. | Stop NusaMation, then run again. |
| `SOURCE_SCHEMA_UNSUPPORTED` | The database schema version is outside 1–14. | Use a NusaMation database in that range. |
| `SOURCE_SECRET_UNREADABLE` | The key file is missing, or it cannot open the stored values. | Keep `secret.key` in the directory you import from. |
| `SOURCE_PATH_ESCAPE` | Upload paths point outside `--from`, usually after a copy or a move. | Import from the original directory. |
| `STORAGE_LEASE_BUSY` | A running server or another storage command holds the storage directory. | Stop NusaShell as in step 2, then run again. |
| `TARGET_NOT_EMPTY` | The storage directory has data but no migration receipt. | Choose a new, empty directory for `--into`. |
| `SOURCE_FINGERPRINT_MISMATCH` | NusaMation's database changed after the import. Changed sources are never merged. | To import the current data, use a new, empty storage directory. |
| `MIGRATION_SELECTION_CONFLICT` | `--verify` used a different `--only` list than the import. | Pass the same `--only` list, or none for both. |
| `VERIFY_FAILED` | The storage no longer matches its receipt. | Keep both directories and report the run with its output. |

Next: [connect a model](connect-a-model.md) or [use an ACP agent](use-an-agent.md).
