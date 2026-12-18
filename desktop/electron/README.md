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

Only the spawn path gets the desktop-native browser below: the private
bridge, the per-spawn token, and the WebSocket admission header all exist
for the child this run created. Attaching to a running Core — including
the EADDRINUSE race where another Core wins the bind — starts no bridge
and injects no header, so that Core's threads keep using its Chrome.

`NUSASHELL_ELECTRON_USER_DATA` relocates the shell's `userData` directory
for isolated runs. `NUSASHELL_ELECTRON_CORE_PORT` (integer 1–65535,
default 10994) moves the default Core URL — the probe, the spawned
`--port`, and the admission header's origin match together — so a test or
development run never touches a live install; a malformed value fails
startup.

## Desktop-native browser rooms

When the shell spawns its Core it also starts a private native-browser
bridge — a `NativeBrowser` plus the loopback MCP server — **before** the
child exists, and hands the child two variables in its environment only:
`NUSASHELL_NATIVE_BROWSER_ENDPOINT` (the bridge's `/mcp` URL) and
`NUSASHELL_NATIVE_BROWSER_TOKEN` (a fresh `crypto.randomBytes(32)` hex
secret per spawn). They never appear in argv, the renderer, preload, or
logs, and a spawn failure or attach fallback releases the bridge and
injects nothing.

Core validates the pair at startup: both or neither, the token must be 64
lowercase hex characters, the endpoint must be
`http://127.0.0.1:<port>/mcp`, and the bridge must answer the MCP
handshake — any violation stops `serve` with an error naming the variable,
never the value.

One `session.defaultSession.webRequest.onBeforeSendHeaders` listener —
installed from exactly one place, and only while a spawned Core is in use —
adds `X-NusaShell-Desktop-Token: <token>` to WebSocket upgrades whose URL
origin is exactly the spawned Core's and whose path is exactly `/api/ws`.
Every other request passes through with its headers preserved, and any
case-variant copy of the header a page might smuggle is stripped first.
The listener and the secret are removed on quit or window close; the
bridge and browser close with them.

A `/api/ws` client presenting that token becomes a *desktop client* in
Core: every turn it admits binds its conversation room to the shell's own
Chromium windows, and that room's browser surface answers from the bridge
instead of chromedp — see
[Desktop-native browser rooms](../../docs/api/contract.md#desktop-native-browser-rooms)
for the supported/`501` split. Rooms admitted without the header — the
plain web UI on the same Core, `nusashell` CLI, other devices — keep the
Core browser.

The bridge token and the developer MCP token below are distinct secrets;
neither is logged.

## Native browser developer preview

Electron main can host a Chromium `WebContentsView` in a separate native
window through a private MCP bridge. Two independent servers exist: the
spawned-Core bridge above, which Core consumes through the injected env
pair, and the opt-in developer MCP below, which has its own token and its
own `NativeBrowser` instance. The normal conversation `browser_*` tools go
to whichever backend the room is bound to. No extra MCP server needs to be
added in NusaShell Settings or through `nusashell mcp add`.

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

`tests/desktop-native-e2e.mjs` is the fuller end-to-end for the spawned-Core
path: it builds Core, launches the real shell under Xvfb with a scratch HOME
and `NUSASHELL_ELECTRON_CORE_PORT`, and proves env injection, the `/api/ws`
desktop token, native-bound turns with PNG artifacts, chromedp rooms, the
`403 forbidden_client` refusal, room isolation, and the dead-bridge `503` —
never touching a live install. Run it as
`node tests/desktop-native-e2e.mjs --electron /path/to/electron` (`--keep`
retains the evidence directory it prints).

### Private MCP contract (#296)

For manual development only, start the Electron executable with
`NUSASHELL_ELECTRON_BROWSER_MCP_TOKEN` set to a freshly generated 32-byte random
value encoded as 64 hex characters. The shell prints the ephemeral
`http://127.0.0.1:<port>/mcp` URL, not the token. Use `Authorization: Bearer
<token>` from a trusted local client. The token grants access to every native room
on that bridge, so do not put it in renderer code, request URLs, configuration
files, or logs. Do not proxy or expose the port.

The bridge accepts stateless MCP `2025-06-18` over Streamable HTTP: `POST /mcp`
with `Content-Type: application/json` and `Accept: application/json,
text/event-stream`. Call `initialize`, send `notifications/initialized` (HTTP
202), then `tools/list` and `tools/call` with `MCP-Protocol-Version: 2025-06-18`.
There is no SSE stream and no MCP session ID. Requests with a browser `Origin`
header or a nonmatching `Host` are rejected. The listener and all native tabs
close with the shell.

| Tool suffix (`native_browser_…`) | Arguments | Result |
| --- | --- | --- |
| `open` | `roomId`, `url` | Open a new window; return `tabId`, `url`, `title` |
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

Core reaches its spawned bridge through
`NUSASHELL_NATIVE_BROWSER_ENDPOINT` / `NUSASHELL_NATIVE_BROWSER_TOKEN`, and
room selection is the per-spawn WebSocket admission token — not a URL or
executable path a client supplies. The `X-NusaShell-MCP-Browser` and
`X-NusaShell-App` headers still have no effect.
