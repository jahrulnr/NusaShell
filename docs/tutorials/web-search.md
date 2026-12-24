# Let threads use the web

Three tools do the work: **`web_search`** finds pages, **`web_fetch`** reads one, and **`web_search_media`** finds licensed media — images, audio, and video — returning links and metadata, never the files themselves. All are offered to every thread when web search is on; where `web_search` and `web_fetch` get their answers is a single choice in **Settings → Web search**, while `web_search_media` always uses the built-in metasearch. With Serper enabled and a key stored, threads are also offered **`web_search_products`** for shopping offers and **`web_search_places`** for businesses — each call spends Serper credits.

## Choose who searches

**Where searches run** has four backends:

- **Automatic** — a thread on a provider that has its own web search uses it; every other thread uses the built-in metasearch.
- **Built-in metasearch** — every thread searches through the sources below, whatever provider it runs on.
- **One provider** — every thread searches through the provider you pick, when it has web search; otherwise the metasearch answers.
- **An agent** — every thread asks the ACP agent you pick to search with its own web tools and answer with a cited summary. Details below.

**Let threads use the web** turns the whole thing off for new turns; existing threads stop receiving the web tools.

## Sources and limits

Under **Sources**, the built-in metasearch asks every active source at once and merges what they find. Each source has a toggle; some are always on and need no key, others need a key before they can be switched on. Tavily's switch offers a third state: **auto** joins the search whenever a key resolves, and **off** vetoes it even with a key. The media sources follow the same rule: Openverse, Wikimedia Commons, and Internet Archive are always on and need no key, while Pixabay, Pexels, and YouTube need a key — storing one switches them on. YouTube with no key of its own borrows the Google Cloud key while that source is on; a dedicated YouTube key always wins. The Google Cloud key is one credential for the Developer Knowledge, Books, and Fact Check opt-in sources and that YouTube fallback — enable the APIs in the key's Google Cloud project first. Keys live in the vault — the page shows whether a key is set, never the key. Every keyed source links to the provider's page that creates or manages its key.

An enabled Serper source does more than join the page search: it also registers the opt-in `serpernews` and `serperscholar` sources, a Serper image/video media source, and the product and place tools. Those run only when a thread asks for them by name, so ordinary searches spend no extra Serper credits — the Serper media results carry no licence information, so check before reuse.

**Limits** holds the numbers a search lives within: results per search, timeout per source, how much page text a fetch keeps, the largest download it accepts, and the user agent it presents. For media search this limit does not apply — `web_search_media` pages its own results, up to 20 per kind per page (5 by default), with `page` for the next ones.

**Try it** runs one search, fetch, or media search with the current settings, so you can check a new key or a new backend without opening a thread.

## The agent backend

With **An agent**, each search opens a fresh session of the agent you choose — Codex, Claude Code, Gemini, any configured ACP agent with web tools of its own — asks it the question, and takes back a summary that ends in a cited **Sources** list. Instead of a ranked list of links, you get an answer with the pages it stands on.

- **Choose model and options** picks the agent's model, reasoning effort, mode, and any other session option, using the same picker as agent defaults. Without a mode pick it runs in the agent's read-only mode when the agent offers one (`read-only`, `ask`, or `plan`).
- Each search runs in an empty `<storage>/websearch` folder, with no MCP servers, no thread history, and no owner profile — an agent answering a search sees the question, not your work.
- Permission requests are allowed only for reading, searching, and fetching, whatever the agent's own policy says.
- An answer that cites no page, an agent failure, or a timeout falls back to the built-in metasearch, and the result says so: `backendFallback` names the reason.
- `web_fetch`, `web_search_media`, `web_search_products`, and `web_search_places` always stay on the metasearch, even on this backend.

The agent backend costs an agent turn per search. It pays off when the provider you run has no web tool of its own and you want answers rather than links — or when the agent's own search is better than the sources you have keys for.

## Media search

`web_search_media` asks the licensed-media sources — Openverse, Wikimedia Commons, and Internet Archive always; Pixabay, Pexels, and YouTube once keyed — for images, audio, and video matching a query, and a thread can narrow the ask to one or more kinds or named sources. Each result links to the page the media lives on, may carry a direct file link (`mediaUrl`) and a preview (`thumbnailUrl`), names its kind, lists the sources that found it, and carries ready-made `attribution` plus `licenseKind`/`licenseRaw`/`licenseUrl` fields. Results come 5 per kind per page by default (at most 20), and `page` asks for the next ones. Show the attribution with any use of the media and check the licence before reuse — the tool itself never downloads the file, and a YouTube result is openly licensed only when its `licenseKind` is `cc-by`.

## Product and place search

`web_search_products` returns shopping offers — title, merchant, price, rating, image — and `web_search_places` returns businesses — name, address, phone, rating, and a Google Maps link. Both ask Serper, so every call spends credits: a thread should reach for them only when the question is actually about products or places, and name the area in a places query ("coffee in Bandung"). Prices are a snapshot — the shop's own page decides before relying on one.

## Related guides

- [Use an ACP agent](use-an-agent.md)
- [Connect a model](connect-a-model.md)
- [Schedule automations](automations.md)
