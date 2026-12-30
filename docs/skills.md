# Skills

A skill is a folder with a `SKILL.md`: a procedure or manual for one kind of task, with optional scripts, references, and assets. A memory is a fact; a skill is a method.

## Where skills live

For the same name, a later root overrides an earlier one.

| Root | Source | Who keeps it |
|---|---|---|
| `<storage.dir>/builtin-skills/` | `builtin` | NusaShell; refreshed from the binary |
| Enabled plugins | `plugin` | the plugin |
| `<storage.dir>/skills/` | `nusashell` ("Learned") | the agents |
| `~/.agents/skills/` | `global` | the owner |
| `<workspace>/.agents/skills/` | `workspace` | the owner |

Every root is read the same way: each direct child folder with a `SKILL.md` whose frontmatter has a non-empty `name` and `description` is one skill. A file that cannot be read becomes a diagnostic on the Skills page and drops only that skill. NusaShell does not check, limit, or rewrite what is in a learned skill.

## How a skill is learned

The agent that did the work writes the skill, with its own file tools, at the end of the task. No other model reads the thread, so learning costs no extra model call. NusaShell only tells the agent the rule: where learned skills live, when to create or patch one, and what to keep out. The text is `infrastructure/prompt/system/learned-skills.md`.

| Thread | Gets the rule |
|---|---|
| The owner's threads, NusaBoss, fusion sidekicks | yes |
| Heartbeat runs, sandboxed automations, turns that answer a contact | no |
| Threads in a project that only uses local models | no: every thread reads learned skills (ADR-0021) |

- **API models** get it as a section of the system prompt. A thread that started before the rule gets it once, as a reminder.
- **ACP agents** get it in the session's instructions. The learned folder joins the session as an additional directory. An agent that does not support those may ask before it writes there.

### Threads on an SSH machine

The file tools of such a thread work on that machine, so its learned skills do too. The rule names `<workspace>/.agents/skills` there. The catalog reads that folder over the thread's SSH connection, so the next thread in that workspace finds them.

## Settings → Skills

- **Browse** lists the catalog with search and a group filter, shows a skill's files, and deletes a learned skill.
- **Settings** shows the learned folder and how many skills are in it. **Reset skills** deletes all of them and nothing from another root.

A delete sends the digest of the file it showed. When the file changed since, the server answers `409` and deletes nothing. Deleting has no undo. To keep a history, make the learned folder a Git repository.

The request and response shapes are in `docs/api/contract.md` and `docs/api/openapi.yaml`.

## CLI

`nusashell skill` uses the same routes. Exit codes match the other admin commands: `0` clean, `1` the operation failed, `2` usage.

```text
nusashell skill list [--workspace PATH]
nusashell skill show <name> [--workspace PATH]
nusashell skill read <name> [--workspace PATH]
nusashell skill delete <name> --digest DIGEST [--workspace PATH]
```

## Upgrading from 0.2.1

Skill review, its settings, and the record of changes are gone. Learned skills stay where they are. The first start moves leftover review threads and old skill versions to `<storage.dir>/backups/file-migrations/10_skill_loop_takeout/`.
