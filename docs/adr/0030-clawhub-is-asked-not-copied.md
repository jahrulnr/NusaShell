# ADR-0030: ClawHub is asked for each search, and its scan comes before an install

## Status

**Accepted — 2027-01-02.** In force for OpenClaw's ClawHub,
`infrastructure/service/plugin/clawhub.go`, `application/plugin/registry.go`,
`/api/plugin-releases`, and the `kind` and `cursor` of `/api/plugin-entries`.

Left for later: reading what an OpenClaw skill says it needs (programs and keys
in its `metadata`), and skills ClawHub only links to on GitHub.

## Context

[ADR-0029](0029-catalogs-of-other-agents.md) turns another agent's catalog into a
stored marketplace. ClawHub is not a folder of files but a web service with tens
of thousands of skills, where anyone can publish. Its documented public API may
be used for another program's list when answers are cached, a `429` is honoured,
and each listing links to its page. It scans what is published and answers the
result for an exact version.

Three kinds of things are in it. A *bundle plugin* is a package in a format
NusaShell already reads. A *skill* is a folder with a `SKILL.md`. A *code plugin*
is TypeScript that runs inside OpenClaw; a few also carry a portable
`plugin.json`.

## Decision

### 1. A registry is asked, not stored

`clawhub` is a source kind of its own, and a marketplace of that kind is `live`.
Browsing and searching it go to ClawHub, a page at a time. Copying the list was
rejected: it is large, it is stale at once, and keeping it fresh would be the
steady polling the service asks clients not to do. What is stored is one note per installed package, so the
Plugins page opens without asking anyone.

Answers are kept in memory for 5 minutes, scans for 10, and the categories for 6
hours. After a `429`, or a `503` that names a time, nothing is asked until that
time is over, and the page says so. The search over every marketplace does not
ask a registry; the page shows it as a section of its own.

### 2. What can run here

Bundle plugins and skills install. A code plugin installs only when its release
has `plugin.json` at the root, and then as an Agent Plugins package, so the
OpenClaw code in it is never read. Every other one is hidden and, when asked for,
listed with the reason. A skill is one skill: other manifests, servers, or hooks
in its folder are not used. `{baseDir}` in a plugin's skill becomes the skill's
own folder, as OpenClaw does it.

### 3. An exact version, with a digest of its files

An install names one version. The digest is made from the path and checksum of
every file ClawHub lists for it, and the download is refused unless its files
give the same one. An update is a new version with a new digest.

### 4. The scan is read first, and the owner decides

Before anything is downloaded the owner sees ClawHub's verdict for that version
and its summary. A clean scan installs with one click. One that found something,
or is not finished, needs **Install anyway** (`acceptScan`), for an update as
well. NusaShell does not overrule the owner: it warns and does not block. The one
thing it cannot do is install what ClawHub itself does not hand out, such as a
version it calls malicious. **Check for updates** reads the scan of installed
versions again and puts a warning on the plugin when it turned bad.

The scan is ClawHub's, and the words say so. NusaShell checks nothing of its own
and vouches for nothing there.

## Consequences

- Without a connection ClawHub cannot be browsed. What is installed keeps working.
- A code plugin with a portable package shows up in a search and not in the plain
  list, because ClawHub's list of bundles does not hold it.
- Two publishers may use one name. The first installed keeps it, and the second
  gets its publisher's in front.
- The client follows ClawHub's documented answers. A change there shows as an
  error on that section only.
