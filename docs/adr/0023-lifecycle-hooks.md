# ADR-0023: Lifecycle hooks run the owner's commands at fixed points of a turn

## Status

**Accepted — 2026-12-28 — #508.** In force for the hook file, the hook runner,
the API turn loop, Settings → Hooks, agent turns (§8, #509), and plugin hooks (§9,
#510).

"Hook" here means a command of the owner's. The finished-turn hooks of ADR-0009
are Go callbacks inside NusaShell, and `POST /api/hooks/{id}` is an automation's
webhook. Neither is this feature.

## Context

The owner wants to guard a tool call, add context, or keep a turn going without
changing NusaShell. Claude Code and Codex already share a file format and a
command contract for this, and the owner has scripts written for it.

## Decision

1. **One file, the known format.** `<storage>/hooks.json` holds
   `{"hooks": {"<Event>": [{"matcher": "…", "hooks": [{"type": "command",
   "command": "…", "timeout": 60}]}]}}`. The events are `UserPromptSubmit`,
   `PreToolUse`, `PostToolUse`, and `Stop`; the handler is `command`. A top-level
   `"disableAllHooks": true` turns all of them off. Other events, handler types,
   and fields stay in the file and are listed as not used. A command handler with
   `args` or `if` is not used either: without them it would run another command, or
   run on calls its author left out. NusaShell never reads a hook file from a
   repository: opening a folder must not run its code.

2. **A turn uses one snapshot.** The file is read when the turn starts, so an edit
   applies from the next turn. A file that does not parse, or that has a bad
   matcher, runs nothing, and Settings says why. There is no partial load: half a
   set of guards is worse than a visible error.

3. **Matching.** `matcher` applies to `PreToolUse` and `PostToolUse`. Missing,
   empty, or `*` matches every tool. Anything else is a regular expression that
   must match the whole tool name, so `exec` does not also match `exec_session`.
   Names are NusaShell's own, and an MCP tool is `mcp__<server>__<tool>`, also when
   the model reached it through `mcp_call`.

4. **Running a command.** Matching hooks of one event run at the same time, and an
   identical command runs once. Each gets the event as JSON on stdin, runs in the
   host's shell on the machine NusaShell runs on, with the environment and the
   memory and CPU limits an `exec` gets. The working directory is the thread's
   folder when that folder is on this machine, else the storage folder. The timeout
   is 60 seconds unless set, at most 600; past it the whole process tree ends.
   Nothing from the payload is ever put into the command line.

   The payload has `hook_event_name`, `session_id`, `cwd`, `machine` (empty on this
   machine, else the SSH machine's name), and `model`; plus `prompt` for
   `UserPromptSubmit`; `tool_name`, `tool_input`, and `tool_use_id` for the tool
   events; `tool_response` (`{"output": "…", "truncated": false}`) for
   `PostToolUse`; and `stop_hook_active` and `last_assistant_message` for `Stop`.

5. **Reading the answer.**

   | Answer | Meaning |
   |---|---|
   | exit 0, no JSON | continue; stdout is ignored, except for `UserPromptSubmit`, where plain text is added context |
   | exit 0 with JSON | `decision: "block"` with `reason`; `continue: false` with `stopReason`, which is a block too, except on `Stop`; `hookSpecificOutput.permissionDecision` with `permissionDecisionReason` (`PreToolUse`); `hookSpecificOutput.additionalContext` |
   | exit 2 | block; stderr is the reason |
   | any other exit, a timeout, a launch failure, broken JSON | the hook failed; the turn continues |

   One block is enough to block; reasons and contexts join in file order.
   `permissionDecision: "allow"` only means the hook has no objection: it never
   skips the policy, the guard, or an approval. `"ask"` blocks, because an API turn
   has no one to ask at that point and the hook said not to run unattended.
   Added context is cut at 10,000 characters per hook.

   A failure does not block, as in Claude Code. It is never silent: the log and
   Settings → Hooks show the last failure of each hook. An owner who needs a guard
   that fails closed must catch errors in the script and exit 2.

6. **What each event can do.**

   - **`UserPromptSubmit`** runs for a message someone wrote: the owner, a contact,
     an automation, or another thread. An edited message counts; a system event, a
     retry, and a resume do not. It runs before the message is stored. A block
     refuses the message: it is not stored, never reaches the model, leaves the
     input queue as `recalled` so it does not hold up the next one, and goes back to
     the owner's draft with the reason. A steered message is judged when the turn
     takes it, by the same rule. A message that another thread already recorded in
     the room stays there; a block ends the turn before any model call.
   - **`PreToolUse`** runs after the policy, the argument check, and the guard, and
     before an approval is asked or anything executes. A block is the call's own
     failed result, as a guard denial is, and the turn goes on.
   - **`PostToolUse`** runs after a call that succeeded. It cannot undo the call; its
     reason and context reach the model after the results of that step. So does
     context a `PreToolUse` hook added.
   - **`Stop`** runs when the model has finished with no call left, before the reply
     is recorded as the turn's last. A block sends the reason back and the turn
     continues, at most three times per turn, and still inside the turn's step
     limit. `continue: false` ends the turn whatever another hook says. It does not
     run for a turn that failed or was stopped.

   Hooks run for every API turn: threads, automations, channels, and fusion sides.
   A fusion critic has no prompt or stop of its own; its read and search calls run
   the tool hooks, and only a block has an effect there. Compaction, titles, the
   guard, and keep-alive requests are not turns and run none. A contact is told only that
   the message could not be handled; the reason and the hook's output stay with the
   owner.

7. **Context only ever goes at the end.** Added context is one harness reminder,
   appended after the message or the step's results and stored like any other. No
   sent message, tool result, prompt, or tool list changes, so the cached prefix
   holds (`TestEveryWireKeepsTheSentPrefix`). A turn confined to a contact's access
   shows no harness reminder to its model, so there hooks can block but not add
   context.

8. **Agent turns (#509).** An ACP agent runs its own loop, so NusaShell acts only on
   what passes through it. The file, the runner, the snapshot, and the answers are
   the same; what each event reaches is not.

   - **`UserPromptSubmit`** judges a sent, edited, or steered message before the agent
     gets it, by the rules of §6. A steered line another thread already recorded stays
     in the room, but the agent is not given it and the turn goes on.
   - **`PreToolUse`** runs at a permission request, after the policy and the guard and
     before the owner or a stored rule answers, and at a call to NusaShell's own MCP
     tools. A block answers the request with its reject option, or is the MCP call's
     failed result. A call the agent makes without asking cannot be blocked, and a
     second request for the same call reuses the first answer.
   - **`PostToolUse`** runs fully for NusaShell's own MCP tools. For a tool the agent
     ran itself it runs when the agent reports success, and what it answers has no
     effect.
   - **`Stop`** runs when the agent has finished and no message waits. A block prompts
     the agent once more, at most three times per turn. A run the agent started on its
     own has no prompt to follow, so no `Stop` hook runs.
   - **Names.** NusaShell's MCP tools are `mcp__<server>__<tool>`. The agent's own
     tools keep the name the agent reports, such as `Bash`, else the ACP kind, such as
     `execute` or `edit`. `tool_input` is always an object: input that is not one
     becomes `{"path": …, "input": …}`.
   - **Context.** For an MCP call it comes back inside that call's result. Everything
     else goes with the next prompt: later in the turn, or with the room's next
     message, after it. Until then it is held in memory and a restart drops it. It is
     stored as one harness reminder at the moment it is sent, never sooner, so the
     agent's final reply stays the last line of its turn. A slash command goes to the
     agent alone, so the context waits for the message after it.
   - An agent's own hooks keep running from its own configuration, unseen. A script
     set in both places runs twice. An agent critic runs no hooks: its session is
     read-only and asks for nothing.

9. **Plugin hooks (#510).** A plugin's hooks are someone else's commands, so they stay
   off until the owner allows them, also when the plugin is on.

   - **One answer per plugin.** The owner sees every command, then allows or stops all
     of them together. Allowing while the plugin is off is fine: they run when it is on.
   - **The answer holds for the content the owner saw.** It is stored as a digest of the
     package's files. Only `.git` and `__pycache__` are left out: Python writes the
     second one when a hook runs, and installing a package drops both, so an update
     cannot bring code in through them. `node_modules` counts, because it is code the
     hooks run. When a file changes, by an update or an edit, the hooks are off until
     the owner allows them again. An update with the same files keeps the answer.
   - **They join the owner's set.** Owner hooks come first, then plugins by id. The
     same events, matchers, limits, and answers apply. `disableAllHooks` and a problem
     in the owner's file stop plugin hooks too. A problem in a plugin's hook file stops
     that plugin's hooks only.
   - **What they get.** The environment variables the plugin's MCP servers get, among
     them `CLAUDE_PLUGIN_ROOT`, `PLUGIN_ROOT`, `CURSOR_PLUGIN_ROOT`, the matching `_DATA`
     names, and `CLAUDE_PLUGIN_OPTION_<KEY>` for its settings. The shell expands them;
     `cmd` on Windows does not know `${NAME}`, so NusaShell fills those in there. The
     working directory is the thread's, as for the owner's hooks.
   - **Scripts stay runnable.** Installing a package keeps each file's executable bit.
     Packages installed before that lost it, so a one-time step gives it back to files
     that start with `#!`.
   - A matcher is not translated: one written for Claude Code's `Bash` or `Write` does
     not catch `exec` or `write_file` in an API thread.

## Consequences

- A hook runs as the NusaShell user with no sandbox. That is the point, and it is
  why only the owner's own file and the plugins the owner allowed are read. A room
  that may run `exec` could edit that file, which gives it nothing it did not already
  have. Sandboxed rooms and contacts cannot reach the storage folder.
- Each hook adds its run time to the turn. The transcript of a slow turn does not
  show why; Settings → Hooks shows how long the last run took.
- A host that cannot limit local commands cannot run hooks either. They fail
  visibly and do not block.

## Rejected

- **Our own format.** It would do the same and make the owner rewrite scripts.
- **Repository hook files.** Cloning a repository would be enough to run its code.
- **Tool-name aliases** such as `Bash` for `exec`. The inputs differ too, so an
  aliased script would match and then misread the call.
- **Failing closed.** One broken script would stop every thread, automation, and
  chat at once.
- **Allowing a plugin's hooks one by one.** They are written to work together, and a
  digest of one command says nothing about the script it starts.
- **Changing a call's input or output** (`updatedInput`). It would make the stored
  call differ from what ran. Out of the first version.
