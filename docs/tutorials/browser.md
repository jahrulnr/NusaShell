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

While the NusaShell Desktop app is open, it registers its own Chromium tabs with the Core as a lease, and every room's browser tools — including threads opened in the app — drive those tabs instead of the Chrome profile described above. The browser tools work the same way — open, navigate, snapshot, screenshot, and tab management — and screenshots arrive as PNG images. Each room keeps its own set of tabs, drawn inside the thread's Browser panel in the desktop window, shared between the desktop window, the web interface, and the CLI on the same Core.

The Desktop browser is lighter: the Browser panel shows Desktop's own tabs instead of a live view, and page input, console and eval, recordings, annotations, network routes, and login autofill are unavailable — those calls report "not implemented" while the lease is live. Addresses must be absolute `http`/`https` URLs without credentials. Tabs live in memory and close with the app, so nothing persists between launches. Closing Desktop — or a Core restart the app has not yet re-registered with — returns every room to the Core browser.

The app's own setup, the developer preview, and the bridge rules are in the [Electron README](https://github.com/jahrulnr/NusaShell/blob/master/desktop/electron/README.md)..
