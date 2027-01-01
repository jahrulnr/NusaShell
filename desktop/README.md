# NusaShell Desktop (Electron)

The shell opens a loopback NusaShell Core: it attaches to a running instance
or starts one itself. `make -C desktop dev` runs the development
shell; the desktop app does not bundle the Go executable.

## Which Core the shell uses

On launch the shell picks one of three backends:

- `NUSASHELL_ELECTRON_URL` set → that loopback URL, after a health probe.
- A healthy Core already answering at the default URL
  (`http://127.0.0.1:10994/`, or the port `NUSASHELL_ELECTRON_CORE_PORT`
  names) → attached, nothing spawned.
- Otherwise, in a packaged app, it runs the installed Core's own service
  once (`<backend> serve start`) and waits for the URL — Desktop never
  owns Core as a child, so closing the app leaves Core running, and the
  same startup fires `<backend> serve shortcut` once to re-sync the
  NusaShell launcher entry. In development it still spawns
  `<backend> serve --port <port>` as a child. The backend resolves from
  `NUSASHELL_ELECTRON_BACKEND`, then `bin/nusashell` in a checkout, then
  the installed locations `nusashell serve install` uses.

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

## Releases

The Desktop version lives in this package's `package.json`. Releases are
cut by `.github/workflows/desktop.yml` on tags named `desktop-vX.Y.Z`,
completely separate from Core's bare `X.Y.Z` tags and its changelog. To
release: bump `version` here, move the `[Unreleased]` notes in
`CHANGELOG.md` into a dated `## [x.y.z] - YYYY-MM-DD` section, and merge
to master — the workflow builds Linux (AppImage, deb), Windows (nsis,
zip), and macOS (dmg, zip, unsigned), and publishes a GitHub release
that is never marked "latest", so Core's installer and `nusashell
update` keep following Core releases, which are independent and
unaffected.

`scripts/install.sh` offers this package on Linux amd64 graphical
sessions. Where `dpkg` and `apt-get` exist, it adds the NusaShell APT
repository after Core
(`deb [arch=amd64 signed-by=/usr/share/keyrings/nusashell.gpg]
https://jahrulnr.github.io/NusaShell/apt stable main`) and installs
`nusashell-desktop` through `apt`, so `sudo apt update && sudo apt
upgrade` keeps it current. Remove it with `sudo apt remove
nusashell-desktop`, `sudo rm /etc/apt/sources.list.d/nusashell.list
/usr/share/keyrings/nusashell.gpg`, then `nusashell serve shortcut`.
On other Linux systems with glibc it unpacks the newest release's
AppImage into `~/.local/share/nusashell-desktop` for the current user, so
it needs neither root nor FUSE, and adds a `nusashell-desktop` menu entry.
Running the installer again updates it; the [CLI guide](../docs/cli-guide.md)
has the removal commands.
`scripts/install.ps1` does the same on Windows x64 desktop sessions with
the `NusaShell-Desktop-<version>-win-x64.exe` NSIS installer (per-user,
run with `/S`). `--desktop`/`--no-desktop` (`-Desktop`/`-NoDesktop` on
Windows) choose explicitly. On macOS, `scripts/install.sh` unpacks the
newest release's `NusaShell-Desktop-<version>-mac-<arm64|x64>.zip` into
`~/Applications/NusaShell.app` when run in a login session. The mac build
is ad-hoc signed (`identity: "-"`, no notarization), so a `.dmg` opened
from a browser download needs System Settings → Privacy & Security →
Open Anyway once; the installer and the in-app update are not
quarantined. On Windows and macOS, Core's Settings → About updates
Desktop. Installing Desktop also hands the `NusaShell`
launcher entry to Desktop: Core's `serve install` and `nusashell serve
shortcut` remove the WebUI entry while Desktop is installed, and
`nusashell serve shortcut` restores it once Desktop is gone.

## Desktop-native browser

Primary-click an external HTTP(S) link in the app or terminal to open it
in the thread’s **Browser** pane. The app shows the destination on hover.
If the pane cannot open it, the app shows an error instead of launching
your OS browser. Modified clicks and `mailto:` keep their usual behavior.
Core opened in an ordinary browser is unchanged.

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
  keyed by room, so each room keeps one browser state. The bridge serves
  the twenty-nine typed primitives of the private MCP contract below —
  tab lifecycle, navigation and history, live page state, JavaScript
  evaluate, pointer/keyboard/text input, device emulation, profile
  partitions and identity, and PNG/JPEG screenshots — and Core maps its
  browser operations onto them. Operations the bridge has no primitive
  for still answer `501 not_implemented` before any side effect.
- A live lease whose bridge calls fail answers fixed errors and never
  falls back to chromedp; lease expiry or release returns rooms to
  chromedp.

The contract is in
[Desktop native browser](../docs/api/contract.md#desktop-native-browser).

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
`data-tab-id` — and shows only the matching tab's view; a missing slot
hides them all. A native view paints above every DOM element, so a slot
that a menu, popover, or dialog covers hides the view too — after the
shell has captured the page and painted that still as the slot's
background, so the page stays in sight behind the overlay. The still goes
away once the view is back. A tab the panel does not show lives in the
*stash*, one window the shell creates hidden and never shows: it gives the
page a real size (1280×800 until the panel has placed it) and lets a
screenshot draw with the panel closed, the window minimized, or the window
hidden behind the pet. A page in the stash keeps running and drawing at full
speed, as it would in front of you. The stash goes away with the main window.
The shell's preload exposes only
`window.nusashellDesktop.windowControl(action)`; the page is still
trusted for the native slot only through the slot's two data attributes.
The main window's user agent carries
`NusaShellDesktop/<version>` so the web client can recognize the
desktop shell. While a lease is live the normal conversation `browser_*`
tools go to these tabs for every room; with no lease they use Core's
Chrome. No extra MCP server needs to be added in NusaShell Settings or
through `nusashell mcp add`.

Run the integration smoke from `desktop` with an installed Electron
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

### Private MCP contract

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

Every tab-scoped tool takes `roomId` and `tabId`; every tool that returns a
page reports `page` = `{ url (≤4096), title (≤512), width, height,
loading }`, where `width`/`height` are the tab's CSS-pixel layout viewport.
A page-carrying response also carries `certificate` = `{ host, code }` as a
sibling of `page` while an untrusted certificate is pending on the tab, and
`authPrompt` = `{ id, origin, realm }` while a sign-in prompt is open —
each absent otherwise, and the certificate's fingerprint and the prompt's
callback never leave the shell.

| Tool suffix (`native_browser_…`) | Arguments | Result |
| --- | --- | --- |
| `open` | `roomId`, `profile` (`[A-Za-z0-9_-]{1,64}`) | `{ tabId, page }` — new blank tab (`about:blank`) in the Browser panel slot, in the profile's persistent partition; `navigate` loads its first page |
| `list` | `roomId` | `{ tabs: [{ tabId, page, openerId? }] }` visible to that room; `openerId` names the tab whose page opened this one |
| `show` | `roomId`, `tabId` | `{ page }` — focus when displayed |
| `close` | `roomId`, `tabId` | `{ "closed": true }` |
| `state` | `roomId`, `tabId` | `{ page }` — live read, bounded 2 s |
| `navigate` | `roomId`, `tabId`, `url` | `{ page }` |
| `history` | `roomId`, `tabId`, `delta` (`-1` or `1`) | `{ page }` |
| `reload` | `roomId`, `tabId`, `hard`, `wait` | `{ page }` — `hard` bypasses the browser cache; `wait` answers once the page has loaded and fails as `navigate` does, otherwise the call answers at once. In a tab whose first page never opened, it loads the address last asked for |
| `stop` | `roomId`, `tabId` | `{ page }` — also closes an open sign-in prompt |
| `evaluate` | `roomId`, `tabId`, `expression` (1–65536), `awaitPromise`, `live` | `{ value }` — `live` skips the busy/loading gates for read-only programs |
| `add_init_script` | `roomId`, `tabId`, `source` (1–131072), `runImmediately` | `{ identifier }` (1–128) — document-start script; `runImmediately` also evaluates it now |
| `remove_init_script` | `roomId`, `tabId`, `identifier` (1–128) | `{ removed }` — `false` for an identifier the tab does not hold |
| `net_drain` | `roomId`, `tabId`, `after` (0–2^53−1), `limit` (1–500) | `{ events, last, dropped }` — network events with `seq > after`, oldest first |
| `nav_drain` | `roomId`, `tabId`, `after` (0–2^53−1), `limit` (1–500) | `{ events, last, dropped }` — main-frame navigations, in-page moves, and finished loads (`navigate`/`loaded` kinds) with `seq > after`, oldest first |
| `mouse` | `roomId`, `tabId`, `type` (`move`/`press`/`release`), `x`, `y`, `button`, `clickCount` (1–3) | `{ page }` |
| `wheel` | `roomId`, `tabId`, `x`, `y`, `deltaX`, `deltaY` (−10000–10000) | `{ page }` |
| `key_event` | `roomId`, `tabId`, `type` (`keyDown`/`keyUp`/`char`), `key`, `code`, `text`, `windowsVirtualKeyCode`, `modifiers` | `{ page }` |
| `insert_text` | `roomId`, `tabId`, `text` (1–65536) | `{ page }` |
| `device` | `roomId`, `tabId`, `width`, `height`, `dpr`, `mobile`, `touch`, `userAgent` (`""` = real UA), `responsive` | `{ page }` — a later `identity` user agent wins over this one until `device` runs again (last write wins) |
| `profile_apply` | `roomId`, `tabId`, `proxy` (≤512, `""` = direct), `extensions` (≤16 absolute paths) | `{ applied, notApplied }` — proxy plus unpacked extension dirs loaded into the tab's profile partition; non-directory or manifest-less paths are reported, not loaded |
| `identity` | `roomId`, `tabId`, `userAgent` (≤512, `""` = real UA), `locale` (≤64, `""` = default), `timezone` (≤64, `""` = default) | `{ page }` — per-tab Emulation overrides; last UA write wins against `device`, Core decides precedence |
| `profile_clear` | `profile` | `{ "cleared": true }` — wipes the named profile partition's cookies, storage, and cache for every tab sharing it, open or not; the partition folder stays on disk |
| `screenshot` | `roomId`, `tabId`, `format` (`png`/`jpeg`) | MCP `image` content, base64, quality 75 for JPEG; a tab the panel does not show is captured in the stash, at its device size, within 15 s |
| `fetch_enable` | `roomId`, `tabId`, `responseStage` | `{ "enabled": true }` — Fetch-domain pauses on every request, plus responses when `responseStage` |
| `fetch_disable` | `roomId`, `tabId` | `{ "enabled": false }` — queued pauses continue unchanged, and later requests pass through without reaching Core |
| `fetch_wait` | `roomId`, `tabId`, `timeoutMs` (0–1000) | `{ request }` — oldest unanswered pause or `null`; one waiter per tab. Request `headers` is an object, `responseHeaders` a list of `{ name, value }`; both are whole, but Chromium leaves `Set-Cookie` out and stores the cookies itself |
| `fetch_answer` | `roomId`, `tabId`, `requestId`, `action` (`fulfill`/`fail`/`continue`/`continueResponse`), `url?`, `headers?`, `status?`, `responseHeaders?`, `bodyBase64?`, `errorReason?` | `{ "answered": boolean }` — `false` for a stale or unknown requestId. `headers` is an object, `responseHeaders` a list of `{ name, value }`; `continueResponse` without it leaves the response as it came |
| `trust_certificate` | `roomId`, `tabId`, `host` (≤253) | `{ "trusted": true }` — records the pending untrusted certificate's host+fingerprint in the profile's trust file (`browser-trust/<profile>.json` under the shell's user data); no reload |
| `auth_answer` | `roomId`, `tabId`, `id`, `cancel`, `username` (≤256), `password` (≤1024) | `{ "answered": true }` — answers the tab's open sign-in prompt; `cancel` declines it and needs no `username` or `password`, any other answer needs both; a stale `id` is `no_auth_prompt` |

Other successes return JSON in `structuredContent` and a matching text block.
Tool errors return `isError` and a short code in the text block. Codes:
`tab_not_found` (unknown, closed, or wrong-room tab), `tab_busy` (the tab is
mid-operation or a second debugger attach), `tab_hidden` (mouse, wheel,
key_event, and insert_text on a tab the Browser panel does not show),
`page_timeout`,
`navigation_failed`, `certificate_untrusted` (a load failed on a
certificate the profile does not trust; the pending `{host, code}` stays
on the tab until `trust_certificate` or the next navigation),
`no_auth_prompt` (`auth_answer` named a prompt that is no longer open),
`js_exception` (evaluate threw; first line ≤160 chars),
`no_history_entry`, `capture_failed`, `capture_too_large` (>4 MiB),
`invalid_arguments` (schema violation; no side effect), `browser_failed`
(unexpected), plus the lifecycle codes `unsupported_url`,
`browser_unavailable`, `tab_limit`, `profile_limit` (32 profile
partitions), `proxy_failed`, and `extension_failed`. Argument schemas are
enforced strictly: every declared property is required and unknown keys are
rejected. Navigation accepts only HTTP(S) URLs without embedded credentials.
Every tab opens in a persistent partition `persist:nusashell-profile-<profile>`
shared by all rooms using that profile — cookies and storage survive Desktop
restarts, and Core's UI does not share them. A page's
popup becomes a tab of the same room and profile when the owner or an agent
clicked or pressed a key in the page within the last 5 s, one popup per click;
any other popup is refused. It keeps `window.opener` and starts with its
opener's device, identity, and init scripts; a script can miss its first
document. A page's `alert`, `confirm`, and `prompt` are dismissed. Standard copy
buttons can write text to the clipboard without a prompt. Sites ask before
using the microphone or camera. Those approvals are scoped to the site and
browser profile until Desktop exits; macOS can also
ask for system consent. WebUSB, WebHID, and Web Serial open a picker so the
owner chooses the device. Web Serial is available only from the top-level
page. Screen sharing and Web Bluetooth are not available in Desktop tabs.
Downloads are refused unless the owner saves one from the tab's right-click
menu. The bridge exposes typed primitives
only — no raw CDP passthrough, no element references, no Go browser profile
settings beyond the proxy/extension/identity primitives above, and no
in-chat control for switching the browser backend.

Core reaches the bridge through the lease `PUT
/api/desktop/browser-bridge` — the endpoint and token travel in that
request's body, and room selection is the bridge's own `roomId` argument,
never a URL or executable path a client supplies. The
`X-NusaShell-MCP-Browser` and `X-NusaShell-App` headers still have no
effect.

## Window controls

The window runs with `frame: false` on every platform, so the page draws
its own chrome: each page header's right edge carries the window controls
— a card group with three buttons, Minimize, Maximize, Close
(`-webkit-app-region: no-drag`) — and the header row itself is the window
drag region (`-webkit-app-region: drag`, with interactive descendants
opted out). Maximize toggles: it maximizes a window that is not maximized
and restores one that is; it is not fullscreen. The buttons reach main
only through the preload's `window.nusashellDesktop.windowControl(action)`,
where `action` is allowlisted to those three names in
`src/window-controls.cjs`, and they render only where that API exists —
a plain browser keeps the header's empty slot and never sees them.

A link that opens a new window stays hidden until its page arrives. If
the address is a download, only the Save dialog appears and the window
closes by itself.

## Tray

The shell adds a status-tray indicator (`Tray` in `src/main.cjs`, menu
template in `src/tray.cjs`) with these items: Show app, Open NusaBoss, New
thread, Show pet (a checkbox, only where the pet can run), Restart, Quit. Show app and a double-click restore, show, and
focus the window; Open NusaBoss and New thread do the same and then load
`#/boss` or `#/` — the web app resolves `#/boss` to the resident
assistant's room, or to Settings → Boss when it is off. The menu is
attached with `setContextMenu` on every platform: Linux opens it on a
single click itself, while Windows and macOS pop it on the tray `click`
event. The icon is `appicon/nusashell.png` in development and
`tray-icon.png` from `extraResources` when packaged; creation failure is
logged and the app continues without a tray.

Closing the main window hides it and leaves the app in the tray, on every
system. Show app, a double-click, or starting NusaShell again brings the
window back, and Quit ends the app. Only when neither a tray nor the pet is
there does closing the window quit.

Restart relaunches the whole shell: `restartDesktop` runs the same quit
teardown — releasing the bridge lease, closing the bridge and native
browser, and stopping the backend — before `app.relaunch()` and
`app.exit(0)`. Only a development run owns a Core child to stop; a
packaged app attached to the Core service, so Quit and Restart leave
Core running, exactly like quit.

## Desktop pet

`src/pets/` is the companion: an animated pet on the desktop that shows
when threads work, with a chat popup beside it. It is off until the owner
turns it on in Settings → Desktop pet or in the tray.

- **Where it runs.** Windows, macOS, and Linux on X11 (`petsSupported`).
  Native Wayland gives a window neither a position nor an outline of its
  own, so the tray item is absent there and the Settings page says so. The
  macOS paths have never run on a Mac.
- **Click-through is the window's shape.** `pet.js` reports the outline of
  the current animation and `companion.cjs` cuts the window to it with
  `BrowserWindow.setShape`. Outside that outline the window does not exist
  for the pointer. `setIgnoreMouseEvents(true, { forward: true })` is not a
  substitute on X11: it swallows presses on transparent pixels. Without a
  compositor, transparent pixels inside the outline draw black.
- **macOS has no `setShape`.** There main checks the cursor against the
  same outline every 30 ms and turns `setIgnoreMouseEvents` on or off. The
  window is a panel, so a click on it leaves the app in front where it is;
  the chat popup and the main window ask for the focus themselves.
- **Activity.** Main holds one `/api/ws` socket and reads only
  `conversation.activity`: thinking while any turn is live, then a
  six-second reaction to one that finished or failed. A turn the owner
  stops also ends as `failed`. Automation and event turns do not move it.
- **The popup** is the web app itself in a second window, 376×640 until
  resized, on the shell's session and without the preload. A click on the
  pet toggles it, and opens the thread the bubble is about; a double-click
  opens the main window. The pet stays when the main window is closed.
- **Pets** are folders with a `pet.json` and one WebP sheet of 192×208
  cells, ChatGPT desktop's format: version 2 (1536×2288) or 3 (1536×3536).
  `src/pets/robot/` is built in. Settings copies others from
  `$CODEX_HOME/pets` (default `~/.codex/pets`) and the older `avatars/`
  into `pets/` under the shell's `userData`; `pet.json` beside it holds the
  choice, the position, and the popup size.

`tests/desktop-pet-e2e.mjs` drives all of it with a real pointer against an
isolated Core and FakeAgents; its header has the command.
