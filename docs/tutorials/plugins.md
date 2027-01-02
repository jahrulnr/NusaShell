# Install a plugin

A plugin adds abilities to every thread: tools, skills, and slash commands. Connect your home, search flights, or add one of the hundreds of packages written for Claude Code, Codex, Cursor, and Hermes Agent.

## Install a recommended plugin

1. Open **Settings → Plugins**.
2. Pick a plugin under **Recommended** and press **Install**. The card says what the plugin needs, and **How to get these** says where to find it.
3. Fill in the settings, if the plugin has any. A key or token goes to the vault and is never shown again.
4. Read what the plugin will do: the programs it starts on this computer, and the addresses it connects to. Press **Turn on**.
5. Wait for *… is on*. The window says how many tools are ready.

You can close the window at any step. The plugin stays installed and off, and **Finish setup** continues where you stopped.

![The Plugins page: installed plugins first, then recommended ones](../assets/webui/plugins-installed.png)

When an entry's **Install** button is unavailable, the card lists its missing requirements.

The recommended list comes with NusaShell and changes only when you update the app. Nothing is installed or downloaded until you click.

## Find more plugins

**More plugins** holds marketplaces, which are lists of plugins made by others. Anthropic's official marketplace, Hermes Agent's catalog, and ClawHub are one click away: press **Browse**, then install from the list the same way.

Hermes Agent's catalog has thousands of plugins. Search it, or pick a category or a review level. Most of them are made for Hermes only, so the list shows the ones that can run here and says how many it left out; tick the box to see those too, each with its reason. Open **Details** to read what the plugin's maker and the catalog warn about.

A yellow line on a plugin you can install says what will not work. The usual one is a sign-in through the browser, which NusaShell cannot do for a plugin yet.

### ClawHub

ClawHub is the registry of OpenClaw, where anyone can publish. Press **Browse** once to add it. NusaShell then asks ClawHub each time you look, so you need a connection, and nothing is downloaded until you install. Switch between **Plugins** and **Skills**, pick a category, or search; the search at the top of the page looks there too.

**Install** first shows what ClawHub's own security scan says about that version. When the scan found something, or is not finished, the button reads **Install anyway** and the choice is yours. Read the full scan on ClawHub before you take it: a skill or a plugin works with your files and your account. A version ClawHub calls malicious is not handed out at all.

Many plugins there are written for OpenClaw only and cannot run in NusaShell. Tick **Show plugins made only for OpenClaw** to see them. **Check for updates** looks for new versions of what you installed, and warns when ClawHub's scan of an installed version has changed for the worse.

To use another marketplace, open **Add another marketplace** and give its Git URL or a folder.

The search box at the top looks through installed plugins, recommended ones, and every marketplace you added.

If you already have a link to a single plugin, use **Install from a link or folder**. Under **Options** you can choose a branch, tag, or commit, and a subfolder. When the link turns out to be a marketplace, NusaShell says so and offers to add it.

When Git is missing, **Settings → Plugins** shows **Install Git** or an
**Installation guide** for the machine running NusaShell. Git URLs are available
once Git is detected. You can still install from a local folder or use the
recommended plugins that ship with NusaShell.
On Arch, the guide gives `pacman -Syu git` if the package database cannot
resolve Git. Running that command can update other installed packages.

### When a plugin needs Node.js or uv

Many plugins start with `npx` or `uvx`. When that is missing, the setup window says so before you turn the plugin on, and lists what an install would change. Press **Install Node.js** or **Install uv** to go on. Node.js comes through nvm, so you can switch versions later in a terminal, and a version you already use stays your default. On Windows the installer may ask for administrator permission.

Plugins outside the recommended list are not checked by NusaShell. Read the programs and addresses in the setup window before you turn one on.

## Allow a plugin's hooks

Some plugins bring [hooks](hooks.md): commands that run during every thread's turn, for example to check a tool call before it runs. They are someone else's commands, so they stay off until you allow them, also when the plugin is on.

1. Open the plugin in **Settings → Plugins**. A plugin whose hooks wait for you says **Hooks off**.
2. Read the commands under **Hooks**. They run as you, with no sandbox.
3. Press **Allow hooks**.

They run from the next message, while the plugin is on. **Stop hooks** turns them off again, and **Settings → Hooks** lists the ones that run.

When the plugin's files change, by an update or an edit, its hooks turn off and the plugin says **Hooks changed**. Read the commands again before you allow them. A plugin that writes into its own folder also turns its hooks off this way.

NusaShell runs the events `UserPromptSubmit`, `PreToolUse`, `PostToolUse`, and `Stop`. Anything else the plugin brings is listed under **Not used**. A plugin written for Claude Code looks for its tool names, such as `Bash` and `Write`. NusaShell's own are `exec` and `write_file`, so those checks only work in a thread that runs Claude Code.

## Update, turn off, or remove

- **The switch** on a plugin turns it on or off. Threads lose its tools, skills, and commands when it is off.
- **Update** fetches the newest version. When a recommended plugin, or one from a marketplace that pins versions, has one, its row says **Update to …**. Nothing updates by itself.
- **Uninstall** removes the plugin. Tick **Also delete the data it saved** to remove that too.

A plugin that is dropped from its list keeps working for you, but no longer gets updates. If the list gave a reason, the plugin shows it.

## When something does not work

| What you see | What to do |
|---|---|
| **Did not answer** | Check the address in the plugin's settings and that the other side is running. Then press **Retry**. |
| **Sign-in refused** | The key or token is wrong or has expired. Enter a new one in the settings. |
| **Could not start** | Open **Details** for the reason. Often a program the plugin needs is missing. |
| *… has no package NusaShell can run* | The plugin is made for the agent its marketplace belongs to. Nothing was installed. |
| *This plugin needs Node.js* | Press **Install Node.js**, or install it yourself and open the setup window again. |
| *… is a marketplace, not a plugin package* | Press **Add marketplace** and install the plugin from its list. |
| Skills do not appear in the `/` menu | Check that the plugin is on. |
| **Hooks off** or **Hooks changed** | Open the plugin, read its commands, and press **Allow hooks**. |
| A hook shows **Failed** | The reason is next to it. A failed hook never stops a thread. |
| *Not used yet* | The package has agents or other parts that NusaShell reads but does not run. |

## From the command line

```sh
nusashell plugin marketplace list
nusashell plugin install kiwi-flights@nusashell-recommended
nusashell plugin enable kiwi-flights@nusashell-recommended
nusashell plugin list
nusashell plugin marketplace add https://github.com/anthropics/claude-plugins-official
nusashell plugin marketplace add https://github.com/NousResearch/hermes-agent --path plugin-catalog
nusashell plugin marketplace add https://clawhub.ai
nusashell plugin marketplace show clawhub --skills --search weather
nusashell plugin runtime node --install
```

The [CLI guide](../cli-guide.md) has every command, where the files are kept, and how versions are chosen.

## Related guides

- [Connect your email](email.md)
- [Use an ACP agent](use-an-agent.md)
- [Connect a model](connect-a-model.md)
- [Skill improvement](../skills.md)
