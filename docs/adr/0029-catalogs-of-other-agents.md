# ADR-0029: Another agent's plugin catalog becomes a marketplace when it is fetched

## Status

**Accepted — 2027-01-02.** In force for Hermes Agent's `plugin-catalog`,
`infrastructure/service/plugin/hermes.go`, `/api/plugin-entries`, and
`/api/plugin-tools`.

Left for later: a sign-in through the browser (OAuth) for a plugin's remote
server. OpenClaw's ClawHub, an HTTP service and not a folder, is
[ADR-0030](0030-clawhub-is-asked-not-copied.md).

## Context

NusaShell installs Agent Plugins packages: a `plugin.json` at the package root,
with `mcp.json` and `skills/` beside it. Hermes Agent keeps a reviewed catalog of
about 3,500 plugins, one YAML file each, pinned to a commit. Looked up at those
commits on 2027-01-02, 701 were Agent Plugins packages. The others are Python
that runs inside Hermes. The catalog does not say which is which.

## Decision

### 1. Translate once, when the catalog is fetched

A catalog in a foreign format is turned into one file in NusaShell's own form
(`nusashell-catalog.json`, a `PluginCatalog`) and that is what is stored. Listing,
search, install, update, and removal know one kind of entry. Another catalog
joins as one more `catalogReader` in `infrastructure/service/plugin/catalog.go`.

### 2. Ask the pinned commit whether a plugin runs here

For each entry NusaShell asks GitHub whether `plugin.json` is there at the pinned
commit, 24 at a time. An answer holds for that commit forever, so a refresh asks
only about commits it has not seen. The round ends after 90 seconds or when the
host asks for a pause; what is left stays *not checked yet*, and the install looks
before anything is stored. Cloning or downloading the packages to find out was
rejected: it is thousands of repositories for a list.

An entry whose description mentions OAuth has its `mcp.json` read as well. A
remote server without a key header gets a `limit`, because NusaShell cannot sign
in there. This is a guess from words, so the entry still installs.

### 3. Install only what the catalog reviewed

The source carries `format: agent-plugins`, so a package that also ships a Claude
manifest is read from `plugin.json`, `mcp.json`, and `skills/` alone. Other
manifests can name other servers or unpinned versions that nobody reviewed. An
update installs the catalog's commit, never a branch's newest.

### 4. Runtimes are the owner's choice

Plugin servers start with `npx` or `uvx`. NusaShell brings neither. It offers to
install Node.js through nvm and uv through its own installer, at pinned installer
versions with pinned checksums, for the owner's user, after listing the steps. It
never installs as a side effect of turning a plugin on, and never over a version
that is there.

## Consequences

- Adding the catalog takes one small download and thousands of tiny requests to
  `raw.githubusercontent.com`. Behind a proxy that blocks it, entries stay
  *not checked yet* and can still be installed.
- Only public GitHub sources are looked up. The few on other hosts are checked at
  install.
- The pinned installer versions have to be raised with NusaShell releases.
