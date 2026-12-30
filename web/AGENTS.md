# AGENTS.md — web

The browser client embedded in the binary. `README.md` in this folder is the
layer guide — stack, layout, popovers, native-widget rules, behavior — and
it binds every change here. Read it before editing.

## Ownership

- The server owns state and its meaning; the client renders the contract in
  `docs/api/` (REST in `contract.md`, frames in `websocket.md`). A card,
  badge, or action appears because a field says so — never because the
  client guessed from message position, prose, or timing. When the client
  needs a fact the wire does not carry, add it to the contract (server
  first), then render it.
- `lib/` holds state and controllers (`store.js`, `chat.js`, `turn.js`,
  `api.js`, `socket.js`); `components/` renders. A rule two components need
  lives in `lib/`, not copied into both.
- Rendered prose links what it can resolve and nothing else: `@label` through
  `lib/mentions.js`, `#N` tickets through the project's ticket index. Code,
  existing links, and reference chips are never rewritten.

## Constraints

- No build step and no runtime npm dependencies: third-party code is vendored
  under `vendor/`. `node_modules` exists only for the lint tooling.
- No native browser chrome (alerts, native selects, checkbox inputs, title
  bubbles); use the components the README names.
- A refused send keeps the owner's draft; only an accepted one spends it
  (README, *Behavior*).

## Language and audience

For UI copy, onboarding, help, and product explanations, use business
language: explain what a feature does, its roles and flow, the user's choices,
and their consequences. Omit internal tool names, code locations, and
implementation mechanics unless the user's task requires them. Keep the
explanation accurate and detailed enough for the user's decisions; technical
terms are appropriate when they serve the intended audience.

Code, technical documentation, prompts, tool and skill descriptions, and
communication between developers and agents may use the precise technical
detail needed for the work.

## Data growth

Design every collection for the install after a year of use, not the first
day. The yardstick is **5,000 items** — models, skills, memories, tickets,
comments, threads, leaderboard rows, files in a folder. A surface that only
works while the list is short is broken; it just hasn't failed yet.

- **Use the server's paging.** When the contract pages (`offset`/`limit`,
  cursors), fetch the next page and append it. Never refetch earlier pages,
  never raise `limit` to "show more", and never loop every cursor up front to
  hold the whole collection.
- **Bounded DOM.** Only rows the owner can see, plus a small margin, are
  mounted: window the list, or show a head with "Show all N" / "Show more".
  Never mount the same rows twice for two breakpoints; pick one layout.
- **Search first.** A collection that can grow has a search box (or `/`
  focus), matches each word of the query, and ranks exact and recent hits
  first. Results that match only a group name do not flood the list.
- **Derived data is memoized** on its inputs (catalog identity, query,
  filters). A store tick that changes neither does no work per item.
- **State survives navigation.** Leaving a page, switching rooms, or going
  back restores filters, loaded pages, scroll, selection, and drafts. Work
  in flight finishes and lands where it started.
- **Something is always on screen.** A region waiting on its first read shows
  a skeleton shaped like its content, never a blank or a bare spinner, while
  the rest of the page stays usable. Data shown on an earlier visit comes
  back at once and refreshes quietly.
- **No unbounded reads.** If an endpoint returns a collection without
  paging, the change that needs it at scale adds paging to the contract
  first (root `AGENTS.md`), then uses it.

## No refresh button

NusaShell Desktop has no reload (its app menu is removed), so no screen may
need one. What is on screen converges with the server on its own: within a
few seconds while connected, and right after a reconnect or wake.

- **Change the row, not the screen.** A create, update, or delete patches
  only the item it touched (`updateItem`, or `refreshHead` to merge new rows
  by key, in `lib/paged.js`). Never answer a mutation or a change notice with
  `loadFirst`, a whole-page reload, or a remount. Rows are keyed by id.
- **A re-read is invisible.** Rows, loaded pages, scroll, selection, focus,
  expanded rows, and drafts stay. No skeleton comes back over held rows, and
  a failed re-read keeps the last good data.
- **Every server-backed screen has a freshness path.** It re-reads what it
  shows when the server announces a change on `/api/ws` (as
  `resource.changed` does, through `lib/freshness.js`), when the socket
  reconnects, and when the window becomes visible or
  the network returns. Data with no notice gets one in the contract first,
  emitted by the write's owner, so agent and tool writes announce it too.
- **A notice nudges, a read decides.** A notice names what changed; the
  client reads it over HTTP. Bursts collapse into one read, and an older
  answer never overwrites a newer one.
- **Polling is the last resort:** only for what no write can announce (a
  process, a file on disk), only while visible, only for rows on screen.

## Verify

```sh
make test-web && make lint-web
```

Tests live in `tests/*.test.mjs` (Node's test runner; `tests/register.mjs`
lets the app's modules load under Node). Test
what the owner sees — the rendered card, the frame a click sends — not the
presence of a helper.

A change to a screen that shows server data also proves it stays fresh: a
test delivers the change notice and a reconnect, and asserts the row changes
in place while scroll, loaded pages, and drafts stay.

A change that renders or fetches a collection also proves it at 5,000 items:
a test that feeds the surface that many rows and asserts the mounted row
count stays bounded and earlier pages are not fetched again, plus a capture
from an isolated instance seeded to that size. A reviewer sends back a
collection change that has no such evidence.
