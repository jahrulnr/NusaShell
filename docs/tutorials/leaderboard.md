# See how your models rank

The **Leaderboard** page — the sidebar item above Telemetry — shows how the models you configured score on **LMArena**, the public chat arena: each model gets an Elo rating, and NusaShell fetches the leaderboard once, caches the snapshot locally, and sorts your models into tiers by rating. Every verdict on the page is the server's answer, with the reason it gave.

## The two tabs

**My models** lists each configured model's effort rows as one flat list, highest rating first. When the provider catalog declares supported efforts for a model, the page shows one row per effort because LMArena scores each effort separately. Each row shows the provider's mark, the model name with "by {provider}" under it, and on the right its LMArena rating with the confidence interval and vote count as display text, and a tier badge, plus the upstream name the verdict matched when there is one. The search box matches every word you type against the model and provider names. Rows no benchmark entry resolves — no match, an ambiguous candidate set, or a pinned name missing from the fetch — sit under **No LMArena rating** with a count and the reason; **Show** opens the list, and an ambiguous row expands to list its candidates, which are never picked for you. A model you overrode in config carries an override badge.

**My models** also lets you filter by **Tier** — a row of chips under the title: All, Frontier, Mid, or Small. Pick one to list only the models in that tier, including a model without a rating that you placed there with an override; **All** clears the filter.

**LMArena** lists every upstream row a page at a time; **Show more** loads the next page. Search by model name or key runs on the whole table. Use **Rating** to switch between lowest and highest first. The server sorts all matches before it sends the first page, and **Show more** continues in that order. Before you use the control, the list follows the cache order. Rows whose upstream name collides with another are marked **Ambiguous**; they are shown, never hidden, and the server — not the page — decides which rows may match your models.

## What the tiers mean

Each (model, effort) row gets `frontier`, `mid`, `small`, or `unknown`, decided in this order:

1. An owner **override** in `leaderboard.overrides` always wins and needs no benchmark match.
2. Otherwise **LMArena** classifies the effort row — a pinned alias first, then the natural name-and-effort match — against `leaderboard.thresholds.arena`.
3. No match at all is `unknown`: `ambiguous_match` when several upstream rows fit (the candidates are listed — check `leaderboard.aliases`), `alias_not_found` when a pinned name is absent from the latest fetch, `unmatched` when nothing fits, `not_fetched` when no snapshot exists yet.

Thresholds live in `leaderboard.thresholds.arena`, in Elo rating units — see the [config reference](../cli-guide.md#managing-settings-nusashell-config). A bound you leave unset follows the latest snapshot, so the tiers move up as new models raise the top:

- `frontier` — within 100 points of the best rating on LMArena.
- `mid` — within 200 points of it.
- `small` — anything lower.

With a best rating of 1547, a model needs 1447 for `frontier` and 1347 for `mid`.

## Pinning an LMArena row

When the natural match picks the wrong upstream row — or several rows collide on the same name — pin the exact upstream display name in `leaderboard.aliases` under the key `<providerId>:<modelId>:<effort>`, where `<effort>` is `default` for the effort-unset row or an effort level such as `high`. The value is the exact `modelDisplay` string from the LMArena table. A pinned name missing from the fetch reports `alias_not_found` rather than falling back; a pin that lands on a row already flagged ambiguous still reports `ambiguous_match`, so check the candidates list when a pin does not take.

## Fetching

Opening the page reads only the local cache — it makes no upstream requests. **Run first fetch** appears until a snapshot has been cached; afterwards the refresh button in the page header fetches LMArena in the background while the page keeps showing the last snapshot and polls until the fetch settles.

States you will see:

- **Never fetched** — an explanation of what the page is plus the first-fetch button.
- **First fetch failed** — the warning names the error and the first-run button stays; there is no snapshot to show yet.
- **Refreshing** — the header shows a running indicator and the refresh button rests; the data stays.
- **Fetch failed with a cached snapshot** — a banner names the error and the snapshot's date; the old rows stay visible.
- **Loading failed** — a friendly error with a retry.

The footer attributes the data to LMArena with a link to the source and its upstream publication date.

## Related guides

- [Connect a model](connect-a-model.md)
- [CLI guide — config](../cli-guide.md#managing-settings-nusashell-config)
