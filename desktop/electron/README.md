# NusaShell Desktop (Electron)

The shell opens a loopback NusaShell Core: it attaches to a running instance
or starts one itself. `make -C desktop/electron dev` runs the development
shell; the desktop app does not bundle the Go executable.

## Which Core the shell uses

On launch the shell picks one of three backends:

- `NUSASHELL_ELECTRON_URL` set → that loopback URL, after a health probe.
- A healthy Core already answering at the default URL
  (`http://127.0.0.1:10994/`, or the port `NUSASHELL_ELECTRON_CORE_PORT`
  names) → attached, nothing spawned.
- Otherwise it spawns `<backend> serve --port <port>` itself. The backend
  resolves from `NUSASHELL_ELECTRON_BACKEND`, then `bin/nusashell` in a
  checkout, then the installed locations `nusashell serve install` uses.

Every path gets the desktop-native browser below: attached or spawned,
the shell runs one native bridge and registers it with whichever Core is
answering, so that Core's rooms — Web UI included — use these Chromium
tabs while the lease is live.

`NUSASHELL_ELECTRON_USER_DATA` relocates the shell's `userData` directory
for isolated runs. `NUSASHELL_ELECTRON_CORE_PORT` (integer 1–65535,
default 10994) moves the default Core URL — the probe, the spawned
`--port`, and the registration target match together — so a test or
development run never touches a live install; a malformed value fails
startup.

## Desktop-native browser

The shell runs **one** native browser per Electron run — a
`NativeBrowser` plus the loopback MCP bridge server — and registers it
with the running Core as a **lease**, whichever way the Core was reached:

- Every 5 s the shell reads `desktop-bridge.key` from the Core's data
  directory and `PUT`s the bridge's `/mcp` endpoint and this run's
  256-bit token to `/api/desktop/browser-bridge`. The lease lives 15 s
  after the last successful PUT; quitting the shell `DELETE`s it at once.
- A Core restart drops the lease; the next heartbeat re-registers, and
  the Core's rooms answer chromedp until then. An older Core that
  predates the route answers `404` — the shell logs that the Core does
  not support the bridge and native stays off until that Core restarts
  once on a current build.
- While a lease is live, **every** room's browser calls — Web UI,
  desktop window, channels, automations — route to these Chromium tabs,
  keyed by room, so each room keeps one browser state. Supported: open
  and navigate, snapshot, screenshot (PNG), tab list, tab select, tab
  close, and the room's close sweep. Everything else — input, evaluate,
  console, resize, emulate, profile, lock, annotate, network routes and
  init scripts, logins and vault, recording, live view — answers `501
  not_implemented` before any side effect.
- A live lease whose bridge calls fail answers fixed errors and never
  falls back to chromedp; lease expiry or release returns rooms to
  chromedp.

The contract is in
[Desktop native browser](../../docs/api/contract.md#desktop-native-browser).

The registration credential and the developer MCP token below are
distinct secrets; neither is logged. The bridge endpoint is logged once
as `native browser bridge: <url>` — the token never is.

## Native browser developer preview

Electron main hosts each native tab as a Chromium `WebContentsView`
placed over the Browser panel slot inside the desktop window, through a
private MCP bridge — the same bridge the
[Desktop-native browser](#desktop-native-browser) lease registers with
the Core. Every 100 ms the shell reads the slot element the web UI draws
— `[data-native-browser-slot]` with `data-conversation-id` and
`data-tab-id` — and shows only the matching tab's view; a missing or
covered slot hides them all. The shell installs no preload script and
exposes no contextBridge; the page is trusted only through the slot's
two data attributes. The main window's user agent carries
`NusaShellDesktop/<version>` so the web client can recognize the
desktop shell. While a lease is live the normal conversation `browser_*`
tools go to these tabs for every room; with no lease they use Core's
Chrome. No extra MCP server needs to be added in NusaShell Settings or
through `nusashell mcp add`.

Run the integration smoke from `desktop/electron` with an installed Electron
44.1.1 (for example, the binary under `node_modules/electron/dist` on Linux):

```sh
node tests/native-browser-smoke.mjs ./node_modules/electron/dist/electron
```

On headless Linux, run it under `xvfb-run -a`. The smoke launches the actual
Desktop shell with a temporary Electron user-data directory, a local page fixture,
and a fresh token. It does not use or modify your live Core. To include X11 window
captures, set `NUSASHELL_NATIVE_SMOKE_CAPTURE_DIR` to an existing directory outside
the checkout; that option requires `xdotool` and ImageMagick (`magick`).

`tests/desktop-native-e2e.mjs` is the fuller end-to-end: it builds Core,
launches an independent Core plus the real shell under Xvfb with a
scratch HOME and `NUSASHELL_ELECTRON_CORE_PORT`, and proves the lease
lifecycle — registration, the Core-wide native override with PNG
artifacts, the quit `DELETE`, chromedp fallback after quit and after
lease expiry — never touching a live install. Run it as
`node tests/desktop-native-e2e.mjs --electron /path/to/electron` (`--keep`
retains the evidence directory it prints).

### Private MCP contract (#296)

For manual development only, start the Electron executable with
`NUSASHELL_ELECTRON_BROWSER_MCP_TOKEN` set to a freshly generated 32-byte random
value encoded as 64 hex characters. When set, that value is used as the
bridge token instead of a random one — a development and test override,
not a second server. The shell prints the ephemeral
`http://127.0.0.1:<port>/mcp` URL as `native browser bridge: <url>`, not
the token. Use `Authorization: Bearer <token>` from a trusted local
client. The token grants access to every native room on that bridge, so
do not put it in renderer code, request URLs, configuration files, or
logs. Do not proxy or expose the port.

The bridge accepts stateless MCP `2025-06-18` over Streamable HTTP: `POST /mcp`
with `Content-Type: application/json` and `Accept: application/json,
text/event-stream`. Call `initialize`, send `notifications/initialized` (HTTP
202), then `tools/list` and `tools/call` with `MCP-Protocol-Version: 2025-06-18`.
There is no SSE stream and no MCP session ID. Requests with a browser `Origin`
header or a nonmatching `Host` are rejected. The listener and all native tabs
close with the shell.

| Tool suffix (`native_browser_…`) | Arguments | Result |
| --- | --- | --- |
| `open` | `roomId`, `url` | Open a new tab in the Browser panel slot; return `tabId`, `url`, `title` |
| `list` | `roomId` | `tabs` visible to that room |
| `navigate` | `roomId`, `tabId`, `url` | Navigate and return tab metadata |
| `show` | `roomId`, `tabId` | Focus and return tab metadata |
| `close` | `roomId`, `tabId` | `{ "closed": true }` |
| `snapshot` | `roomId`, `tabId` | Tab metadata plus `text` (main-frame accessibility tree) and `truncated` |
| `screenshot` | `roomId`, `tabId` | MCP `image` content, base64 `image/png` |

Other successes return JSON in `structuredContent` and a matching text block.
Tool errors return `isError` and a short code in the text block, for example
`tab_not_found` for an unknown, closed, or wrong-room tab. Navigation accepts only
HTTP(S) URLs without embedded credentials. Tabs in each room share an in-memory
browser session that is discarded when Desktop exits; other rooms and Core's UI
do not share it. Popups, downloads, and permission grants are disabled. The
preview does not expose arbitrary JavaScript/CDP, element references, Go browser
profiles, or an in-chat control for switching the browser backend.

Core reaches the bridge through the lease `PUT
/api/desktop/browser-bridge` — the endpoint and token travel in that
request's body, and room selection is the bridge's own `roomId` argument,
never a URL or executable path a client supplies. The
`X-NusaShell-MCP-Browser` and `X-NusaShell-App` headers still have no
effect.
