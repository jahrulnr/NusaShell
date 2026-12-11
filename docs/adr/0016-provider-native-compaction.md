# ADR-0016: Provider-native compaction — placement, gate, and why it is deferred

## Status

**Draft / Proposed — not adopted.** Recorded 2026-12-11 from ticket #75 as a
decision record, not an implementation. No code, config, schema, or checkpoint
changes with this ADR: the harness keeps compacting with its own portable text
checkpoint (below).

The "before" numbers in §4 are a read-only query of the live `model_calls`
table on 2026-12-11. Ticket #74 then measured the cause and fixed the request
construction (#5); what is still unmeasured is the **cache effect of the fix on
a real compaction**, which needs one live fold after a rebuild. This ADR guesses
neither number, and its recommendation does not depend on them (§Decision 2 and
§The gate).

**Revised — 2026-12-11 (#75 review).** Decision 1 now declares a capability
*set* with an artifact shape instead of one mutually-exclusive mode, because
both providers this ADR leans on document two modes at once (§2, §Decision 1),
and the audit conclusion is stated per artifact shape rather than generalized
from the opaque one (§2). The deferral, the placement, and the gate stand.

An Accepted or Rejected status here is the owner's call. Until then this file
records what was decided about *how* the question is answered, not that the
answer is "adopt".

## Context

### 1. What compaction is today

- **Trigger.** The turn prepares a budget from the model's own window
  (`entity.Model.CompactionBudgetTokens`,
  `infrastructure/domain/entity/model.go:266`) and the conversation answers
  whether it reached it (`aggregate.Conversation.NeedCompaction`,
  `infrastructure/domain/aggregate/conversation.go:1219`). Budget `<= 0` fails
  open: compaction is a budgeting concern, never a hard gate.
- **Request.** Compaction is a second provider request built from a scratch
  conversation (`application/job/compact.go:85`, `scratchOf` at `:121`): same
  system prompt, the history after fitting, the compaction instruction appended
  last, and **one tool** — the summary tool (`:135`). It is sent through the
  ordinary text port with a distinct call purpose
  (`valueobject.WithCallPurpose(ctx, enum.CallPurposeCompact)`, `:176`; the
  purpose enum is `infrastructure/domain/enum/callpurpose.go:14`).
- **Fitting.** The first attempt sends the conversation prefix exactly as the
  turn sends it — same system prompt, messages whole, instruction appended — so
  a provider that cached the turn's prefix can reuse it
  (`scratch, err := scratchOf(prefix)`, `application/job/compact.go:156`). Only
  a prefix whose estimate exceeds the model's **real** input allowance goes
  straight to the refit ladder, and a provider `413` does the same: tool outputs
  clipped through `compactOutputClips = {8000, 2000, 500}` (`:35`), messages
  dropped from the front as a last resort (`fitCompactionInput`, `:43`), with
  `compactInputShare = 85` (`:30`) sizing that ladder. This is #74's fix; before
  it the first attempt was refitted up front (#5).
- **Record.** The model's answer is text: `text := strings.TrimSpace(last.Content())`
  (`:195`), rendered into the `compacted-continue` prompt and stored as an
  ordinary user message marked as a compaction payload (`:217-224`,
  `enum.LLMUserTypeCompaction`), and the sealed prefix is dropped by
  `d.Convs.Compact` (`:245`). The checkpoint is a normal message in the
  conversation record, so **any** provider can replay it, and the ACP recap
  reads it as the boundary of the thread
  (`infrastructure/service/agent/recap.go:77-79`).
- **Provider artifacts are removed, not trusted.** The text port carries one
  provider capability for prefix-bound replay artifacts:
  `CompactionSanitizer` (`infrastructure/domain/service/text.go:32`), whose
  implementations drop reasoning details
  (`infrastructure/service/core/text/completion/sanitize.go:13`) and thinking
  blocks (`infrastructure/service/core/text/messages/sanitize.go:15`) when a
  checkpoint replaces the prefix. Compaction today *invalidates* provider state
  on purpose.

### 2. What "provider-native" would mean

Provider documentation (2026-12-11, §Sources) describes **two independent
modes**, not one, and **two artifact shapes**, not one. The earlier draft of
this ADR collapsed both axes; the review that produced this revision is right
that it cannot.

**The modes are independent of each other.**

- *At a threshold.* OpenAI enables server-side compaction in an ordinary
  Responses create request with `context_management.compact_threshold` and no
  separate call; Anthropic offers the same idea as one parameter on ordinary
  requests ("the API, when input tokens reach the trigger you set").
- *On demand.* OpenAI appends `{"type": "compaction_trigger"}` as the last input
  item; Anthropic sends `"compaction": {"type": "summarize"}` and gets a block
  with no reply.

Both vendors list models that support both modes, so a single scalar
(`none | server_threshold | endpoint`) cannot describe a model. Anthropic also
declares the capability per model in its Models API (`capabilities.compaction`),
which is the same fact from the catalog side: this is a model-level declaration,
not a provider-level one.

**The artifact is a separate axis.**

- **Opaque item.** OpenAI's server-side compaction returns an encrypted
  compaction item, and its own guide says it "is opaque and not intended to be
  human-interpretable".
- **Readable signed block.** Anthropic's on-demand compaction returns "a single
  `compaction` block. The block holds the summary as text you can read, and a
  signature." The block must be sent back exactly as it came.

So adopting either shape moves something provider-bound into our record — the
encrypted item in one case, the signature in the other — but only the first one
moves *readability* with it.

### 2a. What each shape costs, and what it buys

- **Opaque item (OpenAI-style).** A separate readable checkpoint stays
  necessary: nothing in the provider's item can be read, diffed, reviewed, or
  replayed elsewhere. The cost is a second summarization we already pay today,
  and the benefit is that the provider folds the history for us.
- **Readable signed summary (Anthropic on-demand).** The provider's text may
  itself be the audit record, so mandating a harness-written duplicate can mean
  paying for the summarization twice for no extra auditability. What remains
  provider-bound is the *signature*, which is a portability problem, not an
  opaqueness one: the words are readable, but the block cannot be carried to
  another provider.
- **A quality benefit the earlier draft did not weigh.** Provider-written
  compaction can keep thinking blocks on the turns it keeps, under conditions
  the vendor documents; a summary our harness writes cannot reproduce that.
  Anthropic documents it for on-demand compaction on preserved-thinking models
  (threshold compaction strips thinking from the turns it reinserts). That is a
  reason to adopt that a cost table alone would miss — and it is still not a
  reason to adopt now (Decision 2).

### 3. What the catalog and the model entity can declare today

- `entity.Model` is the home for provider-independent model facts and already
  carries a catalog-declared capability vocabulary:
  `promptCacheDeclared` (`infrastructure/domain/entity/model.go:67`, accessors
  `:170-172`), hydrated from the provider's model list
  (`application/provider/input.go:278`, `application/provider/autoimport.go:279`)
  and restored from storage
  (`infrastructure/repository/provider/record.go:260`).
- There is **no** compaction capability anywhere in this build: no field on
  `entity.Model`, no accessor, and the models.dev-shaped catalog parser reads
  only `capabilities.reasoning.effort`
  (`infrastructure/service/core/text/catalog/catalog.go:75-79`). The capability
  exists upstream — Anthropic's Models API answers `capabilities.compaction` per
  model (§Sources) — so the gap is ours, not the catalog's.
- The provider ports say nothing about compaction ordering: `Send` is a
  stateless translation per call (`infrastructure/domain/service/text.go:29`;
  "implementations are stateless translators"), and model/provider selection
  including fallback belongs to the application layer.
- One provider adapter already refuses provider-held state for the same reason
  this ADR is cautious: the Responses adapter sends every turn stateless
  (`store:false`, full item list) "because our repository is the record and
  edits would break `previous_response_id` chains anyway"
  (`infrastructure/service/core/text/responses/encode.go:25-28`).
- ACP agents are a third case: the agent runs its own tool loop and its own
  context (`infrastructure/domain/service/agent_runtime.go:214-218`), reports
  its own `/compact` command, and the app's checkpoint is only read into its
  recap. A provider-native capability would not reach them at all.

### 4. The measurement

Read-only query of `model_calls` on the live database, 2026-12-11
(model `deepseek-v4.1-flash`, room `c_QYUDINPM5CF4BHQ2XAZZXUXWVM`). Token
counters follow `valueobject.ModelCall`
(`infrastructure/domain/valueobject/modelcall.go:30-63`): `Input` is the
uncached input, `CacheRead`/`CacheWrite` are the cached legs, and `CostUSD` is
computed from the model's own pricing (`infrastructure/service/core/text/stats.go:90-134`).

| Call | When (UTC+7) | Messages | Tools (schema bytes) | request_bytes | Input (uncached) | CacheRead | Prefix hit |
|---|---|---|---|---|---|---|---|
| `purpose=turn` | 2026-12-10 05:15:39 | 1,506 | 87 (58,872) | 5,654,852 | 697 | 807,424 | ≈99% |
| `purpose=compact` | 2026-12-10 05:15:52 (+13 s) | 1,509 | 1 (266) | 5,605,652 | 791,081 | 4,608 | ≈0.6% |
| `purpose=compact` | 2026-12-10 02:05:16 (room `c_OOZ3XZVDCUGAKVL5DZKTRXCJDK`) | 1,734 | 1 (266) | 4,143,861 | 827,106 | 0 | 0% |

The table is live, so the aggregate moves as the install is used. Re-read at
2026-12-11 04:55 (UTC+7), same query as §The gate step 1: `turn` 5,932 calls
read 1,762,587,040 cached tokens against 17,608,370 uncached input; `compact`
2 calls (the two rows above) read 4,608 cached tokens against 1,618,187
uncached input. The prompt cache works for ordinary turns and is effectively
unused by compaction.

`cost_usd` is **null on every one of these rows**: `CostUSD` is only set when
the model's catalog entry carries a non-zero rate
(`infrastructure/service/core/text/stats.go:121-127`), and this model has none
configured. The gate therefore measures tokens first and dollars only once the
owner prices the model (§The gate).

### 5. What the measurement shows

- The two calls carry nearly the same number of bytes (5.65 MB vs 5.61 MB) and
  arrive 13 seconds apart, yet the second reads almost nothing from cache. The
  harness sends a prefix cache key of its own — `body.PromptCacheKey = conv.ID()`
  (`prompt_cache_key`) in
  `infrastructure/service/core/text/responses/encode.go:36` and
  `infrastructure/service/core/text/completion/encode.go:24` — and its adapters
  already treat the prefix as the unit that binds provider state:
  "signatures bind to the prompt prefix"
  (`infrastructure/service/core/text/messages/encode.go:28`), "compaction
  changes the prefix" (`infrastructure/service/core/text/completion/sanitize.go:9`).
  A prefix-keyed cache cannot hit when the prefix changed earlier in the byte
  stream.
- The code explained the change at the time: the compaction request is a
  **different conversation** (`scratchOf`, `application/job/compact.go:121`)
  with a different tool block — 87 tools and 58,872 schema bytes become 1 tool
  and 266 bytes (`:135`) — and the first attempt was refitted up front (clipped
  tool outputs through `fitCompactionInput`, `:43`). That second half is what
  #74 fixed.
- So the loss measured here is **our own request construction**, not the
  absence of a provider-native capability.
- That was then measured, and fixed by #74. On a synthetic ~180K-token history
  captured at the adapter, the turn request and the compaction request shared 4
  leading messages before the fix (the first divergence sat inside message 4, at
  a tool output clipped to the 2000 B rung) and 189 of 189 byte-for-byte after;
  the common body prefix went from 24,329 B (3.3%) to 688,362 B (92.1%), and the
  first divergence moved to the end of the messages array — `],"tools":[` —
  where the handoff honestly appends its instruction. The regression test is
  `TestCompactionRequestKeepsTheTurnPrefix`
  (`application/job/compact_prefix_test.go:97`), asserted through the real
  wiring and two captured bodies.
- What remains is the **tool block**: 25 tools / ≈59.2 KB in the synthetic
  capture (59,210 B in #74's capture, 59,234 B in an independent re-capture —
  the 24 B difference is measurement, so the figure is approximate) and
  87 / 58,872 B live, against 1 tool / 264–266 B for the handoff.
  Whether that costs cache depends on where the provider renders tool
  definitions inside its cached prefix, which this ADR does not claim to know;
  ticket #85 measures it on the next real fold (or with a controlled probe) and
  carries the tool-parity decision. If the tool block is cheap, the residue this
  ADR is about disappears without any provider-native capability.
- What remains genuinely unknown until one real fold lands after #74's fix:
  how much compaction spend is left once the prefix is shared, and whether the
  tool block costs any of it (#85). That residue is what a provider-native
  capability would compete against — not today's 791K-uncached figure.

## Decision

### 1. If the capability is ever declared, it belongs on `entity.Model` — as a set, not a mode

A catalog-declared capability with independent legs plus the artifact shape,
following the `promptCacheDeclared` precedent:

```
compaction: {
  threshold: bool,   // the provider folds when input tokens cross a caller-set trigger
  on_demand: bool,   // a request can ask the provider to fold now
  artifact:  opaque | signed_text | none
}
```

- Every leg defaults to false and `artifact` to `none` — the state of every
  model today, and the answer for an unread capability token.
- The legs are independent because the providers' own catalogs treat them that
  way: Anthropic supports on-demand **and** threshold compaction on an
  overlapping model list and declares the capability per model as
  `capabilities.compaction`; OpenAI documents a server-side threshold
  (`context_management.compact_threshold`) **and** an explicit trigger
  (`{"type": "compaction_trigger"}`) over one opaque artifact. The scalar this
  ADR first proposed (`none | server_threshold | endpoint`) was wrong for
  exactly those two combinations.
- `artifact` is the axis the audit decision reads (§2a), so it is declared
  separately from how the fold is triggered.

Provider adapters may interpret the value for their own wire protocol. The
application layer owns *when* to use it. It is not a new package, not an
application-policy flag, and not a provider-name switch: a model that has not
declared the capability has every leg false, and no adapter may infer one from
the provider's identity (the same rule `AcceptsInput` and `SupportsEffort`
follow — an undeclared capability fails open to "not offered", never to
"assume").

### 2. It is not adopted now

The measured cost problem had a cheaper, portable fix, and #74 landed it: the
handoff request now sends the turn's prefix whole. Adopting a provider-native
capability before the residue of that fix is known would trade the record's
portability for a saving of unknown size — and would reintroduce exactly the
provider-held state the Responses adapter refuses (`responses/encode.go:25-28`).

### 3. If adopted later, the text checkpoint stays — with one per-shape exception to argue

The provider's form may be the transport, never the only record:

- the text checkpoint is still written and stored, so the provider's state is
  an optimization that can be dropped at any moment — by a model switch, a
  fallback, an ACP agent, or a provider outage — and a thread compacted natively
  still replays on a different provider;
- **`artifact: opaque` (OpenAI-style): no exception.** The text checkpoint is
  the audit record, because the provider's item is not readable by anyone;
- **`artifact: signed_text` (Anthropic on-demand): the duplicate is a cost
  decision, not an audit one.** The provider's block already holds readable
  text, so writing our own summary as well may buy nothing but a second
  summarization bill. What must still be solved is portability: the signature
  binds the block to the provider, so a provider switch has to fall back to
  something we wrote. The adoption design has to say which of the two it keeps
  for that fallback — and it may not claim auditability as the reason for a
  duplicate that is already readable.

### 4. The adoption gate

Adoption requires **all** of the following; none is satisfied today:

1. **The residue is measured on a real fold.** After #74's fix, one
   `purpose=compact` row on a rebuilt server, read beside the `purpose=turn` row
   before it (step 2 of §The gate). #85 answers the tool-block half of this — a
   large `cache_read` share there means the remaining cost is not a compaction
   capability's business at all.
2. **What is left is worth the trade.** After #74, over a 14-day window, the
   `purpose=compact` rows still spend a share the owner has written down before
   adoption — suggested bar: ≥ 10% of the harness's uncached input tokens, or
   ≥ 5% of `cost_usd` **once the model is priced**. Today `cost_usd` is null
   for the measured model, so the token share is the only leg that exists, and
   the ADR must not pretend to a dollar figure it cannot read. If the prefix
   fix removes the cost signature, this ADR's answer is "reject — not needed".
3. **A provider declares it in the catalog**, for the model actually in use,
   with fields this build can read (§3) — which legs it honours and what the
   artifact is. A capability inferred from a provider name, a blog post, or a
   model id pattern does not count; neither does a leg the catalog answers with
   "unknown" (§Decision 1).
4. **A hybrid design is specified and testable**, with a test proving a thread
   compacted natively still replays on a provider whose catalog declares no
   compaction capability.
5. **An A/B on one real thread** — same model, before/after rows in
   `model_calls` — shows the cost and cache improvement *and* the fallback text
   §Decision 3 requires is still present in the record.

## Alternatives

| Option | What it buys | What it costs | Verdict |
|---|---|---|---|
| Adopt a provider-native capability now | Possibly removes provider-side folding cost | Unknown saving (no after-numbers); an opaque artifact needs a text checkpoint anyway; a signed readable one still has to be replayable elsewhere | Rejected for now |
| Opaque blob as the only record | Smallest request bytes; provider does the work | Thread becomes provider-bound; no audit, diff, or search over history; a fallback or model switch loses the thread; contradicts the stateless-replay rule of the Responses adapter | Rejected |
| Provider branch in the application layer (`if provider == …`) | Fast to write | Duplicates catalog knowledge in sequencing; breaks the "adapters translate, application sequences" boundary; untestable without a provider matrix | Rejected |
| A config flag (`compaction.native: true`) instead of a catalog capability | One-line toggle | The owner would assert a capability the catalog never declared; wrong for every model that lacks it; the same mistake `SupportsEffort` avoids | Rejected |
| A new `CompactionService` port or package | A home for the behavior | A second definition of compaction next to `job.compact`, with no caller that needs it yet (a mechanism without a production caller) | Rejected |
| Defer with an explicit gate (this ADR) | Keeps the portable record and the existing seam; one cheap fix (#74) already landed, and its residue is measured before anything is adopted | Compaction stays more expensive than it could be until the gate is met | **Chosen** |

## Consequences

### What deferring costs

- Compaction keeps paying for a large request whose cost the prefix fix
  (landed in #74) should mostly remove; if a real fold still shows a residue,
  this ADR says how it gets reconsidered.
- The catalog keeps no place to declare the capability. Adding one later is
  additive: a field on `entity.Model`, its hydration, and an accessor — the
  `promptCacheDeclared` change in miniature.
- Open questions stay open, not silently answered (§below).

### What adoption would change, when the gate is met

- `entity.Model`: the `compaction` capability — the two legs, the artifact
  shape, their accessors, and their hydration from the catalog (unknown tokens
  read as false/none, as an unknown `promptCacheTTL` is ignored today).
- The catalog parser (`core/text/catalog`): one more capability key.
- The adapters that own the wire: `completion`, `responses`, `messages`,
  `generatecontent` — each either interprets the capability or declares none.
- `application/job/compact.go`: sequencing — when to ask the provider instead
  of (or before) building the scratch conversation, and how a provider form is
  stored beside the text checkpoint.
- Storage: a place for the provider's blob or reference beside the checkpoint
  message, with a migration (the checkpoint shape is data a released version
  wrote — AGENTS.md, "Released data is migrated, not dropped").
- `CompactionSanitizer`: it exists to invalidate provider artifacts at a prefix
  change; a capability whose artifact *is* provider state has to state what survives a
  second compaction and what a revert to text does.
- Fallback: the model-switch path must be able to drop the provider form and
  replay the text checkpoint, which is the test in gate 4.

### What stays unknown

- Whether a provider charges a compaction call separately, and at which rate
  (`model_calls` would only see it if the harness makes the call; a
  server-threshold fold is invisible to our telemetry).
- Whether the tool block costs the cache at all (#85). A provider whose cache
  covers the messages region regardless of `tools` would leave this ADR with no
  residue to justify an adoption.
- Whether a provider's folded state survives a model switch inside the same
  provider, or a key rotation.
- Whether a provider form can be replayed after the harness edits history at
  all. The `previous_response_id` refusal suggests it cannot.
- How a provider's own threshold interacts with our budget trigger: two
  thresholds, and only one of them is ours to observe.
- Whether the measured shape generalizes: two compaction calls in two rooms of
  one model family, one of them 13 s after an ordinary turn. A signed-summary
  shape has no sample here at all.

### What would make us reject outright

- A real fold whose `cache_read` share makes the residue noise — the likely
  outcome if #85 finds the tool block does not partition the cache.
- Any provider form that cannot be dropped while keeping the thread replayable
  on another provider.
- A catalog that never declares the capability, leaving the mode to be guessed.

## The gate, in runnable terms

To re-open this ADR, someone (owner or agent) runs these and attaches the
output to a ticket:

1. **The residue.** Over 14 days of `model_calls` (schema:
   `migration/0034_model_calls.sql:3-28`; `at_ms` is unix milliseconds, the
   purpose vocabulary is the table's own `CHECK` at `:10`):

   ```sql
   SELECT purpose, COUNT(*) AS calls, COUNT(cost_usd) AS priced,
          SUM(input) AS uncached_input, SUM(cache_read) AS cache_read,
          SUM(output) AS output, SUM(cost_usd) AS cost
   FROM model_calls
   WHERE at_ms >= (CAST(strftime('%s','now') AS INTEGER) - 14*86400) * 1000
   GROUP BY purpose ORDER BY cost DESC;
   ```

   `priced` against `calls` is not decoration: `SUM(cost_usd)` skips a null
   row silently, so a mixed table reports a cost that looks complete while it
   is not. The price leg is readable only when `priced = calls` for the rows
   being compared; otherwise the token share decides (and today no measured row
   is priced at all, §4).

   Gate 2 reads this: `purpose='compact'`'s share of `uncached_input`, and of
   `cost` when `priced = calls`, against the bar the owner wrote down.

2. **The divergence.** For the newest `purpose='compact'` row beside the
   `purpose='turn'` row before it: `messages`, `tools`, `tool_schema_bytes`,
   `request_bytes`, `input`, `cache_read`. If the tool block and the history
   differ, the reason is in `compact.go`, not in the provider.

3. **The declaration.** The model's catalog entry, as stored, must carry the
   compaction capability — which legs it honours and what the artifact is. No
   key, or an unreadable one, means every leg false and `artifact: none`: stop,
   because the gap is a catalog gap, not a compaction decision.

4. **The A/B.** One real thread of at least 80K tokens, compacted with the
   declared leg on and off, the `model_calls` rows for both, and the record's
   fallback text present in both runs (§Decision 3).

## Sources

Provider documentation, retrieved 2026-12-11, together with the code paths §1
and §3 cite:

- Anthropic, *Compaction overview* — the two modes, who decides when, kept
  turns, and preserved thinking:
  <https://platform.claude.com/docs/en/build-with-claude/compaction>
- Anthropic, *Compaction on demand* — the `compaction: {type: "summarize"}`
  request, the readable signed block, and `capabilities.compaction` in the
  Models API: <https://platform.claude.com/docs/en/build-with-claude/compaction-on-demand>
- Anthropic, *Compaction at a token threshold* — the trigger parameter and
  pausing after compaction:
  <https://platform.claude.com/docs/en/build-with-claude/compaction-threshold>
- OpenAI, *Compaction* — server-side `context_management.compact_threshold`, the
  explicit `compaction_trigger` item, and the opaque encrypted compaction item:
  <https://developers.openai.com/api/docs/guides/compaction>

These are documentation claims about someone else's API. They are cited to
justify the *shape* of the decision, not as evidence that this build's catalog
carries any of it: §3 says plainly that it does not, and gate 3 makes a
declaration a precondition rather than an assumption.
