# See how your models rank

The **Leaderboard** page — the sidebar item above Telemetry — shows how the models you configured score on two public benchmarks: **SWE-bench** (percent resolved) and **LMArena** (rating). NusaShell fetches each source once, caches the snapshot locally, and never guesses a tier: every verdict on the page is the server's answer, with the reason it gave.

## The two tabs

**Model saya** lists each configured model with its SWE-bench score, LMArena rating, tier badge, and a basis line saying why. Models no benchmark entry matches are grouped under **Tidak terpetakan** rather than dropped, and a model you overrode in config carries an override badge.

**Semua leaderboard** shows the full fetched tables from both sources — searchable by model name, sortable by score, with non-primary harness results behind an expandable variant row.

## What the tiers mean

Each model gets `frontier`, `mid`, `small`, or `unknown`, decided in this order:

1. An owner **override** in `leaderboard.overrides` always wins and needs no benchmark match.
2. Otherwise the first source with a matching entry classifies it — SWE-bench first, then LMArena — against that source's `frontier_min`/`mid_min` thresholds.
3. A matched source whose thresholds are unset leaves the tier `unknown` (`threshold_unset`); scores still show.
4. No match at all is `unknown` (`unmatched`); a source never fetched is `unknown` (`not_fetched`).

Thresholds live in `leaderboard.thresholds.swebench` and `leaderboard.thresholds.arena`, in each source's own units — see the [config reference](../cli-guide.md#managing-settings-nusashell-config). They are opt-in: unset means scores display but no tier is assigned.

## Fetching

Opening the page reads only the local cache — it makes no upstream requests. **Fetch pertama** appears on a fresh install; afterwards the refresh button in the page header fetches both sources in the background while the page keeps showing the last snapshot and polls until the fetch settles.

States you will see:

- **Never fetched** — an explanation of what the page is plus the first-fetch button.
- **A source never fetched** — that source notes itself beside the other's live data.
- **Refreshing** — the header shows a running indicator; the data stays.
- **Fetch failed** — a banner names the source, when its snapshot was taken, and the error; the old rows stay visible.
- **Loading failed** — a friendly error with a retry.

The footer attributes the data to SWE-bench and LMArena with links to each source and its upstream date.

## Related guides

- [Connect a model](connect-a-model.md)
- [CLI guide — config](../cli-guide.md#managing-settings-nusashell-config)
