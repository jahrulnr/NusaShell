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

## Verify

```sh
make test-web && make lint-web
```

Tests live in `tests/*.test.mjs` (Node's test runner; `tests/register.mjs`
lets the app's modules load under Node). Test
what the owner sees — the rendered card, the frame a click sends — not the
presence of a helper.
