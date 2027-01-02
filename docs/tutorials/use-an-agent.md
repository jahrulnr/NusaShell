# Use an ACP agent

NusaShell can run an external coding agent that implements the [Agent Client Protocol (ACP)](https://agentclientprotocol.com/). The agent process runs on the machine where NusaShell is installed; NusaShell provides the conversation, project folders, transcript, and approval interface.

![The runtime picker next to the ACP agents NusaShell detected on the machine](../assets/media/nusashell-runtimes.gif)

## Install an agent

1. On first run, choose **Install a free agent**. Later, open **Settings → Providers → ACP agents** and find **Install an agent**.
2. Press **Install** next to the agent you want. NusaShell runs the vendor's own installer on the machine where NusaShell is installed, and shows its progress. You can leave the page while it runs, or press **Cancel**.
3. If the agent needs an account, press **Sign in** and pick a method. A method that runs in a terminal opens one inside NusaShell; one that may open a browser says so before you pick it; a device-code method shows a link and code you can open on any device.

The agent is added once it is installed. NusaShell can install Antigravity CLI, OpenCode, and Kiro CLI on Linux, macOS (not yet tested on a real Mac), and Windows. OpenCode includes free models and works without an account. To see the exact command, or to run it yourself, open **Or run it yourself** on the agent's card.

## Add an agent you installed yourself

NusaShell finds the agent CLIs it knows on `PATH`. In **Settings → Providers → ACP agents**, they are listed under **Found on this machine**. For any other ACP agent, choose **Add agent** and enter its command and arguments.

An agent reports its available models and session options through ACP. Model access is handled by the agent's own CLI.

## Handle approval requests

When the agent asks permission to perform an action, its request appears in the conversation. Review the action and approve or reject it there. The agent's configured approval policy is managed in **Settings → Providers → ACP agents**.

## Add an MCP server while an agent works

A server that you add or turn on in **Settings → Tools**, or that the agent installs with `nusashell mcp add`, can be used right away. Do not restart the agent: it finds the new tools through NusaShell's own `owner_mcp` server, in the same turn. From your next message on, most agents also list the tools as their own. A server you turn off is gone from `owner_mcp` at once; an agent that already has it in its own list keeps it until your next message.

Some agents offer "always allow" for a tool. For `owner_mcp` `call` that covers every server reached this way, so allow it once if you want to be asked each time.

## Bring in earlier work

What you did with an agent in a terminal, an editor, or another app can go on in NusaShell. In **Settings → Providers → ACP agents**, press **Import sessions**, pick the agent, tick the sessions you want, and press **Import**. Each one becomes a thread in the folder it worked in, or in the project whose first folder that is.

- **It is a copy.** The original session stays as it was, also when you go on here or delete the thread.
- **The agent goes on in a new session.** With your next message it gets a summary of the thread, and it can look up every earlier message and tool result.
- **Times are approximate.** Agents keep no time for each message, so all of them show when the session was last active.
- **Import a session that is at rest.** One that is still working is copied as far as it got.

NusaShell reads the sessions through the agent itself, so the agent must be installed and signed in. Claude and Codex with a recent ACP adapter hand over a session without opening it. Other agents open it to read it, and may start the MCP servers and hooks from their own configuration for that moment. An agent that has no way to list or hand over its sessions says so.

## When NusaShell stopped in the middle of an agent's work

An agent can go on after NusaShell dies or loses its connection to it, and it keeps its own record of that work. Open the thread: NusaShell reads the record and adds what is missing below a **Caught up** line. Sending the next message does the same first.

- **Nothing is replaced.** What the thread showed before stays, and a call that was cut off gets its real result.
- **Check again** reads the record once more, for an agent that was still working.
- **If the record does not fit the thread,** nothing is added. **Open it as a thread** shows it on its own.
- **Files the agent changed without a record** do not show here. Look at the folder's Git changes for those.

## Update an agent

Open the agent in **Settings → Providers → ACP agents**. The **Updates** section checks for a new version. When there is one, **Update** installs it: NusaShell waits until the agent has finished its work, and your next message starts the new version. The download can take several minutes; you can close the window while it runs. Nothing is installed until you press **Update**.

This works on Linux and macOS (not yet tested on a real Mac) for the Claude and Codex ACP adapters installed with `npm install -g`, and for Cursor, Devin, OpenCode, and Antigravity installed with their own installer. Those four update themselves, so NusaShell can't say beforehand whether a newer version exists: press **Update**, and the section shows **Updated** or **Up to date**. For other agents the section shows the installed version when it can read it, and you update them with their own command. If you point the Claude or Codex adapter at your own program with `CLAUDE_CODE_EXECUTABLE` or `CODEX_PATH`, only the adapter is updated.

## Troubleshooting

- **Agent not detected:** confirm the command works in a terminal opened as the same user that runs NusaShell. A background service may have a different `PATH` from your interactive shell.
- **An install failed:** the card shows what the installer printed. On Linux, Kiro CLI needs `unzip`; the NusaShell installer offers it, but a build from source or an older install may lack it. Fix what it names, then press **Try again**.
- **Agent needs sign-in:** open the agent in **Settings → Providers → ACP agents** and press **Sign in**. If the method shows a link and code, open the link on any device and enter the code; **Cancel** stops waiting without signing out of anything.
- **No model appears:** check the agent's CLI configuration and its ACP support.
- **An update keeps waiting:** the agent still has a running turn, background task, or terminal. Let it finish, or stop it with **Restart** on the agent's page.
- **Cursor says Workspace Trust Required:** Cursor CLI 2026.12.14 and later refuse an ACP session in a folder they have never trusted. When a Cursor room opens, NusaShell writes Cursor's workspace-trust marker for that room's folder. Cursor then treats the folder as trusted and loads its project config. You do not need to run `agent` interactively there, and the agent launch does not need `--yolo`.

Next: [choose between models and agents](connect-a-model.md#choose-a-model), [pair an agent with a model in a fusion](fusions.md), [let other models stand in for it](combos.md), or give a conversation a [project and working folders](projects-and-folders.md).
