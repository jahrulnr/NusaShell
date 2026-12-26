# Use an ACP agent

NusaShell can run an external coding agent that implements the [Agent Client Protocol (ACP)](https://agentclientprotocol.com/). The agent process runs on the machine where NusaShell is installed; NusaShell provides the conversation, project folders, transcript, and approval interface.

![The runtime picker next to the ACP agents NusaShell detected on the machine](../assets/media/nusashell-runtimes.gif)

## Before you start

Install an ACP-compatible agent CLI on the same machine and complete its own sign-in. NusaShell can detect supported agent commands on `PATH`; you can also register a command manually.

## Add an agent

1. On first run, choose **Add an agent**, or open **Settings → Providers** and the **ACP agents** tab.
2. Run agent detection, then select the CLI you installed. If it is not detected, add its executable command and arguments manually.
3. Set the agent's working directory if it needs a default folder.
4. Save the agent and select it from the runtime picker in a conversation.

An agent reports its available models and session options through ACP. Sign-in and model access are handled by the agent's own CLI.

## Handle approval requests

When the agent asks permission to perform an action, its request appears in the conversation. Review the action and approve or reject it there. The agent's configured approval policy is managed in **Settings → Providers → ACP agents**.

## Update an agent

Open the agent in **Settings → Providers → ACP agents**. The **Updates** section checks for a new version. When there is one, **Update** installs it: NusaShell waits until the agent has finished its work, and your next message starts the new version. The download can take several minutes; you can close the window while it runs. Nothing is installed until you press **Update**.

This works on Linux and macOS (not yet tested on a real Mac) for the Claude and Codex ACP adapters installed with `npm install -g`, and for Cursor, Devin, OpenCode, and Antigravity installed with their own installer. Those four update themselves, so NusaShell can't say beforehand whether a newer version exists: press **Update**, and the section shows **Updated** or **Up to date**. For other agents the section shows the installed version when it can read it, and you update them with their own command. If you point the Claude or Codex adapter at your own program with `CLAUDE_CODE_EXECUTABLE` or `CODEX_PATH`, only the adapter is updated.

## Troubleshooting

- **Agent not detected:** confirm the command works in a terminal opened as the same user that runs NusaShell. A background service may have a different `PATH` from your interactive shell.
- **Agent needs sign-in:** run that agent's own login command locally, then retry its model list in NusaShell.
- **No model appears:** check the agent's CLI configuration and its ACP support.
- **An update keeps waiting:** the agent still has a running turn, background task, or terminal. Let it finish, or stop it with **Restart** on the agent's page.
- **Cursor says Workspace Trust Required:** Cursor CLI 2026.12.14 and later refuse an ACP session in a folder they have never trusted. When a Cursor room opens, NusaShell writes Cursor's workspace-trust marker for that room's folder. Cursor then treats the folder as trusted and loads its project config. You do not need to run `agent` interactively there, and the agent launch does not need `--yolo`.

Next: [choose between models and agents](connect-a-model.md#choose-a-model), [pair an agent with a model in a fusion](fusions.md), or give a conversation a [project and working folders](projects-and-folders.md).
