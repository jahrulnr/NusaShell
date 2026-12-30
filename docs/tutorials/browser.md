# Use the built-in browser

NusaShell provides a browser session that conversations can use through browser tools. Each conversation has its own tab, and the web interface can show that tab while the agent is working.

![A conversation opening go.dev in its own browser tab while the side pane shows the live page](../assets/media/nusashell-browser.gif)

## Set up the browser

1. Open **Settings → Tools → Browser**.
2. Check which Chrome or Chromium executable NusaShell found. A browser counts only when it starts: one that was found and cannot start is named with the reason (missing libraries, or an archive that needs glibc on a musl system), never shown as installed.
3. If it is missing, use a browser install action that NusaShell can run, or run the commands shown for an administrator and press **Check again** — or follow the [browser CLI guide](../cli-guide.md#the-threads-browser-nusashell-browser). On RHEL-family systems chromium comes from EPEL: NusaShell names the repository and its commands, and adding it is yours to decide. On Debian the download installs the libraries it lacks through apt using its own `deb.deps` list; on Ubuntu the apt method is not offered (there apt's `chromium` is a snap stub), so the download is the way.
4. Start a conversation and open its **Browser** side pane.

The browser tool is available to model conversations through NusaShell's built-in MCP server. A chat contact who may browse gets a separate browser, which this pane does not show; see [who may talk to it](chat-channels.md#who-may-talk-to-it-and-how). ACP agents receive enabled MCP servers when a new agent session starts.

## Follow browser activity

The Browser pane shows the conversation's page. Use it to watch navigation and page changes while a browser-enabled runtime works. Use **Annotate** to mark elements or regions and attach them to your next message.

## Pages the agent starts

When a task starts a local web page — a dev server, for one — NusaShell opens it in the thread's browser tab by itself; on a wide window the Browser pane comes forward, on a narrow one a notice offers to open it. Keep working in that tab. A single document or image the task made opens the same way. The page stays as long as its server runs; when the server stops, the tab says so and **Reload** tries it again. Turn this off in Settings → Browser. A server that must outlive its command belongs in `exec_session`, not a foreground `exec`. The decision record is [ADR-0025](../adr/0025-agent-pages.md).

## Open a local file

Choose **Open in browser** on a file in the Files pane or in the file preview. The assistant does the same with `browser_open_file`. You both see one tab, and it refreshes when the file changes on disk.

Images, video, audio, PDF, Markdown, diagrams, and text show as they do in the preview. CSV and TSV files show as a table you can sort and search. An HTML file runs as a page: its scripts can read the other files in its folder, except dot files, and can reach the internet. Word, Excel, and PowerPoint files have no viewer yet; use **Download file** in the toolbar.

Choose **Edit** to change text, Markdown, diagrams, or CSV. NusaShell never overwrites a newer file: if it changed while you were editing, choose **Reload** or **Save a copy**.

The view ends when you close its tab or the thread's browser. After a restart, the start form offers the file again.

## Open an address or search

Type in the Browser address bar to find pages you visited in the current browser profile. Suggestions match words in the page title or URL, even out of order. Use the arrow keys and Enter to pick one. Press Enter without picking a suggestion to open a domain or IP directly, or to search Google for text such as `huggingface`.

For a Docker or intranet hostname with no dot, include `http://` or `https://`, for example `http://my-container:8080`. `localhost` works without a scheme. These rules also apply to the address field before you open your first tab, in both Web and Desktop.

## Hard reload

A site served with a long cache keeps showing old scripts and styles after you deploy a fix, because a normal reload still uses the browser's cache. Ask the agent to hard-reload the page: it calls `browser_reload` with `hard: true`, which fetches everything again, like Ctrl+Shift+R. You stay signed in — cookies and storage are not cleared. From a script, send `{"hard": true}` to `POST /api/conversations/{id}/browser/reload`.

## Find and zoom

Press **Ctrl+F** (**Cmd+F** on a Mac) while the Browser pane has the keyboard, or choose **Find in page** in its **⋯** menu. Matches are marked in the page as you type; **Enter** goes to the next one, **Shift+Enter** to the previous, and **Esc** closes the row and removes the marks. Text in form fields and embedded frames is not searched.

**Zoom** in the same menu makes the page 50% to 200% of its size. In the live view, press **Take over** first. Choosing a device brings it back to 100%.

## Right-click menu

In the NusaShell Desktop app, right-click a page for the menu you know from Chrome: open a link or image in a new tab, copy or save it, search the selected text on Google, go back, print, or inspect the page. Saving always asks where to put the file. Downloads that a page starts by itself stay blocked.

## Links that open a new tab

A link or button that opens a new window opens a tab in the Browser pane instead, and the pane switches to it. A link in a reply opens the same way — its own tab, with the tab strip showing that it is loading while the page is on its way, so a slow page never holds up the next link. If the page is already open in a tab, the link takes you to that tab. Sign-in windows work too: when one closes itself, you are back on the page that opened it. In the NusaShell Desktop app, a page can only do this right after you or an agent clicked in it, so pop-up ads stay closed.

## Troubleshooting

- **Browser unavailable:** check the executable path and browser status in **Settings → Tools → Browser**. A browser listed as unable to start says why; run the commands it shows as an administrator, then press **Check again**.
- **The agent does not use browser tools:** check that the browser MCP server is enabled for the runtime; ACP agents may need a fresh session after MCP settings change.
- **"This site can't be reached":** the Browser pane shows this when an address does not load, with the reason and Chromium's error code. Check the address, or start the server it points to, then press **Reload**. An agent that opens the address gets the same code.

See [adapters and tools](../adapters.md) for the built-in tool catalog.

## Desktop app

While the NusaShell Desktop app is open, it registers its own Chromium tabs with the Core as a lease, and every room's browser tools — including threads opened in the app — drive those tabs instead of the Chrome profile described above. The browser tools work the same way — open, navigate, snapshot, screenshot, tab management, history, reload, stop, device presets, page input (click, hover, type, keys, scroll, select, fill, wait), and the agent lock — and screenshots arrive as PNG images. Each room keeps its own set of tabs, drawn inside the thread's Browser panel in the desktop window, shared between the desktop window, the web interface, and the CLI on the same Core.

The Desktop browser is lighter: the Browser panel shows Desktop's own tabs instead of a live view. Console and eval, annotations, the network log, and the login vault all work — annotate marks the page in place: while annotate mode is on, hovering outlines the element under the pointer, a click picks it, and a drag picks a region, and the page does not receive those pointer events — a submitted login is offered for saving through the status read's `loginOffer` (answer it with `POST /api/conversations/{id}/browser/login-offer`), a saved login autofills through `POST …/browser/logins/{loginId}/autofill`, and `browser_vault_fill` fills the page's saved login without exposing the password; secret `[[env:NAME]]` references type and fill exactly as on the Core browser. Paste files, profile import, and the live view are unavailable — those calls report "not implemented" while the lease is live. An address without a scheme works as on the Core browser (`example.com` opens over `https://`, `localhost:3000` over `http://`); an address with credentials in it is refused. Tabs live in memory and close with the app, so nothing persists between launches. Closing Desktop — or a Core restart the app has not yet re-registered with — returns every room to the Core browser. When a page asks for an HTTP sign-in (Basic Auth), answer the prompt in the Browser panel once through the address bar's **Save login?** chip and its **Save login** popover button; after that, agents sign in to that site with `browser_vault_fill`.

Browser profiles work on Desktop tabs: a profile's cookies, storage, and logins are shared by every thread using it and persist in the Desktop data directory across restarts. The profile list, the per-thread switch (`PUT /api/conversations/{id}/browser/profile` — the tab reloads at the same address in the target profile), restart, and delete all answer under the lease, and a saved login belongs to the tab's profile. A profile's settings — user agent, locale, timezone, proxy, extensions, and header rules — apply when a tab of the profile opens, not to tabs already open. The limits: `exec`, `window`, and `args` are process-level and are not applied (they are reported in the profile's `notApplied`), extensions load only as unpacked directories holding a `manifest.json`, and a deleted profile's partition folder stays on disk — the next open of that name starts from empty storage.

### Certificates and sign-in

When a Desktop tab meets a certificate the shell does not trust — a self-signed site on your network, for example — the page shows the browser's own warning and the status read reports it as `certificate`. The Browser panel answers with a "Your connection is not private" card over the page — **Trust and reload** approves the certificate for the profile, host, and fingerprint it presented (the same host presenting a different certificate asks again), and **Dismiss** hides the card while the address bar's "Not secure" chip keeps the same action in its site-information popover. Answer the prompt with `POST /api/conversations/{id}/browser/certificate` (`{"host": "…", "trust": true}`); the tab does not reload on its own.

A page that asks for HTTP sign-in — the kind a browser answers with a username and password dialog — shows a sign-in card over the Browser panel's page area, and the status read reports the waiting prompt as `authPrompt`. Answer it with `POST /api/conversations/{id}/browser/auth`: `{"id": "…", "cancel": true}` declines and the server's own sign-in page shows, a saved login's `loginId` fills its stored credentials, and typed `username`/`password` answer directly — with `"save": true` the login is kept for that site, ready the next time the page asks.

The app's own setup, the developer preview, and the bridge rules are in the [Electron README](https://github.com/jahrulnr/NusaShell/blob/master/desktop/README.md)..
