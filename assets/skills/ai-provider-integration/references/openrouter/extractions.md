# OpenRouter — Extractions API (alpha)

`POST https://openrouter.ai/api/alpha/extractions` reads text (and, on some
models, image or PDF assets) and returns one **typed answer per field**:
text, numbers, dates, times, durations, lists, estimates with a distribution,
or forecasts — each with the probability that the input holds nothing for it.

**Alpha:** the shape can change. Verified 2026-12-10 against OpenAPI
operation `createApiAlphaExtractions` (<https://openrouter.ai/openapi.json>)
and the [Extractions guide](https://openrouter.ai/docs/guides/community/extractions).
Anonymous probe on 2026-12-10: `401` (route exists). No authenticated call
was made.

## Relationship to Decisions

| | [Decisions](decisions.md) | Extractions |
|---|---|---|
| Route | `/api/alpha/decisions` (+ `/api/v1/systemone`) | `/api/alpha/extractions` |
| Spec map | `questions` (`noul`/`choice`/`score`/`box`) | `fields` (typed field specs) |
| Output | Judgments with probabilities | Values with `p_null`, spans, distributions |
| `state` | String, object, or array with media parts | **String only**; media goes in `assets` |
| Assets | PNG/JPEG images | PNG/JPEG/WebP images and PDF documents (model-specific) |
| Extra | — | `reference_date` |

Shared envelope fields: `model`, `assets`, `provider`, `session_id`,
`trace`, `user`. Some models answer both routes; **the URL picks the
capability**. A field spec is not a question spec and vice versa.

Use Extractions when the product needs a value (an invoice total, a due
date, a list of names, a numeric estimate). Use Decisions when it needs a
judgment. Use a text model with structured outputs when the value must be
generated rather than located or estimated.

## Endpoint + auth

`Authorization: Bearer $OPENROUTER_API_KEY`; JSON body. Like Decisions, the
path is outside `/api/v1` — override a client base URL for this route.

## Discover extraction models

`output_modalities` **cannot** select them: the route is served by models
whose category is `decisions` and by some whose category is `text`. Filter by
the endpoint they serve:

```bash
curl -sS 'https://openrouter.ai/api/v1/models?endpoints=/api/alpha/extractions' \
  | jq '.data[] | {id, out: .architecture.output_modalities, in: .architecture.input_modalities}'
```

On 2026-12-10 this returned 12 entries (mixed `decisions` and `text`
categories). Which field types, asset formats, image counts, and provider
options each model accepts differs widely; the guide's per-model table is
the current source — do not hard-code it. A request a model cannot serve
fails with `400` before reaching the provider.

## Request contract

```json
{
  "model": "cloudflare/clairic",
  "reference_date": "2026-10-28",
  "state": "Invoice INV-2291 issued 2026-09-02, net 30. Contacts: Dana Ruiz, Priya Shah. Total $1080.",
  "fields": {
    "invoice_number": { "type": "text" },
    "total":          { "type": "number", "unit": "USD", "decimals": 2 },
    "due_date":       { "type": "date", "instructions": "Issue date plus the net payment days" },
    "contacts":       { "type": "list", "items": "text" },
    "days_to_pay":    { "type": "estimate", "min": 0, "max": 120, "step": 1 }
  }
}
```

| Field | Required | Notes |
|---|---|---|
| `model` | yes | From the endpoint-filtered catalog |
| `fields` | yes | Field name → typed spec; at least one |
| `state` | no | Text to read. May be empty/omitted only when `assets` are sent |
| `reference_date` | no | `YYYY-MM-DD`; anchors dates written without a year. Models without date support reject it |
| `assets` | no | See Assets |
| `provider` | no | Routing prefs; provider-specific knobs under `provider.options.<slug>` |

Unknown keys at the top level or inside a field are rejected with `400`, not
ignored.

### Field types

Every field takes `type`, optional `instructions` (what the field should
contain), and usually optional `null_threshold` (0–1, default 0.5: `p_null`
above it makes `value` null).

| `type` | Extra spec keys |
|---|---|
| `text` | `unit?` |
| `number` | `unit?`, `integer?`, `decimals?` (0–6) |
| `date`, `time`, `datetime` | `unit?` |
| `duration` | `unit` (`seconds`…`years`), `integer?`, `decimals?` |
| `list` | `items` (`text` \| `number` \| `date`), `unit?`, `integer?`/`decimals?` for numbers |
| `estimate` | `min`, `max` (numbers or ISO dates), `step?` (number, `"month"`, `"year"`), `scale?` (`linear`\|`log`) |
| `forecast` | as `estimate` + `horizon` (1–64) + `interval` (`step`, `minute`, `hour`, `day`, `week`, `month`, `quarter`, `year`) |

`null_threshold` on `estimate`/`forecast` is documented as "not read … a
request that sets it fails with a 400". Several models also refuse it (or
require it) on other types — the guide's model table is authoritative.

## Response contract

```json
{
  "id": "gen-dec-1793251006-X5e5eKGQdvR9rblyX250",
  "model": "cloudflare/clairic",
  "provider": "Cloudflare",
  "truncated": false,
  "answers": {
    "invoice_number": { "type": "text", "value": "INV-2291", "guess": "INV-2291",
                        "p_null": 3.8e-10, "confidence": 1, "span": [8, 16] },
    "total":    { "type": "number", "value": 1080, "p_null": 2.3e-08, "confidence": 0.9999 },
    "due_date": { "type": "date", "value": "2026-10-02", "p_null": 1.9e-08 },
    "contacts": { "type": "list", "value": ["Dana Ruiz", "Priya Shah"],
                  "spans": [[53, 62], [64, 74]], "confidence": 0.9999 },
    "days_to_pay": { "type": "estimate", "value": 30, "mean": 29.5, "median": 30,
                     "p10": 21, "p90": 38 }
  },
  "usage": { "input_tokens": 655, "output_tokens": 0, "state_tokens": 61,
             "schema_tokens": 472, "image_tokens": 0, "passes": 3, "cost": 6.55e-05 }
}
```

| Answer key | Meaning |
|---|---|
| `value` | Typed value, or `null` when `p_null` crossed the threshold (always present) |
| `guess` | Most likely value even when `value` is null |
| `p_null` | Probability the input holds nothing for the field |
| `confidence` | Confidence in `value`; lists also carry per-item `confidences` |
| `span` / `spans` | `[start, end)` **Unicode code-point** offsets into the state text (not UTF-16 units, not bytes). Absent for null answers and answers read from assets; a `spans` item can be `null` |
| `source` | `state`, `image`, or `document` |
| `spell_confidence` | Spelling confidence for text read from an image |
| `unit` | On `duration` answers: the unit of `value` |
| `mean`, `median`, `p10`, `p90`, `p_below`, `p_above`, `quantiles` | `estimate` distribution (`p_below`/`p_above` = mass outside `min`/`max`; `quantiles` = 99 percentiles when requested) |
| `steps[]` | `forecast` per-step distribution; top-level arrays hold per-step values |

Top level: `truncated` (provider read only a prefix of the state),
`state_text` (the text spans index into, when requested via provider
options), and `usage.passes` (upstream calls needed when fields did not fit
in one). Some models return only `type` and `value` — read every optional
key through a presence check.

Slicing a span in a UTF-16 language (JS, Java, C#) or by bytes (Go, Rust)
requires converting code-point offsets first.

## Assets

```json
{
  "model": "<extraction model that reads images>",
  "state": "Read the total from receipt-a1b2.",
  "assets": {
    "receipt-a1b2": { "type": "image", "format": "png", "data_base64": "iVBORw0..." }
  },
  "fields": { "total": { "type": "number", "unit": "USD" } }
}
```

- Asset: `{ type?: "image"|"document", format: "png"|"jpg"|"jpeg"|"webp"|"pdf", data_base64 }`;
  base64 without a `data:` prefix. Which formats a model reads is
  model-specific; an unreadable format → `400`.
- When `state` has text, every asset key must appear in `state` or a field's
  `instructions`, else `400` naming the unused key. With empty/omitted
  `state`, assets are read without references. A `state` that is exactly the
  sole asset's key is read as file-only.
- Models that read either text or a document per request (not both) accept
  only the file-only form; surrounding text → `400`.

## Workflow

1. Smoke test one `text` field over a short string; assert `answers.<name>.type`.
2. Add fields one type at a time against the pinned model; a type the model
   lacks fails fast with `400`.
3. Gate in code on `p_null`/`confidence`; keep `guess` for review UIs, not
   for automatic writes.
4. Verify spans by slicing the original text with code-point offsets.

```bash
curl -sS https://openrouter.ai/api/alpha/extractions \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -d @extract.json
```

## Errors and retries

| HTTP | Cause | Action |
|---|---|---|
| 400 | Unsupported field type/option/asset for the model; unknown key; unreferenced asset; `null_threshold` where refused | Fix request or model; no retry |
| 401 / 402 / 403 / 404 | Key, credits, permission, model | [errors.md](errors.md) |
| 413 | Body or asset too large | Shrink |
| 429, 5xx, 524, 529 | Transient | Backoff; idempotent |

## Related

- [decisions.md](decisions.md), [decisions-design.md](decisions-design.md)
- [model-list.md](model-list.md) — `endpoints` filter
- [README.md](README.md)
