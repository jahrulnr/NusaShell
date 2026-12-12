# OpenRouter — Designing Decisions integrations

How to use a decision model correctly: what to hand it, how to ask, how to
pick and pin a model, and how code turns probabilities into actions. Wire
contract: [decisions.md](decisions.md).

Adapted 2026-12-10 (paraphrased, language-agnostic, no SDK scripts) from
upstream `OpenRouterTeam/skills` → `skills/openrouter-decisions`
(`SKILL.md`, `references/question-design.md`, `references/models.md`,
`references/decision-model-limits.md`) at commit
`a110aad6072364da5e8017efc7a7873262164b11`, which credits TypeSafe's System
One guidance. Cross-checked against the
[Decisions guide](https://openrouter.ai/docs/guides/features/decisions).
These are working defaults, not guarantees: re-probe whenever the model or
the inputs change.

## The division of labour

The model **judges**; code **computes and decides**. Code owns the workflow,
every deterministic step, the thresholds, and the action table. The model
supplies bounded judgments code cannot make. It is not a chat model and does
not produce text, values, or code.

## Steps

### 1. Split judgment from computation

A step fits a decision model when its answer is bounded, needs judgment, and
a probability lets code act, defer, or escalate. Keep in code:

- arithmetic, counting, date ordering, lookups, threshold comparisons;
- pattern matching that extracts a fact (an ID format, a path, an amount);
- any value code already holds — never re-ask the model for it;
- inputs whose action code facts already settle (hard policy, empty input,
  amount over a cap): return that action and skip the call.

A keyword/regex/similarity heuristic that stands in for a judgment ("does
this mean X", "is this the same request") *is* the judgment: replace it and
move its rules into the question's inclusion/exclusion criteria. Generation
goes to a generative model; a decision model can then pick among its
candidates.

Done when every remaining item is one judgment that fits one primitive.

### 2. Pick the primitive per judgment

| Judgment | Primitive | Why |
|---|---|---|
| Exactly one of mutually exclusive options | `choice` | Relative: settles *which* |
| A condition that holds or not, independently | `noul` | Absolute: can be low for every label |
| Labels that can co-occur | one `noul` each | A `choice` would force exclusivity |
| One label from a written rubric | one `choice` restating the labels | Not several `noul`s recombined in code |
| Ordered levels (1–5, low→critical) | `score` restating levels in order | Even if code stores a label |
| Where a target is in an image | `box` | Pair with a presence `noul` |

Split a `choice` into `noul`s only when code combines them with its own facts
or reuses them elsewhere. For graded ranking, ask comparable per-item
`score`s and rank in code.

### 3. Build minimal state

Send only what the questions read, as named JSON fields, filtered and
retrieved in code first. Leave out anything only code uses (flags, counts,
computed booleans, a plan tier that caps a score) and apply those rules to
the answer in code. Unrelated material lowers accuracy and makes errors hard
to attribute.

The human test: could a careful person, shown only `state`, `instructions`
and `criteria`, answer quickly? If not, fix the state before the wording —
full thread instead of a truncated last line, names instead of raw IDs,
facts code knows stated plainly ("all replies were sent after the refund"),
and nothing nobody could judge (predictions, disputed matters).

### 4. Write unambiguous instructions and criteria

- **Ask about the fact, not the text.** "Is this change breaking?" holds;
  "Does the description mention breaking changes?" fails on "No breaking
  changes", and "Does it state…" suppresses obvious inference.
- **Atomic.** Two conditions joined by and/or are two questions; a rule list
  is one question per rule. Combine in code.
- **Concrete and observable.** "Is a SQL query built by string
  concatenation?" beats "Are there SQL injection risks?".
- **Name the subject directly** and point at nested fields with a backticked
  path (`` `ticket.messages[0].text` ``). For runtime candidates, key the
  state by option name and name the option in its criterion — never an array
  index.
- **Plain, positive phrasing.** No preambles, output-format instructions, or
  double negatives; a true answer should mean yes. Criteria read as an
  extension of the instructions.
- **Stand-alone levels.** Each `score` level and each `noul` `false`
  criterion describes a situation on its own ("The package arrived on
  time"), never relative to another ("Not late", "worse than the previous").
- **Descriptive option names** (`refund_request`), not positional (`A`,
  `option_1`); option names are sent to the model, question keys are not.
- **Name the confusing case** in criteria ("a question about the refund
  policy is not a refund request") rather than a vague "not other kinds".
- **Null case:** a `choice` always picks and a `box` always returns edges.
  Pair either with a `noul` asking whether anything fits; upstream reports
  this beats a `none` option on Jev — probe both elsewhere.
- **Compose:** independent questions over the same state go in one request
  (parallel, state paid once). Ask speculatively — the follow-up question
  goes in the same request and code reads it only when the first answer
  says it applies. Use a second request only when an answer decides what
  state or options to send next.

### 5. Pick and pin a model from the live catalog

Never pick from memory; the decision roster changes. Discover with
`GET /api/v1/models?output_modalities=decisions` (and
`endpoints=/api/alpha/decisions`), then shortlist:

1. **Pinned, not aliased** — production config holds `canonical_slug` or a
   versioned `id`; never a `~…-latest` alias.
2. **Fit** — real state plus questions fits the lowest per-provider context
   in `/models/{author}/{slug}/endpoints`, with headroom; media limits are
   per model (Multimodal Decisions guide). The probe's `usage.input_tokens`
   is the real number.
3. **Price at volume** — `pricing.prompt × input_tokens +
   pricing.completion × output_tokens` × calls/day (pricing strings are USD
   per token). When completion is free, state size is the lever.
4. **Availability** — provider count, quantization, recent uptime.
5. **Measured behaviour** — run the probe set (step 7) through every
   remaining candidate; choose on observed answers, latency, cost. The
   catalog description is not evidence of quality. A model that errors
   during the comparison is unmeasured, not bad.

Keep the model id in one config value and the key server-side. Swapping
models = config change + rerun of step 7.

### 6. Gate in code

- Thresholds are named constants next to the raw `noul`/`probabilities`,
  each with the consequence of a wrong call written beside it.
- Before probing: `noul >= 0.5`, or yes above 0.7 / no below 0.3 with the
  band between routed to an existing fallback (review queue, default, larger
  model). A `choice` gate reads its `choice` field.
- A `choice`/`box` paired with a presence `noul` is read only on the yes
  branch; no-branch and uncertain-band outcomes are their own rows.
- Compare in the direction asked (`is_breaking.noul >= T` means breaking).
- Every answer combination — including a `noul` between thresholds and a
  `refusal` — has a defined action in a truth table kept in one module with
  the questions.
- Thresholds do not transfer between a `noul` and a `choice`, between
  models, or between builds. `P(yes)` from one question and `P(not yes)`
  from another need not sum to 1.
- Use `confidence` only when a fallback is cheaper than a wrong answer; it
  measures concentration, not correctness or authorization.

### 7. Probe thresholds on real inputs

Run the real questions over representative inputs and read the raw
probabilities. Cover: clear cases, an ambiguous case, a no-match case, empty
or off-topic input, a negated statement, and adversarial text that argues
for its own classification. Compare wording variants as separate questions
in one request over the same state. Keep exact payloads for reruns, check
changes against cases you did not tune on, and set thresholds from observed
numbers — not cookbook defaults. Repeat on every model change.

When an answer looks wrong, check in order: the payload as sent (media where
the model reads it) → the state (human test) → whether the right answer is
among the options → whether the question can be split → the wording.

## Known limits of decision models

Default assumptions for any decision model until your own probe shows
otherwise (upstream verified them on Jev 1.13).

| Limit | Failure | Do instead |
|---|---|---|
| Literal reading | Presence questions ignore negation; "states/says" suppresses inference | Ask about the fact as a property of the thing judged |
| Math and numbers | Cannot add, compare magnitudes, or judge numeric closeness | Compute in code; pass a result or named bucket (`over_limit: true`) |
| `score` as a number | Expected position is not calibrated between levels | Use it to pick a level or pass a gate, never to reconstruct a quantity |
| Counting | Unreliable | One `noul` per item; count in code |
| Dates and times | Ordering, spans, windows unreliable, worse with mixed formats | Extract parts (or use [extractions.md](extractions.md)); compare in code |
| Indirection | Double negatives, property-of-a-property lose accuracy | One hop; name the field |
| Large irrelevant state | Accuracy drops; errors hard to attribute | Filter first, or a relevance `noul` pass |
| Adversarial content | State is data, but persuasive text moves answers | Explicit criteria, adversarial probes, code/human fallback for high stakes |
| Contradictory instructions/criteria | e.g. a `noul` whose `true` means no | Criteria extend the instructions |
| Structural invariants | `noul` vs yes/no `choice` differ; complementary `noul`s don't sum to 1 | Ask each decision one way; enforce identities in code |
| Generation | Not trained to produce text/values | Offer bounded options as a `choice`; generate candidates elsewhere |
| Bundled judgments | One number answering two conditions answers neither | One judgment per question |

Vendors may publish their own limits page (TypeSafe:
<https://docs.typesafe.ai/go/jaggedness.md>); read it against this table and
probe differences.

## Yellow flags

Wording tuned to force a value is prompt gymnastics and breaks on new inputs
or builds: criteria naming specific test items or growing a clause per
failure, caveats explaining away a quirk, thresholds fitted to a handful of
cases, tests asserting exact probabilities, code that silently overrides
answers. The structural fix is better state, a separate question, or code.

## Related

- [decisions.md](decisions.md) — request/response contract, media, System One
- [extractions.md](extractions.md) — typed values instead of judgments
- Upstream cookbooks (TypeSafe/OpenRouter, translate base URL + key + `model`):
  [Jev hub](https://openrouter.ai/docs/guides/community/jev)
