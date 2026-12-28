# Skill improvement

NusaShell watches its own finished turns for procedures worth keeping as skills. `skills.improvement` selects how far that goes; the default is **`suggest`** (D-36).

In `suggest`, the loop **learns on its own**: when a turn shows a method that worked or that the owner stated, the candidate pass writes a new learned skill or patches one it learned before, at once and without review. The owner reverts a change that is wrong. A revert is the owner's refusal: the loop does not apply that change again for 30 days, and it reads the revert back as a refusal. With no utility model assigned, the candidate pass answers `unavailable` and spends nothing.

Skills are procedures or manuals, and memories are facts. A skill holds the method or reference for one class of task, which every later thread finds in its catalog; a preference, a rule with no method attached, or a fact about one person or project is a memory, and the pass never writes one as a skill.

## Modes

The finished-turn hooks read the mode from live settings, so a change applies on the next finished turn without a restart. `skills.improvement` is a projected settings leaf: `GET /api/settings` shows it, and `PATCH /api/settings` with `{"values":{"skills.improvement":"…"}}` stores it. Only `off`, `observe`, and `suggest` are accepted; any other value is `400` `invalid_argument` and `detail` names `skills.improvement`. The modes are exclusive: `suggest` does not also write the `skill_observe` line.

The Skills **admin routes are always mounted** (D-37), in every mode. Mode gates only the finished-turn loop: browsing the catalog, moving a level, deleting a learned skill, and reading or reverting an applied change do not depend on it.

- `off` leaves the finished-turn gates closed: no `skill_observe` line and no candidate pass, so nothing new is learned. The Skills page and its routes stay up; applied changes can still be read and reverted.
- `observe` writes one log line when a turn passes the gate below and at least one signal fires, and nothing else: no skill file and no model call. The rewrite evidence behind `owner_rewrote` lives in memory for the life of the process.
- `suggest` adds the candidate pass on each eligible finished turn. The pass may apply one change. One pass is in flight per room, so a second finish of that room waits for the first. Two rooms finishing together both run; the store refuses a second pending change of the same skill name.

When the server wires the skill ports (independent of mode):

- A change store and an ownership store, both in the database. Who may change a learned skill, and the digest of its file, stay in the database rather than in the file.
- The Skills admin routes below.
- The learned root `<storage.dir>/skills` (a sibling of `builtin-skills`) is created at boot only in `suggest`, and lazily when an apply writes a skill. In `off` or `observe`, a missing root means an empty learned catalog; a root that already exists is still swept in every mode. Learned skills live only in that root.

NusaShell installs built-in skills under `<storage.dir>/builtin-skills` at
startup. `ai-provider-integration` teaches agents to integrate a provider
API or an ACP agent into the application they are building.

In **Settings → Skills**, search for and open `media-generation` for six creative
playbooks (photography, product and marketing visuals, photo editing,
illustration and diagrams, video, and music) and a guide to NusaShell's media
tools. In a thread, try: “Use `media-generation` to write a prompt for a website
hero from my packshot. Leave room for a headline; don't render yet.” A
prompt-only request does not run media tools. The music playbook writes
prompts for compatible generators; NusaShell does not generate music natively.

## Skills admin

Routes take an optional `workspace` query. It selects the workspace skill root the catalog joins; without it, that root is absent.

### Catalog and ownership

- `GET /api/skills` lists the catalog with each skill's level. Opening the list first forgets every learned skill whose file is gone from `<storage.dir>/skills`: its ownership row is removed and any change still pending for that name is retired with a `superseded:` cause. A file that is present but cannot be read as a skill keeps its row and is named in `diagnostics`. No skill file is written.
- `POST /api/skills/:name/level` records who may change one learned skill: `user` keeps it with the owner — the loop no longer patches it — and `agent` lets the loop change it. The body carries the `digest` the page showed; if the file has moved since, the move is refused. It does not rewrite the file.
- `DELETE /api/skills/:name` removes one **learned** skill. Body `{digest}` witnesses the **live file bytes** the page showed — it must match the file on disk now. Deletes `<storage.dir>/skills/<name>/SKILL.md` (and its empty parent dir), removes the ownership row, and retires any change still pending for that name with a `superseded:` cause. Applied history stays. `400` when the name is a builtin or an owner-authored file; `404` when unknown or without an ownership row; `409` only when the file bytes changed since the page read them.
- `DELETE /api/skills` resets the whole **learned** library. Every discoverable skill directory in `<storage.dir>/skills` — `.archive` included — and every stored proposal and nusashell ownership row, pending and decided alike, are removed as one roll-forward decision: the live root is renamed to a reserved hidden quarantine, the database deletes commit, and only then are the quarantined bytes removed permanently. Owner, builtin, plugin, and workspace roots are never touched, so a name another root holds simply becomes visible again. A wipe interrupted after the rename leaves the quarantine marker: ordinary library writes answer `409` until a retried reset or the next boot settles it, and `GET /api/skills`' `reset` summary keeps reporting what remains. The answer is `{removedSkills, removedProposals}`; a reset on an already-empty library removes nothing.

### Applied changes

- `GET /api/skill-changes?limit=` lists the changes the loop applied, standing or reverted, newest first, as `{"data": [...]}`. Each row has `id`, `op` (`create`, `patch`, `merge`, or `delete`), `kind`, `skill` (a create's name, a patch's or merge's survivor, a delete's target), `description`, `tool`, `reason` (why the loop applied it), `evidence` (`kind` is `quote`, `rewrite`, `repeat`, `call`, or `read` — the review pass's own full read, which is what a merge or delete rests on; `quote` holds what the change rests on; `date` is when that happened, or null), `status` (`applied` or `reverted`), `appliedAt`, `revertedAt` (null while it stands), `revertReason`, `revertable`, and `revertBlock` (why a revert would not go through now; empty when revertable). `limit` defaults to 50, at most 200.
- `GET /api/skill-changes/:id` returns one change with `file`, the whole `SKILL.md` it wrote (empty for a delete, which wrote none), and `previousFile`, the one a patch or merge survivor replaced (empty for a create or delete, and for a rewrite applied before earlier versions were kept). `404` when the id is not an applied change.
- `POST /api/skill-changes/:id/revert` with body `{"reason": "…"}` (the reason is optional) reverts one change, described below.

## Reverting a change

A create is moved to `<storage.dir>/skills/.archive/` and its ownership row removed. A patch or a merge's survivor has the exact bytes it replaced written back, a merge also restores every removed source byte-identical, and a delete recreates the skill from its recorded pre-image; ownership rows follow the restored files. The revert answers 204.

The skill must still be exactly the file the change wrote. A later change of the same skill, or the owner's own edit, moved it, and the revert answers 409 with the reason and writes nothing — a revert never drops work that came after it. Reverting the later change first puts the file back, so the earlier one is revertable again. A change that was already reverted, and a patch applied before earlier versions were kept, are refused the same way. If the file moved but the revert could not be recorded, the server answers 500, logs the failure, and leaves the file as it moved.

A revert holds the skill's name for the change's operation for 30 days: the pass does not apply that operation to the name again, however the model phrases it, and the revert — with its reason when one was given — rides the candidate prompt's refusal block. An applied change holds nothing, so the loop keeps patching the skills it learned.

### What the Skills page does

The Skills page (Settings → Skills) lists the catalog with levels, moves levels, and deletes a learned skill after one confirm. The page has four tabs — Browse, Changes the loop made, Skill review, and Settings — at `#/settings/skills/browse`, `/changes`, `/review`, and `/settings`; a bare `#/settings/skills` opens Browse. The Settings tab holds the mode and a danger action that resets the whole learned library: it stays disabled until the page's `reset` summary says a reset has something to remove, its confirm names the actual learned-skill and proposal counts and what survives (owner, builtin, plugin, and workspace roots — a shared name simply becomes visible again), and a successful wipe toasts the counts the server returned. Its Changes the loop made tab lists `GET /api/skill-changes`: each change with what it did, why, and when; opening one shows the file it wrote beside the file it replaced; Revert asks for an optional reason and sends it. A change that cannot be reverted shows `revertBlock` instead of the button.

The request and response shapes are in `docs/api/contract.md` and `docs/api/openapi.yaml`.

## What writes a learned skill

Only an apply by the candidate pass or the review pass's `skill_manage` writes a skill file: it writes `<storage.dir>/skills/<name>/SKILL.md` at agent level. A revert writes back the file a patch or merge survivor replaced and recreates what a merge or delete removed, or archives a create. A delete removes a learned skill the owner no longer wants — the owner's own delete on the Skills page, or the review pass's `delete` action on a learned agent-level skill whose quality failed a named ground. Its YAML frontmatter carries `name` and `description` and no other field; the body is the skill text. Ownership and the digest of that file stay in the database.

A change is stored as pending and applied in the same pass. One whose apply is refused — its target moved, its name taken, the learned skills over budget — is retired at once with the refusal as its cause. A draft the review pass's `skill_manage` refuses for the budget is a tool result the model reads; no row is stored. One a crash left pending is retired by the next pass before it asks the model anything; a create's own leftover file is archived. Neither holds a name.

## Turn it on

Improvement defaults to `suggest`. To observe only, set the mode:

```text
nusashell config set skills.improvement observe
```

Or patch the same leaf through Settings (`skills.improvement`). To have the loop learn again after `off` or `observe`, set `suggest`:

```text
nusashell config set skills.improvement suggest
```

`skill_manage` re-reads `skills.catalog_max_bytes` on every call (default `32768` when the leaf is absent; an explicit `0` means no budget). It is the learned-skill byte budget: the sum of each learned skill's `len(name)+len(description)`. The owner's own skills (global, workspace, builtin, plugin) are listed for the model's overlap judgment and the page, but they are never counted and never refused for it. It is not a whole-`SKILL.md` size cap (body size stays the domain body rule). A draft or an apply that would take the learned skills over it is refused. A patch, merge, or delete counts net of the learned skills it removes, so it can free room the loop then uses. A pass starts no model call that could only be refused: when the learned skills leave no room for a new one and the loop owns no learned skill at agent level, the candidate pass is skipped, and the review pass records an unavailable result with that reason and opens no room. One loop-owned learned skill keeps both passes running, because a patch of it can still pass. That leaf is not projected to the settings document.

A review pass may cite only the owner lines and model calls of the source room's window its brief showed; the review room's own catalog reads are never evidence — with one deliberate exception: `merge` and `delete` rest on a `read` citation naming a learned skill, proven against the pass's own read log (`read_skill` for SKILL.md plus a read of every manifest file) and the digest it recorded there. A merge or delete touches learned agent-level skills only, requires its `reason` to name a quality ground (same class as a live skill, a stale or falsified procedure, an unverifiable body, a genre-contract failure, or sprawl), and auto-applies in `suggest` like every other change — the Changes list reverts it.

`skill_validate` is the read-only half of that admission check, for a skill directory staged on disk — the skill builder's working copy. Given a path (absolute, or relative to the thread's workspace) it runs the catalog's own rules on what is there: the frontmatter keys, the name and description, the genre's body contract, the supporting-file layout under `references/`, `templates/`, `assets/`, and `scripts/`, the content scan, and overlap with the live catalog. Evidence is not checked — a staged directory carries no citations, and `skill_manage` proves them when the skill is submitted — and the tool writes nothing.

Each review pass runs in its own room, titled with the scope's label and the pass's time, so no pass carries an earlier pass's transcript as context. Review rooms are machinery, not threads: the conversation list never shows them. Open one from the Skills page's review row (`roomId` is the latest pass's room) or from Telemetry. Its evidence drops the oldest items one at a time under the 24 KB cap — ordinary calls and lines first, fusion handoffs after them, owner lines last — and an owner line is clipped at 4,000 runes — clipped text carries a `… [clipped: kept N of M runes]` marker, so a cut never reads as the whole. A pass's turn runs under the shared `conversation.max_turn_steps` cap like every other turn — there is no separate review step limit — while `skills.review.budget_percent` still sets how much of the model's window one pass may spend before it compacts. The pass's model is `skills.review.model` — `models.utility` while unset — and `skills.review.cadence` counts the tool calls between reviews (`0` turns the pass off); the Skill review card in Settings → Models sets both and shows which model it follows.

When the learned library has no room for a new skill, a triage pass makes some. It takes the place of the next due review, at most once in 24 hours, runs in its own review room on the review model, and merges learned skills that teach the same class of task; it aims to free a tenth of `skills.catalog_max_bytes`. The finished thread keeps its count, so its own review follows on its next finished turn. A merge touches only skills the loop wrote, and the Changes list reverts it. The Skills page lists the pass as **Skill library**.

Review rooms older than 24 hours from creation are automatically deleted at startup and during hourly sweeps. Busy rooms are skipped and retried. Review results and telemetry remain; a review row whose room was deleted has an empty `roomId`.

The brief attributes the window's work to its actors. An `## Actors` section lists one segment per contiguous run of model calls — a model change in the room starts a new segment — with the room, the model (or `agent <id> (model unknown to harness)` for an agent room), the capability bucket the leaderboard cache's verdict gives it (`frontier`, `mid`, `small`, or `unknown` — never guessed from a name), the fusion role (`lead`, `sidekick`, `worker`) when the room has one, and the span its calls cover; the room's own binding stands in when the window holds no telemetry rows. The evidence itself carries a `--- actor ---` header at each segment boundary. In a fusion lead's pass, the `sidekick`/`sidekick_wait` calls render as two labelled items — `handoff brief (lead)` and `settlement report (sidekick)` — clipped at 4,000 runes and dropped only after ordinary evidence under the cap; in a sidekick room's pass, an incoming brief line renders as `handoff brief (lead)` the same way. The tier directs what the reviewer learns from a segment — decisions from a frontier one, verified nuggets from a small one, the lead/sidekick role split from fusion ones (roles, never model names) — and never changes the evidence standard: the proof checks and content scan still decide every operation.

To stop learning and observe lines, run `nusashell config set skills.improvement off`. The page remains.

## CLI

`nusashell skill` talks to the same routes. Exit codes match the other admin commands (`0` clean, `1` operation failed, `2` usage). A successful write prints one line; a failure prints the public message on stderr.

```text
nusashell skill list [--workspace PATH]
nusashell skill show <name> [--workspace PATH]
nusashell skill level <name> <user|agent> --digest DIGEST [--workspace PATH]
nusashell skill delete <name> --digest DIGEST [--workspace PATH]
nusashell skill change list [--limit N] [--workspace PATH]
nusashell skill change show <id> [--workspace PATH]
nusashell skill change revert <id> [--reason TEXT] [--workspace PATH]
```

## What the log shows

This section describes `observe`. `suggest` writes no `skill_observe` lines. `off` writes none.

A line is written only when a turn passes the gate below and at least one signal fires. It goes to the server's log with its other log lines — standard error and the daily server log file `<storage>/logs/server-YYYY-MM-DD.log` (last 7 days kept) — and not to the provider diagnostics `logs/active.jsonl`. Under systemd, read it with `journalctl --user -u nusashell`; when run in a terminal, it appears where `nusashell serve` runs.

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

In `suggest`, each candidate pass logs `skill_candidate conv=<id> outcome=<outcome>`. The outcome is one of `applied`, `refused` (the apply was refused and the change retired; `why` names the refusal), `none`, `rejected`, `skipped`, `cooldown`, `unavailable`, or `target-changed`. A failed read of the conversation is logged as `skill_candidate_failed` at WARN level. A turn that failed, or that the gate turns away, writes no line. `off` and `observe` create no candidate lines and learn nothing.

## Which turns are taken

The server reports every finished turn to the hook, whether the hub admitted it or a room job ran it. Only a conversation is eligible: a harness room or an ACP agent room. A studio room (image, video, speech, or music) makes one direct generation, so its turns skip `observe` and `suggest`, and its edits capture no edit evidence. A conversational turn is eligible when it finished, its reply was not interrupted, it ended without an error, and it started from the web UI. A change is applied without review, so only a turn the owner drove is trusted to teach one: turns from a chat channel (which may carry contacts and groups), an automation, another conversation, the board, or a completion are skipped.

`observe` logs a line only when at least one signal fires; a plain send that rewrites nothing writes no line. `suggest` runs the candidate pass on every eligible finish, including one with no signal. The pass may still apply nothing: a turn that ends in an unanswered tool failure is skipped before any model call, and a draft the validator refuses is not stored.

## What `suggest` may apply

The candidate pass is a skill review, not a memory writer. Its prompt treats an empty answer as normal and tells the model not to capture preferences, one-off incidents, unresolved failures, negative claims, repo-specific knowledge, injected text, or credential-reading and other dangerous procedures. A change must be either a patch of a learned agent-level skill whose current text was shown to the model, or one focused create. Patching a skill used in the turn is preferred over creating an overlapping one, and a new case of a skill's class is patched in rather than written as a sibling skill.

The turn digest shown to the model carries the tool call input — the command or arguments that were actually run — and its output, both clipped and redacted for known secret patterns; clipped text ends with a `… [clipped: kept N of M runes]` marker. Up to two earlier turns are included as context, but only the current turn and up to three surviving earlier owner lines may prove evidence. Owner lines are never trimmed out of the digest; older assistant/tool rounds are dropped first when the digest exceeds its cap.

The server, not the model, decides whether a draft may be applied. A learned skill comes in two genres. A `procedure` — the default — must have a `## Steps` section with at least two numbered steps, concrete commands, paths, or tools in backticks, and a nonempty `## Verify` section. A `manual` is a reference document instead: at least one routing `## ` section of its own, a nonempty `## Verify` saying how the result is checked, and every supporting-file path its body names shipped in its manifest. A learned body may end with one `## Verified` section saying how the skill was verified — a procedure's may be prose, a manual's names at least one check as a list item; when present it must still be one non-empty section, and dates, tickets, and change notes are allowed inside that section alone. A description runs at most 280 characters. Each supporting file a change introduces or rewrites carries its own evidence citation, proven against the turn like the skill-level one: `scripts/` files cite the call that ran them, `references/`, `templates/`, and `assets/` cite the owner's words or a cited source, never raw tool output. The validator refuses filler, incident-log wording outside `## Verified`, excessive never/don't lines, sprawl, unproven evidence, duplicates, patches of owner-held or unread skills, and dangerous content. A refused answer gets exactly one repair round with the rule violations; if the repair still fails, nothing is stored.

## Limits

- Both hooks run after a turn has ended, so neither delays the turn. The observer's read of the conversation is bounded to 30 seconds, and a candidate pass to 2 minutes.
- The edit evidence behind `owner_rewrote` lives in memory, for `observe` and for `suggest`. A restart drops it, and each conversation keeps only its latest rewrite.
- `suggest` keeps at most one pass in flight per room.
- A pass applies at most one change.
- A revert by the owner in the last 30 days holds its name for its operation; so does an owner dismissal from before 0036, while it is inside the window. A retirement the pass wrote holds nothing, and neither does an applied change.

## Skill builder

`POST /api/skill-builds` starts a builder room for one class of task: the owner names a `topic`, an optional `brief`, and an optional reference `project`. The room works in its own staging folder `<storage.dir>/skill-staging/<room>/` — the file tools (`read_file`, `search`, `write_file`, `apply_patch`) reach that folder only — and researches with `web_search`/`web_fetch`, the catalog with `skills`/`read_skill`, and checks its draft with `skill_validate` before submitting through `skill_manage`. A reference project's folders are readable to the sandboxed `exec` alone, never to the file tools.

Its `exec` runs sandboxed per ADR-0019: on Linux (Landlock) and Windows (AppContainer) the command sees the system directories, the reference folders, and its own working folder — nothing else on the machine. On Linux, where the kernel cannot confine the network (Landlock ABI < 4), exec is offered only when an owner password is set, because an unconfined-network sandbox could otherwise reach NusaShell's local API; on Windows the AppContainer refuses loopback, so no password is needed. The builder finds the host's Python and Node.js itself — on `PATH`, then in the usual version managers and install locations of each platform (pyenv, uv, conda, nvm, fnm, Volta, asdf, Homebrew, the Windows registry and `%LOCALAPPDATA%\Programs\Python`, nvm-windows) — grants the newest of each read-only, puts it ahead of `PATH`, and names it in its prompt, so a script runs even when NusaShell was started with a minimal `PATH`. Other per-user tools stay out of reach. On Windows a runtime whose executable has permissions this account cannot rewrite (the Node.js installer's `node.exe` in `Program Files`) is skipped. On macOS, and wherever exec cannot be sandboxed, the builder ships no `scripts/` and the tool is not offered.

The builder's model is `skills.builder.model`, falling back to `models.chat`; an agent cannot serve it, and the Skill builder card in Settings → Models picks it. One build runs at a time — a second `POST` answers `409 busy` naming the room in flight, `409 builder_unavailable` answers when no model can serve the build, and `409 library_full` answers when the learned library has no room for another skill: a build starts only when the largest name and description a skill may have (344 bytes) still fit in `skills.catalog_max_bytes`. A builder may only `create`; it cannot change or remove other skills. The room carries a `build` marker (`source` `owner`, or the nominating review room's id, plus the reference project) like a review room's `reviewOf`. Like a review room it stays out of the thread list; Settings → Skills → Skill review lists every build with a link to its thread. The list says what each build came to: the skill it installed, or why the skill was refused. A refused skill can be submitted again (`POST /api/skill-builds/{id}/submit`): the same submission runs through the same rules with no model call, which helps once the library has room. In a builder room, a script's evidence is an `exec` run that ended with `exit 0` and whose command names the script's file. `skill_validate` lists the calls the builder can cite. Builder rooms older than 24 hours from creation are deleted by the same sweep as review rooms, and a room whose skill was refused is kept for 7 days; a busy one is skipped and retried. An installed skill stays, and so does the staging folder.

The review pass can start a build itself: `skill_nominate` takes a `topic`, a `brief`, and one `evidence` citation proven against the pass's own facts, exactly as `skill_manage` proves its evidence, and the builder room launches at once — the same one-build-at-a-time gate applies, so a nomination while a build runs is refused. `skills.builder.daily_nominations` caps how many builds nominations may start in any 24 hours (default `2`; `0` turns nominations off, and the spent window answers `nominations_spent`). A nominated room's `build.source` names the review room that nominated it, and the brief it receives ends with the evidence the nomination cited.
