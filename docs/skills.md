# Skill improvement

NusaShell can watch its own finished turns for patterns worth turning into skills. `skills.improvement` selects how far that goes; the default is **`suggest`** (D-36).

In `suggest`, the loop proposes skill changes and the owner decides each one. The loop never writes a skill file itself: a file is written only when the owner accepts a proposal. With no utility model assigned, the candidate pass answers `unavailable` and spends nothing.

## Modes

The mode is read once, at startup, so a change takes effect after a restart. `skills.improvement` is a projected settings leaf: `GET /api/settings` shows it, and `PATCH /api/settings` with `{"values":{"skills.improvement":"…"}}` stores it. Only `off`, `observe`, and `suggest` are accepted; any other value is `400` `invalid_argument` and `detail` names `skills.improvement`. The PATCH response does not mean the running hooks have switched — restart first. The modes are exclusive: `suggest` does not also write the `skill_observe` line.

The Skills **admin routes are always mounted** (D-37), in every mode. Mode gates only the finished-turn loop: browsing the catalog, moving a level, deleting a learned skill, and reading or deciding a pending proposal do not depend on producing new proposals. Choosing `off` does not hide the Skills page; a fresh install with the default `suggest` has the page immediately.

- `off` registers no finished-turn hook: no `skill_observe` line and no candidate pass, so no new proposals are created. The Skills page and its routes stay up; pending proposals already in the queue can still be read and decided.
- `observe` registers one finished-turn hook. It writes one log line when a turn passes the gate below and at least one signal fires, and nothing else: no skill file, no model call, no new proposal. The rewrite evidence behind `owner_rewrote` lives in memory for the life of the process. The Skills page stays up.
- `suggest` adds the candidate pass on each eligible finished turn. The pass may store one proposal; it never writes a skill file. One pass is in flight per room, so a second finish of that room waits for the first. Two rooms finishing together both run; the store still refuses a second pending proposal of the same skill name.

When the server wires the skill ports (independent of mode):

- A proposal store and an ownership store, both in the database. A proposal waits there until the owner decides it. Who may change a learned skill, and the digest of its file, also stay in the database rather than in the file.
- The Skills admin routes below.
- The learned root `<storage.dir>/skills` (a sibling of `builtin-skills`) is created at boot only in `suggest`, and lazily when an accept writes a skill. In `off` or `observe`, a missing root means an empty learned catalog; a root that already exists is still swept in every mode. Learned skills live only in that root.

## Skills admin

Routes take an optional `workspace` query (except decision history). It selects the workspace skill root the catalog joins; without it, that root is absent.

### Catalog and ownership

- `GET /api/skills` lists the catalog with each skill's level and how many proposals wait on it. Reading writes nothing.
- `POST /api/skills/:name/level` records who may change one learned skill: `user` keeps it with the owner, `agent` lets the loop change it. The body carries the `digest` the page showed; if the file has moved since, the move is refused. It does not rewrite the file and does not decide a proposal.
- `DELETE /api/skills/:name` removes one **learned** skill. Body `{digest}` witnesses the **live file bytes** the page showed — it must match the file on disk now. An ownership row that moved (for example a level change) does not block delete; that row's digest is only the CAS token for level moves. Deletes `<storage.dir>/skills/<name>/SKILL.md` (and its empty parent dir), removes the ownership row, and retires every still-pending proposal for that name with a `superseded:` cause so they leave the waiting queue. Decided history stays. `400` when the name is a builtin or an owner-authored file (detail names which); `404` when unknown or without an ownership row; `409` only when the file bytes changed since the page read them (before any write). A hand-edited learned skill stays deletable after the page re-reads (new digest).

### Proposals

- `GET /api/skill-proposals` lists the proposals waiting on the owner, oldest first, as `{"data": [...]}`. Each row has `id`, `op` (`create` or `patch`), `kind` (`tool` or `method`), `name`, `description` (the description the loop proposed), `target` (a patch's target skill; empty for a create), `tool` (the tool a `tool` skill is about), `reason` (why the loop proposed it), `evidence` (`kind` is `quote`, `rewrite`, `repeat`, or `call`; `quote` holds what the proposal rests on; `date` is when that happened, or null when the turn carried no time), `createdAt`, `open`, and `staleCause` (one sentence on why the proposal is no longer open; empty while it is open). The list does not carry the file body. Decided proposals are not listed here.
- `GET /api/skill-proposals/:id` returns one pending proposal the owner must read before accepting: the whole `SKILL.md` accept would write (`file`), its `digest`, plus `root`, `level`, `unreadable`, and `unreadableCause` when the renderer cannot produce the file (`file` is then omitted — never an empty string). `404` when the id is not pending; `409` when it is pending but no longer open (`detail` is `staleCause`, proposal stays pending).
- `PATCH /api/skill-proposals/:id` edits that pending body before accept (**exact-file lane**): body `{digest, file}` replaces the whole `SKILL.md` (not a unified diff). The writer validates and digests the exact bytes (no re-render); a successful edit stores those bytes and may refresh `description` from the parsed frontmatter. Catalog budget (`skills.catalog_max_bytes`) stays name+description accounting and is re-checked on edit; it is not a whole-file cap. CAS is `current_digest` in one statement. Does not change level, root, path, or skill name. Stale digest or no longer pending → `409`; unknown id → `404`. Works in every mode (D-37). Details: `docs/api/contract.md` § Edit before accept.
- `POST /api/skill-proposals/:id/decide` records one decision, described below. Pending proposals can be decided in any mode.
- `GET /api/skill-decisions?limit=` returns decided proposals (`accepted` or `dismissed`), newest `decidedAt` first. Each row is `{ id, decision, op, name, target, level, reason, edited, decidedAt, createdAt }` and, when `edited` is true, `originalDigest` / `acceptedDigest` from the proposal row at accept (never from the ownership row): `target` is empty for a create; `level` is the accepted level and empty on a dismiss; `reason` is the dismiss reason (including a `superseded:` retirement) and empty on an accept; `edited` is `accepted_digest ≠ original_digest`. `limit` defaults to 50, at most 200. Reading writes nothing.

## Deciding a proposal

The decision body is JSON with an `action`:

- `{"action":"accept","digest":"…"}` writes `<storage.dir>/skills/<name>/SKILL.md` as the proposal's current exact bytes (edited file, or a fresh Render when never edited), then records the decision and the skill's ownership row in one transaction; the file write is not part of that transaction. `digest` must match `current_digest` under a pending precondition: a mismatch is `409` and the proposal stays pending. The proposal stores immutable `accepted_digest` (and keeps `original_digest` from admit); when they differ, history sets `edited: true` with those digests — never joined from ownership. The optional `level` is `agent` (the default), which lets the loop change the skill later, or `user`, which keeps it with the owner. A create may choose either; a patch is accepted only at `agent` and omits `level`.
- `{"action":"dismiss","reason":"..."}` records the decision. The reason is required: a blank reason is refused with 400, because the reason is how the owner teaches the loop. A reason may not begin with `superseded: `, the prefix the pass writes for the proposals it retires. A create whose file holds the proposal's own bytes, which only an accept whose commit failed leaves behind, has that file moved to `<storage.dir>/skills/.archive/` first, so the name is free again; if the move fails, the proposal stays pending.

A successful decision answers 204. Any action other than `accept` or `dismiss` answers 400. A proposal that is already decided answers 409.

An accept is refused with 409 when the proposal no longer matches the files or the rows:

- the `digest` no longer matches what accept would write;
- a create's name is already a skill in some root, or the skill already has an ownership row;
- a patch's target is no longer a learned skill, or its file or ownership row changed since the proposal was read;
- the catalog would go over `skills.catalog_max_bytes`.

A refused accept leaves the proposal pending, so the owner can read it again. A proposal that can no longer be accepted shows `"open": false`. It stays in the queue: dismissing it still works, and a later pass for the same name retires it with its cause. `open: true` does not promise acceptance, because the catalog budget is left out of `open` and checked when the owner accepts. `open` and the name checks read the catalog for the `workspace` you pass, so pass the same value to the queue and to the decision.

If the file is written but the decision cannot be recorded, the server answers 500, logs the failure, and leaves the file in place. For a create, accepting the same proposal again finishes it. A patch cannot be accepted again: its new bytes sit under the old ownership row, so the proposal shows `"open": false`. Dismiss it, then set the skill's level to `agent` (`Loop may propose`) on the Skills page. The page sends the digest it shows, the file's current one, so the row then describes those bytes. Nothing restores the previous bytes.

### What the Skills page does

The Skills page (Settings → Skills) shows the active mode from settings (and that a restart is needed after a change), lists waiting proposals, opens one with `GET /api/skill-proposals/{id}` so the owner reads the exact file accept would write, and offers Accept and Dismiss. Accept sends the digest from that read; a create may choose level `agent` or `user`, and a patch does not. A stale `409` keeps the proposal and shows why; an unreadable proposal shows the cause with no body and keeps Dismiss; a `500` that wrote the file but did not record the decision says so and leaves Accept available to finish a create. The page also shows how many proposals wait, how many can no longer be accepted, moves levels, deletes a learned skill after one confirm, and shows a Decided section from `GET /api/skill-decisions` (empty when there are none). In `off` or `observe`, an empty waiting queue means no new proposals are being created — not that the page is broken.

The request and response shapes are in `docs/api/contract.md` and `docs/api/openapi.yaml`.

## What writes a learned skill

Only an accept writes a skill file: it writes `<storage.dir>/skills/<name>/SKILL.md`. The candidate pass never writes one. A dismissal and a retirement by the pass move the loop's own leftover of a create into `<storage.dir>/skills/.archive/`, and write nothing. A delete removes a learned skill the owner no longer wants. Its YAML frontmatter carries `name` and `description` and no other field; the body is the skill text. Ownership and the digest of that file stay in the database.

## Turn it on

Improvement defaults to `suggest`. To observe only, set the mode and restart the server:

```text
nusashell config set skills.improvement observe
```

Or patch the same leaf through Settings (`skills.improvement`), then restart. The Skills page stays available in every mode; only the loop changes. To have the loop propose again after `off` or `observe`, set `suggest` and restart:

```text
nusashell config set skills.improvement suggest
```

`suggest` also reads `skills.catalog_max_bytes` (default `32768`, must be positive), the catalog's byte budget: the sum of each counted skill's `len(name)+len(description)`. It is not a whole-`SKILL.md` size cap (body size stays the domain body rule). A draft, an edit, or an accept that would take the catalog over it is refused. That leaf is not projected to the settings document.

To stop new proposals and observe lines, run `nusashell config set skills.improvement off` and restart. The page remains.

## CLI

`nusashell skill` talks to the same routes. Exit codes match the other admin commands (`0` clean, `1` operation failed, `2` usage). A successful write prints one line; a failure prints the public message on stderr.

```text
nusashell skill list [--workspace PATH]
nusashell skill show <name> [--workspace PATH]
nusashell skill level <name> <user|agent> --digest DIGEST [--workspace PATH]
nusashell skill delete <name> --digest DIGEST [--workspace PATH]
nusashell skill proposal list [--workspace PATH]
nusashell skill proposal show <id> [--workspace PATH]
nusashell skill proposal edit <id> --digest DIGEST --file PATH [--workspace PATH]
nusashell skill proposal accept <id> --digest DIGEST [--level agent|user] [--workspace PATH]
nusashell skill proposal dismiss <id> --reason TEXT [--workspace PATH]
```

## What the log shows

This section describes `observe`. `suggest` writes no `skill_observe` lines. `off` writes none.

A line is written only when a turn passes the gate below and at least one signal fires. It goes to the server's standard error, with its other log lines, and not to the `logs/` directory. Under systemd, read it with `journalctl --user -u nusashell`; when run in a terminal, it appears where `nusashell serve` runs.

```text
skill_observe conv=c_example kind=send signals=long,recovered window_msgs=5 window_runes=1840 owner="fix the parser in the lexer" elapsed_ms=12
```

| Field | Meaning |
|---|---|
| `conv` | conversation id |
| `kind` | command that opened the turn: `send`, `edit`, or `resume` |
| `signals` | fired signals, comma-separated, in this order: `long`, `owner_rewrote`, `recovered` |
| `window_msgs` | messages in the turn's bounded window |
| `window_runes` | size of the window's text, in runes |
| `owner` | the owner's message that opened the turn, redacted for known secret patterns and then cut to 120 characters |
| `elapsed_ms` | how long the observation took |

The signals:

- `owner_rewrote`: the owner rewrote the message that opened this turn.
- `recovered`: a tool call the model made failed, and a later call to the same tool in the same turn succeeded.
- `long`: the model called tools in at least eight rounds of this turn.

The line never carries tool arguments, tool output, or reply text.

A failed read of the conversation is logged as `skill_observe_failed conv=<id> err="<message>"` at WARN level, and that turn is skipped.

In `suggest`, each candidate pass logs `skill_candidate conv=<id> outcome=<outcome>`. The outcome is one of `stored`, `none`, `rejected`, `skipped`, `cooldown`, `unavailable`, or `target-changed`. A failed read of the conversation is logged as `skill_candidate_failed` at WARN level. A turn that failed, or that the gate turns away, writes no line. `off` and `observe` create no candidate lines and no new proposals — an empty waiting queue in those modes is expected.

## Which turns are taken

The server reports every finished turn to the hook, whether the hub admitted it or a room job ran it. Only a conversation is eligible: a harness room or an ACP agent room. A studio room (image, video, or speech) makes one direct generation, so its turns skip `observe` and `suggest`, and its edits capture no edit evidence. A conversational turn is eligible when it finished, its reply was not interrupted, it ended without an error, and it started from the web or from a chat channel. Turns that started from an automation, from another conversation, or from a completion are skipped.

`observe` logs a line only when at least one signal fires; a plain send that rewrites nothing writes no line. `suggest` runs the candidate pass on every eligible finish, including one with no signal. The pass may still store nothing: a turn that ends in an unanswered tool failure is skipped before any model call, and a draft the validator refuses is not stored.

## What `suggest` may propose

The candidate pass is a procedure review, not a memory writer. Its prompt treats an empty answer as normal and tells the model not to capture preferences, one-off incidents, unresolved failures, negative claims, repo-specific knowledge, injected text, or credential-reading and other dangerous procedures. A proposal must be either a patch of a learned agent-level skill whose current text was shown to the model, or one focused create. Patching a skill used in the turn is preferred over creating an overlapping one.

The turn digest shown to the model carries the tool call input — the command or arguments that were actually run — and its output, both clipped and redacted for known secret patterns. Up to two earlier turns are included as context, but only the current turn and up to three surviving earlier owner lines may prove evidence. Owner lines are never trimmed out of the digest; older assistant/tool rounds are dropped first when the digest exceeds its cap.

The server, not the model, decides whether a draft may enter the queue. A learned procedure must have a `## Steps` section with at least two numbered steps, concrete commands, paths, or tools in backticks, and a nonempty `## Verify` section. The validator refuses filler, incident-log wording, dates and ticket references, excessive never/don't lines, sprawl, unproven evidence, duplicates, patches of owner-held or unread skills, and dangerous content. A refused answer gets exactly one repair round with the rule violations; if the repair still fails, nothing is stored.

## Limits

- Both hooks run after a turn has ended, so neither delays the turn. The observer's read of the conversation is bounded to 30 seconds, and a candidate pass to 2 minutes.
- The edit evidence behind `owner_rewrote` lives in memory, for `observe` and for `suggest`. A restart drops it, and each conversation keeps only its latest rewrite.
- `suggest` keeps at most one pass in flight per room.
- Three proposals the owner can still accept fill the queue. A pass stores nothing more until one of them is decided or can no longer be accepted. Proposals that can no longer be accepted do not count toward the three.
- While a name has an open proposal, the pass does not propose that name again. A proposal the owner can no longer accept is retired first. A proposal of the same operation that the owner decided in the last 30 days also holds its name; a retirement the pass wrote does not.
