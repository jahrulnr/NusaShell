# Add hooks

A hook is a command of yours that NusaShell runs at a fixed point of a turn: before a message is accepted, before a tool runs, after a tool ran, or when the model is about to finish. Use one to refuse something, to add context to what the model reads, or to keep a turn going until its work is really done.

Hooks live in one file in the storage folder: `<storage>/hooks.json`. **Settings → Hooks** shows the path, the hooks it holds, and the result of each hook's last run since the server started. NusaShell never reads a hook file from a project folder.

## Add your first hook

1. Open **Settings → Hooks**.
2. Select **Add hook**.
3. Pick an event, give the command, and leave the timeout at 60 seconds or set your own (at most 600).

The same page has **Edit file** for the raw JSON, and a **Run hooks** switch that turns every hook off without deleting any of them. A hook runs as the user NusaShell runs as, with no sandbox, so only add commands you would run yourself.

The file has the shape Claude Code and Codex already use:

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "exec",
        "hooks": [
          { "type": "command", "command": "your-command-here", "timeout": 60 }
        ]
      }
    ]
  }
}
```

The events are `UserPromptSubmit`, `PreToolUse`, `PostToolUse`, and `Stop`. `matcher` applies to the two tool events and must match the whole tool name, so `exec` does not also match `exec_session`; an empty matcher, `*`, or no matcher at all matches every tool. An MCP tool is named `mcp__<server>__<tool>`, also when the model reached it through `mcp_call`.

Each hook gets the event as JSON on stdin: `hook_event_name`, `session_id`, `cwd`, `machine`, `model`, plus `prompt` for `UserPromptSubmit`, `tool_name`, `tool_input`, and `tool_use_id` for the tool events, `tool_response` with `output` for `PostToolUse`, and `stop_hook_active` and `last_assistant_message` for `Stop`.

## Three hooks you can copy

Create the file in **Settings → Hooks → Add hook**, or paste the JSON into **Edit file**. The working directory a hook runs in is the thread's folder, or the storage folder when the thread works on another machine over SSH.

### 1. Refuse `rm -rf` in `exec`

Event `PreToolUse`, matcher `exec`, command:

```sh
if grep -q 'rm -rf' -; then echo "rm -rf is not allowed by your hook" >&2; exit 2; fi
```

Exit code 2 blocks the call, and stderr is the reason the model reads: the call is recorded as failed and the turn goes on. A block happens after the policy, the argument check, and the guard, and before the computer-use approval or anything executes.

### 2. Tell the model the git branch

Event `UserPromptSubmit`, command:

```sh
git rev-parse --abbrev-ref HEAD 2>/dev/null || echo "no git branch here"
```

With exit code 0 and plain text on stdout, the text is added as context for `UserPromptSubmit`. It lands as one harness reminder after your message, so nothing that was already sent changes.

### 3. Keep the turn going until the checks pass

Event `Stop`, command:

```sh
payload=$(cat)
case "$payload" in *'"stop_hook_active":true'*) exit 0 ;; esac
if ./check.sh >/dev/null 2>&1; then exit 0; fi
echo "check.sh still fails. Fix it before you finish." >&2
exit 2
```

A `Stop` hook runs when the model has finished with no tool call left. Exit code 2 sends the reason back and the turn continues. `stop_hook_active` is `true` from the second `Stop` run of the turn, so this hook stops after one retry; a turn obeys at most three `Stop` blocks anyway.

## What a hook can answer

| Answer | What happens |
|---|---|
| exit 0, no JSON | Continue. Stdout is ignored, except for `UserPromptSubmit`, where plain text is added context. |
| exit 0, JSON with `decision: "block"` and `reason` | Block, with the reason. |
| exit 0, JSON with `continue: false` and `stopReason` | A block too, except on `Stop`, where it ends the turn. |
| exit 0, JSON with `hookSpecificOutput.permissionDecision` | `PreToolUse` only. `allow` means the hook has no objection; it never skips the policy, the guard, or an approval. `ask` blocks, because a hook cannot open an approval. |
| exit 0, JSON with `hookSpecificOutput.additionalContext` | Add the text as context, cut at 10,000 characters per hook. |
| exit 2 | Block. Stderr is the reason. |
| Any other exit, a timeout, a failed launch, or broken JSON | The hook failed. The turn continues and Settings shows the failure. |

One block is enough to block, and reasons and contexts join in file order. A hook that must fail closed has to catch its own errors and exit 2: a failing hook never blocks.

A blocked message is not stored and never reaches the model. You see the reason, the text comes back to your draft, and the input leaves the queue so the next message is not held up. A blocked tool call is the call's own failed result and the turn goes on. A message a contact sent that a hook blocks is answered only that it could not be handled; the reason stays with you.

## What runs when

- A turn reads `hooks.json` once, when it starts. An edit applies from the next turn.
- Matching hooks of one event run at the same time, and an identical command runs once.
- Context a hook adds is always appended at the end of the history as one harness reminder, so the prompt cache holds.
- In a turn confined to a contact's access, hooks can block but added context is not shown to the model, and `Stop` hooks do not run.
- The working directory is the thread's folder on this machine, or the storage folder for a thread on an SSH machine.
- A hook past its timeout has its whole process tree ended.

## Threads that run an agent

An agent such as Claude Code or Codex runs its own loop, so NusaShell can only act on what passes through it.

| Event | What it covers in an agent thread |
|---|---|
| `UserPromptSubmit` | Every message, also one you add while the agent works. |
| `PreToolUse` | A tool the agent asks permission for, and every call to NusaShell's own tools. |
| `PostToolUse` | NusaShell's own tools in full. For a tool the agent ran itself, the hook runs but its answer has no effect. |
| `Stop` | The end of the agent's work. A block prompts the agent again. |

- **A tool the agent uses without asking cannot be blocked.** How often it asks depends on the agent's own permission mode.
- **Tool names are the agent's.** Claude Code calls its shell `Bash`, so a matcher `exec` does not catch it. An agent that reports no name gives the kind of tool instead, such as `execute` or `edit`. NusaShell's own tools are `mcp__<server>__<tool>`, for example `mcp__board__create`. Leave the matcher empty to see every name.
- **A blocked permission request** gets the agent's own reject answer, and the thread shows which hook refused it and why. The agent reads the reason with the next prompt.
- **Added context** goes to the agent with the next prompt, or inside the result of a NusaShell tool. A restart of NusaShell drops context that still waits. A slash command is sent alone, so its context waits for the message after it.
- **The agent has hooks of its own.** They keep running from the agent's configuration, and NusaShell neither sees nor changes them. A script you set in both places runs twice.

## Hooks from a plugin

A plugin can bring hooks. They stay off until you allow them on the plugin's page: see [Allow a plugin's hooks](plugins.md#allow-a-plugins-hooks).

- Your own hooks come first, then the plugins'. The same events, limits, and answers apply.
- **Run hooks** turns plugin hooks off too, and so does a problem in your own file. A problem in a plugin's file stops only that plugin's hooks.
- A plugin's hook finds its own files through `CLAUDE_PLUGIN_ROOT` or `PLUGIN_ROOT`, and its settings through `CLAUDE_PLUGIN_OPTION_<KEY>`.

## Troubleshooting

- **Nothing runs and Settings shows a problem.** A file that does not parse, a matcher that is not a regular expression, or an empty command is a problem, and a problem loads no hooks. Settings shows the message and, for JSON syntax errors, the line and column. Fix it in **Edit file**.
- **A hook that seems to be ignored.** Unknown events, handler types other than `command`, and unknown fields stay in the file and are listed under **Not used**. So is a command with `args` or `if`, which NusaShell cannot honour: put the arguments in the command and the condition in the script. The file is limited to 1 MiB.
- **A hook fails.** Settings shows **Failed** with the reason: the exit code and the first line of stderr, a timeout, or why the command could not start. A failure never blocks the turn.
- **The file changed since you opened it.** Another window or a text editor saved it first. Select **Reload** and apply your change again.
- **A hook is slow.** The turn shows "Running hooks" once a hook has run for more than a second, and **Settings → Hooks** shows how long each hook's last run took.

## What is not covered yet

- A fusion critic that is an agent: its session only reads, and it runs no hooks.
- Hooks cannot change a tool call's arguments or its output. A hook can block, add context, or send a `Stop` turn on.

The full rules are in [ADR-0023](../adr/0023-lifecycle-hooks.md).
