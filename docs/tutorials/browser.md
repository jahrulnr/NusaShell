# Use the built-in browser

NusaShell provides a browser session that conversations can use through browser tools. Each conversation has its own tab, and the web interface can show that tab while the agent is working.

![A conversation opening go.dev in its own browser tab while the side pane shows the live page](../assets/media/nusashell-browser.gif)

## Set up the browser

1. Open **Settings → Tools → Browser**.
2. Check which Chrome or Chromium executable NusaShell found.
3. If it is missing, use the browser install action or follow the [browser CLI guide](../cli-guide.md#the-threads-browser-nusashell-browser).
4. Start a conversation and open its **Browser** side pane.

The browser tool is available to model conversations through NusaShell's built-in MCP server. ACP agents receive enabled MCP servers when a new agent session starts.

## Follow browser activity

The Browser pane shows the conversation's page. Use it to watch navigation and page changes while a browser-enabled runtime works. Browser recordings and annotations can be attached to the conversation when those controls are available.

## Troubleshooting

- **Browser unavailable:** check the executable path and browser status in **Settings → Tools**.
- **The agent does not use browser tools:** check that the browser MCP server is enabled for the runtime; ACP agents may need a fresh session after MCP settings change.
- **The page fails to load:** try opening the URL in the browser pane first and inspect the browser console for page errors.

See [adapters and tools](../adapters.md) for the built-in tool catalog.

## Desktop app

While the NusaShell Desktop app is open, it registers its own Chromium tabs with the Core as a lease, and every room's browser tools — including threads opened in the app — drive those tabs instead of the Chrome profile described above. The browser tools work the same way — open, navigate, snapshot, screenshot, tab management, history, reload, stop, device presets, page input (click, hover, type, keys, scroll, select, fill, wait), and the agent lock — and screenshots arrive as PNG images. Each room keeps its own set of tabs, drawn inside the thread's Browser panel in the desktop window, shared between the desktop window, the web interface, and the CLI on the same Core.

The Desktop browser is lighter: the Browser panel shows Desktop's own tabs instead of a live view. Console and eval, annotations, the network log, recordings, and the login vault all work — annotate marks the page in place: while annotate mode is on, hovering outlines the element under the pointer, a click picks it, and a drag picks a region, and the page does not receive those pointer events — a submitted login is offered for saving through the status read's `loginOffer` (answer it with `POST /api/conversations/{id}/browser/login-offer`), a saved login autofills through `POST …/browser/logins/{loginId}/autofill`, and `browser_vault_fill` fills the page's saved login without exposing the password; secret `[[env:NAME]]` references type and fill exactly as on the Core browser. Paste files, profile import, and the live view are unavailable — those calls report "not implemented" while the lease is live. An address without a scheme works as on the Core browser (`example.com` opens over `https://`, `localhost:3000` over `http://`); an address with credentials in it is refused. Tabs live in memory and close with the app, so nothing persists between launches. Closing Desktop — or a Core restart the app has not yet re-registered with — returns every room to the Core browser. When a page asks for an HTTP sign-in (Basic Auth), answer the prompt in the Browser panel once through the address bar's **Save login?** chip and its **Save login** popover button; after that, agents sign in to that site with `browser_vault_fill`.

Browser profiles work on Desktop tabs: a profile's cookies, storage, and logins are shared by every thread using it and persist in the Desktop data directory across restarts. The profile list, the per-thread switch (`PUT /api/conversations/{id}/browser/profile` — the tab reloads at the same address in the target profile), restart, and delete all answer under the lease, and a saved login belongs to the tab's profile. A profile's settings — user agent, locale, timezone, proxy, extensions, and header rules — apply when a tab of the profile opens, not to tabs already open. The limits: `exec`, `window`, and `args` are process-level and are not applied (they are reported in the profile's `notApplied`), extensions load only as unpacked directories holding a `manifest.json`, and a deleted profile's partition folder stays on disk — the next open of that name starts from empty storage.

Recordings work on Desktop tabs: `POST /api/conversations/{id}/recording/start`, `…/pause`, `…/resume`, and `…/stop` drive them, every live tab records as its own bundle, and the status read reports the live one as `recording {id, status}`. The capture keeps the same files and controls as the Core browser but knows less: downloads are not recorded, the events just before a page unload can be lost, network lines lack document and initiator detail plus precise timing, and navigate events carry the URL only.

### Certificates and sign-in

When a Desktop tab meets a certificate the shell does not trust — a self-signed site on your network, for example — the page shows the browser's own warning and the status read reports it as `certificate`. The Browser panel answers with a "Your connection is not private" card over the page — **Trust and reload** approves the certificate for the profile, host, and fingerprint it presented (the same host presenting a different certificate asks again), and **Dismiss** hides the card while the address bar's "Not secure" chip keeps the same action in its site-information popover. Answer the prompt with `POST /api/conversations/{id}/browser/certificate` (`{"host": "…", "trust": true}`); the tab does not reload on its own.

A page that asks for HTTP sign-in — the kind a browser answers with a username and password dialog — shows a sign-in card over the Browser panel's page area, and the status read reports the waiting prompt as `authPrompt`. Answer it with `POST /api/conversations/{id}/browser/auth`: `{"id": "…", "cancel": true}` declines and the server's own sign-in page shows, a saved login's `loginId` fills its stored credentials, and typed `username`/`password` answer directly — with `"save": true` the login is kept for that site, ready the next time the page asks.

The app's own setup, the developer preview, and the bridge rules are in the [Electron README](https://github.com/jahrulnr/NusaShell/blob/master/desktop/electron/README.md)..
