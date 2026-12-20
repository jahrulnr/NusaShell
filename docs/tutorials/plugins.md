# Install a plugin from Claude Code, Codex, or Cursor

A plugin is a package that brings skills, slash commands, and MCP servers into NusaShell — written once for Claude Code, Codex, or Cursor, and installed here without rewriting it. NusaShell reads the four package layouts those tools use, keeps one copy per version, and lists everything a plugin brings before you turn it on.

## What a plugin brings

- **Skills** join the skill catalog under `<plugin>:<skill>`, the same namespacing Claude Code uses.
- **Commands** (`commands/*.md`) join the `/` menu as `<plugin>:<command>`. When a command is used, its text is read with a line explaining what `$ARGUMENTS` means, so the model substitutes your arguments instead of printing the placeholder.
- **MCP servers** start for harness threads — a provider room reaches their tools through `mcp_search` and `mcp_call`, never by tool name — and are handed to every agent session directly, with `${CLAUDE_PLUGIN_ROOT}`, `${PLUGIN_ROOT}`, `${CURSOR_PLUGIN_ROOT}`, the data directory, and `${user_config.KEY}` expanded.
- **Hooks and agents** are read and listed, but nothing runs them yet — the page marks them *Not used yet*, together with any component the package uses that NusaShell does not support.

## Install one

Open **Settings → Plugins**. A plugin comes from one of three places:

1. **A Git URL** — the repository root, or a subfolder when the plugin is one of several in a monorepo.
2. **A folder** on this machine.
3. **A marketplace** — a catalog that lists plugins; install any entry with one click.

The **Install from a link or folder** dialog takes the URL or path, an optional subfolder, and — for Git — an optional ref or commit. If you know the marketplace a plugin belongs to, you can also install it straight from the marketplace list, which shows for every entry whether it can be installed and why not when it cannot.

Many projects publish their plugin through a marketplace in the same repository. If the link you paste is such a marketplace — it lists plugins but is not one itself — NusaShell says so instead of installing the repository as something else, and offers **Add marketplace**. Add it, then install the plugin from its entry. The marketplace entry is also the better source when a project builds part of its plugin at publish time: an npm entry carries the published package, while the Git repository may not.

![The Plugins page: installed plugins above, marketplaces below](../assets/webui/plugins-installed.png)

Anthropic's official marketplace can be added from the same page, so the plugins published there are one click away.

Nothing in an install runs a package script. Files are copied under `<storage>/plugins/cache/<marketplace>/<plugin>/<version>/`, one directory per version, and a plugin's own data lives in `<storage>/plugins/data/<name@marketplace>/`, which survives updates.

## Before you enable

A plugin that starts programs on this computer shows the command lines first. Read them: an MCP server is a process that runs with your access, and a plugin from a marketplace is code you did not write.

If the plugin declares settings (`userConfig`), fill them on the page — or with `nusashell plugin config` — before enabling. A value marked sensitive goes to the vault and never appears in a response body, a skill, or a command text. Enabling with a required setting missing is refused, not silently defaulted.

## Turn it on and use it

Enabling a plugin publishes its skills and commands immediately and starts its MCP servers; disable it and both disappear again. In a thread, `/` lists the plugin's commands beside the built-in ones, and the model sees its skills like any other skill — provider rooms through the canonical skill tools, ACP agent sessions through the read-only `skill` MCP server, which serves the builtin, learned, and plugin entries.

MCP servers contributed by plugins show their live connection state on the page — connected, with a tool count, or the error that kept it from starting. The same state is at `GET /api/mcp-runtime`, which also covers the owner's own servers.

## Keep it current

- **Update** re-fetches the source the plugin was installed from and reports whether anything changed.
- **Config** edits the plugin's settings later; sensitive values can be replaced but never read back.
- **Uninstall** removes the cached versions. The plugin's data directory is kept unless you say otherwise, so reinstalling does not lose its state.

The same operations exist on the command line:

```sh
nusashell plugin list
nusashell plugin install https://github.com/owner/repo --ref v1.2.0
nusashell plugin enable things@anthropic
nusashell plugin config things@anthropic API_KEY=…   # sensitive keys go to the vault
nusashell plugin update things@anthropic
nusashell plugin marketplace add https://github.com/anthropics/claude-plugins
nusashell plugin uninstall things@anthropic --keep-data
```

## When something does not work

- **"… is a marketplace, not a plugin package"** — the link is a marketplace. Use **Add marketplace** (or `nusashell plugin marketplace add`) and install the plugin from its entry.
- **A card says "Missing from this package"** — the plugin's manifest names skills, commands, or MCP servers that are not in what was installed, usually because the Git repository lacks files the project generates when it publishes. Install the plugin from its marketplace if it has one.

- **A plugin installs but its skills do not appear** — check it is enabled; a disabled plugin publishes nothing.
- **An MCP server shows "Not started"** — the page keeps the error the command produced. Usually a missing binary on the service's `PATH`, or a required setting that was never filled in.
- **A component is missing from a package** — NusaShell lists unsupported components instead of pretending to run them. Hooks, plugin agents, LSP servers, output styles, and rules are read but not executed yet.

## Related guides

- [Use an ACP agent](use-an-agent.md)
- [Connect a model](connect-a-model.md)
- [Skill improvement](../skills.md)
