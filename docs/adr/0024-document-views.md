# ADR-0024: A local file is shown from a loopback listener under a capability host

## Status

**Accepted — 2026-12-29 — #515.** In force for `browser_open_file`, the document
listener (`infrastructure/delivery/http/document`), and `application/browser`
documents.

## Context

The owner watches the thread's browser tab. The browser tools open only `http` and
`https`, so a local file could not be shown there. File content, including scripts in
an HTML file, must not share an origin with NusaShell's API or with another file, and
the tab carries no NusaShell login.

## Decision

1. A separate listener on `127.0.0.1` serves documents. It has no route to the API.
2. Each opened file gets a random host name `d-<32 hex>.localhost`. Knowing the name
   is the only credential. The label itself is never stored.
3. A capability covers one file, read and save. For HTML it also covers the file's
   folder, read-only, without dot files.
4. It ends when the thread's browser closes, when no tab that showed it remains, when
   the thread moves to another machine, or with the process. A Desktop tab left over
   from an earlier run gets a new capability, unless it held unsaved edits.
5. A save names the revision it read; a mismatch is refused.
6. The capability address never reaches the owner: tab, address bar, history, and
   messages show the file path.

## Consequences

- The viewer works only where the browser runs on the machine that serves it.
- A script in an opened HTML file can read the other files in that folder and send them
  to the internet, the same as opening the page in any browser.
- The agent can drive the page's own Save button, which writes without the file tools.
