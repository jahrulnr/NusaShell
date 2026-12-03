# Let threads use the web

Two tools do the work: **`web_search`** finds pages, **`web_fetch`** reads one. Both are offered to every thread when web search is on, and where they get their answers is a single choice in **Settings → Web search**.

## Choose who searches

**Where searches run** has four backends:

- **Automatic** — a thread on a provider that has its own web search uses it; every other thread uses the built-in metasearch.
- **Built-in metasearch** — every thread searches through the sources below, whatever provider it runs on.
- **One provider** — every thread searches through the provider you pick, when it has web search; otherwise the metasearch answers.
- **An agent** — every thread asks the ACP agent you pick to search with its own web tools and answer with a cited summary. Details below.

**Let threads use the web** turns the whole thing off for new turns; existing threads stop receiving the two tools.

## Sources and limits

Under **Sources**, the built-in metasearch asks every active source at once and merges what they find. Each source has a toggle; some are always on and need no key, others need a key before they can be switched on. Keys live in the vault — the page shows whether a key is set, never the key.

**Limits** holds the numbers a search lives within: results per search, timeout per source, how much page text a fetch keeps, the largest download it accepts, and the user agent it presents.

**Try it** runs one search and one fetch with the current settings, so you can check a new key or a new backend without opening a thread.

## The agent backend

With **An agent**, each search opens a fresh session of the agent you choose — Codex, Claude Code, Gemini, any configured ACP agent with web tools of its own — asks it the question, and takes back a summary that ends in a cited **Sources** list. Instead of a ranked list of links, you get an answer with the pages it stands on.

- **Choose model and options** picks the agent's model, reasoning effort, mode, and any other session option, using the same picker as agent defaults. Without a mode pick it runs in the agent's read-only mode when the agent offers one (`read-only`, `ask`, or `plan`).
- Each search runs in an empty `<storage>/websearch` folder, with no MCP servers, no thread history, and no owner profile — an agent answering a search sees the question, not your work.
- Permission requests are allowed only for reading, searching, and fetching, whatever the agent's own policy says.
- An answer that cites no page, an agent failure, or a timeout falls back to the built-in metasearch, and the result says so: `backendFallback` names the reason.
- `web_fetch` always stays on the metasearch, even on this backend.

The agent backend costs an agent turn per search. It pays off when the provider you run has no web tool of its own and you want answers rather than links — or when the agent's own search is better than the sources you have keys for.

## Related guides

- [Use an ACP agent](use-an-agent.md)
- [Connect a model](connect-a-model.md)
- [Schedule automations](automations.md)
