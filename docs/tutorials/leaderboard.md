# See how your models rank

The **Leaderboard** page — the sidebar item above Telemetry — shows how the models you configured score on two public benchmarks: **SWE-bench** (percent resolved) and **LMArena** (rating). NusaShell fetches each source once, caches the snapshot locally, and never guesses a tier: every verdict on the page is the server's answer, with the reason it gave.

## The two tabs

**My models** lists each configured model's effort rows under one header. When the provider catalog declares supported efforts for a model, the page shows one row per effort — the effort-unset row first — because LMArena scores each effort separately; SWE-bench is model-level, so its percent shows once, on the first row. Each row carries its LMArena rating with the confidence interval and vote count as display text, a tier badge, a basis line saying why, and the upstream name the verdict matched when there is one. Rows no benchmark entry resolves — no match, a source never fetched, an ambiguous candidate set, or a pinned name missing from the fetch — group under **Unmapped** with a count; an ambiguous row expands to list its candidates, which are never picked for you. A model you overrode in config carries an override badge.

**All leaderboards** shows the full fetched tables from both sources — searchable by model name, sortable by score, with non-primary harness results behind an expandable variant row. SWE-bench rows show their submit date; LMArena rows show the effort and rating interval. Ambiguous upstream rows are marked and expand to their rival candidates rather than being hidden.

## What the tiers mean

Each (model, effort) row gets `frontier`, `mid`, `small`, or `unknown`, decided in this order:

1. An owner **override** in `leaderboard.overrides` always wins and needs no benchmark match.
2. Otherwise **SWE-bench** classifies the model — the same match backs every effort row — against `leaderboard.thresholds.swebench`.
3. Otherwise **LMArena** classifies the effort row — a pinned alias first, then the natural name-and-effort match — against `leaderboard.thresholds.arena`.
4. A matched source whose thresholds are unset leaves the tier `unknown` (`threshold_unset`); scores still show.
5. No match at all is `unknown`: `ambiguous_match` when several upstream rows fit (the candidates are listed — pin one with an alias), `alias_not_found` when a pinned name is absent from the latest fetch, `unmatched` when nothing fits, `not_fetched` when the source has no snapshot.

Thresholds live in `leaderboard.thresholds.swebench` and `leaderboard.thresholds.arena`, in each source's own units — see the [config reference](../cli-guide.md#managing-settings-nusashell-config). They are opt-in: unset means scores display but no tier is assigned.

## Pinning an Arena row

When the natural match picks the wrong upstream row — or several rows collide on the same name — pin the exact upstream display name in `leaderboard.aliases` under the key `<providerId>:<modelId>:<effort>`, where `<effort>` is `default` for the effort-unset row or an effort level such as `high`. The value is the exact `modelDisplay` string from the LMArena table. Aliases pin Arena only: SWE-bench matching is never pinned, and a pinned name missing from the fetch reports `alias_not_found` rather than falling back.

## Fetching

Opening the page reads only the local cache — it makes no upstream requests. **Run first fetch** appears on a fresh install; afterwards the refresh button in the page header fetches both sources in the background while the page keeps showing the last snapshot and polls until the fetch settles.

States you will see:

- **Never fetched** — an explanation of what the page is plus the first-fetch button.
- **A source never fetched** — that source notes itself beside the other's live data; if its last fetch failed, the note carries the error instead of a banner.
- **Refreshing** — the header shows a running indicator; the data stays.
- **Fetch failed** — when the source has an earlier snapshot, a banner names the source, the error, and the snapshot's date; the old rows stay visible.
- **Loading failed** — a friendly error with a retry.

The footer attributes the data to SWE-bench and LMArena with links to each source and its upstream date.

## Related guides

- [Connect a model](connect-a-model.md)
- [CLI guide — config](../cli-guide.md#managing-settings-nusashell-config)
