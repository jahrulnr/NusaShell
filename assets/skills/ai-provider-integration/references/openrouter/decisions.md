# OpenRouter — Decisions API and System One (alpha)

A decision model reads application `state` and answers typed `questions`
with probabilities — never generated text. Two paths, one contract:

| Path | Use |
|---|---|
| `POST https://openrouter.ai/api/alpha/decisions` | Canonical Decisions route |
| `POST https://openrouter.ai/api/v1/systemone` | TypeSafe-SDK-compatible System One route; same body and answers |

**Alpha:** OpenRouter marks the request/response shape as changeable.
Verified 2026-12-10 against the OpenAPI document
(<https://openrouter.ai/openapi.json>, operations `createApiAlphaDecisions`
and `createSystemone`), the guides
[Decisions API](https://openrouter.ai/docs/guides/features/decisions),
[Decisions schema](https://openrouter.ai/docs/guides/features/decisions-schema),
[Multimodal Decisions](https://openrouter.ai/docs/guides/community/multimodal-decisions),
[TypeSafe SDK](https://openrouter.ai/docs/guides/community/typesafe-sdk), and
upstream `OpenRouterTeam/skills` `openrouter-decisions` at commit
`a110aad6072364da5e8017efc7a7873262164b11`. Anonymous probes on 2026-12-10
returned `401` (route exists) for both paths. No authenticated call was made
for this reference.

Designing questions, picking a model, gating, and probing:
[decisions-design.md](decisions-design.md). Typed field extraction (same
envelope, `fields` instead of `questions`): [extractions.md](extractions.md).

## Endpoint + auth

- `Authorization: Bearer $OPENROUTER_API_KEY`, `Content-Type: application/json`.
- The Decisions path sits **outside** `/api/v1`. A client whose base URL is
  `https://openrouter.ai/api/v1` must override it for this route (the
  OpenAPI operation declares server `https://openrouter.ai`).
- System One stays under `/api/v1`. A TypeSafe SDK client points its base URL
  at `https://openrouter.ai/api` with an OpenRouter key.

## Discover decision models

```bash
# Models whose output category is decisions (no key needed)
curl -sS 'https://openrouter.ai/api/v1/models?output_modalities=decisions' \
  | jq '.data[] | {id, canonical_slug, context_length, endpoints,
                   in: .architecture.input_modalities, pricing}'

# Only those that read images
curl -sS 'https://openrouter.ai/api/v1/models?output_modalities=decisions&input_modalities=image'

# Only models served on the Decisions route (alias-safe filter)
curl -sS 'https://openrouter.ai/api/v1/models?endpoints=/api/alpha/decisions'
```

- Accept a model only when its `endpoints` contains `/api/alpha/decisions`.
  On 2026-12-10 one `decisions`-category model listed only
  `/api/alpha/extractions`, so the category alone is not proof.
- A leading `~` marks a moving alias (`~vendor/model-latest`); `alias_target`
  names the build it currently resolves to. Pin `canonical_slug` or a
  versioned `id` in production — thresholds belong to a build.
- The response `model` field returns the dated build that answered; log it
  with every stored answer.
- Per-provider endpoints (context, quantization, uptime):
  `GET /api/v1/models/{author}/{slug}/endpoints` — see [model-list.md](model-list.md).

## Request contract

```json
{
  "model": "typesafe/jev-1.13",
  "state": {
    "customer_tier": "enterprise",
    "ticket": "My checkout page shows a blank screen after I click Pay."
  },
  "questions": {
    "is_bug": {
      "type": "noul",
      "instructions": "Is the customer reporting a software defect?",
      "criteria": {
        "true": "The customer describes broken or unexpected product behavior.",
        "false": "The customer is asking a question or requesting a feature."
      }
    },
    "team": {
      "type": "choice",
      "instructions": "Which team should own this ticket?",
      "criteria": {
        "payments": "Checkout, billing, or payment processing issues.",
        "frontend": "Rendering, layout, or browser compatibility issues.",
        "account": "Login, permissions, or profile issues."
      }
    },
    "urgency": {
      "type": "score",
      "instructions": "How urgent is this ticket?",
      "criteria": [
        "Can wait for the next release",
        "Should be fixed this week",
        "Blocking revenue right now"
      ]
    }
  }
}
```

| Field | Required | Notes |
|---|---|---|
| `model` | yes | Decision model id. On System One a bare TypeSafe id is mapped (below) |
| `state` | yes | String, JSON object, or array. Arrays may carry media parts (see Media) |
| `questions` | yes | Map of **your** keys → question spec. Keys are for code; they are not sent to the model, so each question must carry its full meaning |
| `assets` | no | Map of reference key → image asset (see Media) |
| `provider` | no | Standard routing preferences (`order`, `only`, `ignore`, `allow_fallbacks`, …) |
| `session_id` | no | ≤256 chars, observability grouping only; never sent upstream. Body wins over `x-session-id` header |
| `trace`, `user` | no | Broadcast/observability metadata |

Question types (`type` discriminator):

| `type` | `instructions` | `criteria` | Meaning |
|---|---|---|---|
| `noul` | optional | optional object with exactly `true` / `false` | Probability that a condition holds |
| `choice` | optional | **required** object: option name → description | One option from a closed set |
| `score` | optional | **required** ordered array (≥1), lowest level first | Position on an ordered scale |
| `box` | **required** (names the target and the image it is in) | none | One bounding box in an image |

`instructions` and every criterion accept a string or a JSON object/array.
`state`, `instructions`, and criteria nest at most 64 levels deep (deeper →
`400` naming the field). Some models restrict question keys; a key of 1–64
ASCII letters, digits, `_`, `-` passes every documented rule.

`box` is served only by TypeSafe Jev endpoints (per OpenAPI); others reject it
with `400` before anything is sent upstream. The upstream skill narrows this
to Jev 1.14 and says Jev 1.13 rejects `box` — probe the pinned build.

## Response contract

```json
{
  "id": "gen-dec-1789738314-X5e5eKGQdvR9rblyX250",
  "model": "typesafe/jev-1.13-20260917",
  "provider": "TypeSafe",
  "answers": {
    "is_bug": { "type": "noul", "noul": 0.96 },
    "team": {
      "type": "choice", "choice": "payments", "confidence": 0.75,
      "probabilities": { "account": 0, "frontend": 0.16, "payments": 0.84 }
    },
    "urgency": {
      "type": "score", "score": 1.99, "confidence": 0.99,
      "legend": { "0": "Can wait for the next release",
                  "1": "Should be fixed this week",
                  "2": "Blocking revenue right now" },
      "probabilities": { "0": 0, "1": 0.01, "2": 0.99 }
    }
  },
  "usage": { "input_tokens": 476, "output_tokens": 70, "cost": 1.9992e-05 }
}
```

| Answer `type` | Always present | Optional (presence-check) |
|---|---|---|
| `noul` | `noul` (0–1, probability of `true`) | `confidence` |
| `choice` | `choice` (winning key) | `probabilities` (key → p), `confidence` |
| `score` | `score` (expected position on `0…N-1`) | `probabilities` (index string → p), `legend` (index → your criterion), `confidence` |
| `box` | `box` `{top,bottom,left,right}` as fractions of the image from top-left | `confidence` |
| `refusal` | nothing else | — |

Top level: `answers` and `usage` (`input_tokens`, `output_tokens`, optional
`cost`, `is_byok`, `input_tokens_details.cached_tokens`, `cost_details`) are
required; `id`, `provider`, and `annotations` (request-level
`url_citation` sources, not tied to an answer) are optional.

`usage.cost` units: OpenAPI says "credits" (BYOK: OpenRouter fee only); the
upstream skill says USD. OpenRouter credits are priced in USD; treat the
number as the billed amount and reconcile with [generations.md](generations.md)
when exact accounting matters.

### Reading answers safely

1. Check `type` before reading fields. A `refusal`, a **missing key**, or an
   unexpected `type` means "not answered" — never a safe or negative verdict.
   For gates on sensitive actions, fail closed and escalate.
2. Other questions in the same request still answer when one is refused.
3. `confidence` measures how concentrated the distribution is, not
   correctness. `score` can hide a two-peaked answer; read `probabilities`.
4. Do threshold math in code with named constants
   ([decisions-design.md](decisions-design.md#6-gate-in-code)).

## Media in `state` and `assets`

Inline parts go as items of the **top-level `state` array**; plain text items
are plain strings (not `{type:"text"}` parts):

```json
{
  "model": "<decision model that reads images>",
  "state": [
    "`photo` is the image below.",
    { "type": "image_url", "image_url": { "url": "data:image/png;base64,..." } }
  ],
  "questions": {
    "has_mug": { "type": "noul", "instructions": "Is there a coffee mug in `photo`?" }
  }
}
```

| Part | Shape | Notes (2026-12-10, provider-dependent) |
|---|---|---|
| Image | `{type:"image_url", image_url:{url}}` | Base64 data URL (`image/png`/`jpeg`/`webp`); some models accept only png/jpeg; most do not fetch remote URLs |
| Audio | `{type:"input_audio", input_audio:{data, format}}` | Raw base64, no `data:` prefix; only a few models read audio |
| Video | `{type:"video_url", video_url:{url}}` | `data:video/...` URL; a few providers also fetch `https://` |
| Document | `{type:"file", file:{file_data, filename?}}` | Listed by the schema guide; only models whose capability row lists `file` |

- Most models read media **only** as top-level `state` items. Nesting a part
  inside a `state` object or a question → `400`. Jev (and one other model per
  the guide) also read nested image parts.
- A request an endpoint cannot serve (question type, media part, asset
  placement) fails with `400` **before** anything is sent upstream, which
  lets routing try another endpoint. The per-provider table lives in the
  Multimodal Decisions guide; do not copy it — it changes.
- Not image inputs: a top-level `images` field (`400`), the Responses
  `input_image` part, raw base64 without a `data:` prefix.

`assets` (TypeSafe shape) sends each image once and references it by key:

```json
{
  "assets": {
    "img-7f3c": { "type": "image", "format": "png", "data_base64": "iVBORw0..." }
  },
  "state": ["img-7f3c"],
  "questions": { "has_mug": { "type": "noul", "instructions": "Is there a coffee mug in img-7f3c?" } }
}
```

- `format`: `png` | `jpg` | `jpeg`; `data_base64` is standard padded base64,
  no prefix, no whitespace; any other field → `400`. TypeSafe's multipart
  `part` field is **not** accepted.
- Every asset must be referenced at least once in `state`, `instructions`,
  or `criteria` string values, or the request fails with `400` naming the
  unused key.
- Jev reads a reference anywhere, including inside longer text. Every other
  provider has each **whole-string** reference resolved to an `image_url`
  part, so it works only as a top-level `state` item; a reference inside
  longer text → `400`. Use references that cannot occur by accident (UUIDs).
- `image_url` parts and `assets` can be mixed.

## Workflow

1. Smoke test: one `noul` over a string `state` against a pinned model;
   assert `answers.<key>.type == "noul"` and log `model`.
2. Add the real questions and state ([decisions-design.md](decisions-design.md)).
3. Gate in code; run the probe set; then wire into the product.
4. Add media only after confirming the pinned model reads that part type.

```bash
curl -sS https://openrouter.ai/api/alpha/decisions \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -d @request.json
```

## System One and TypeSafe compatibility

`POST https://openrouter.ai/api/v1/systemone` takes the identical body
(`DecisionsRequest` in OpenAPI) and returns the identical response.

- `model` is still required.
- A bare TypeSafe id maps onto the `typesafe/` namespace: `jev-1.13` →
  `typesafe/jev-1.13`; `jev-latest` → alias `~typesafe/jev-latest`. An id
  with a vendor prefix is used as-is, so any decision model answers there.
- Existing TypeSafe SDK clients work by setting their base URL to
  `https://openrouter.ai/api` and using an OpenRouter key. Their model-list
  call does not work against OpenRouter; use the catalog above.
- TypeSafe docs/cookbooks target TypeSafe's API: translate base URL, key,
  and add `model` to every request; their `assets` references work as-is.

## Errors and retries

| HTTP | Typical cause | Action |
|---|---|---|
| 400 | Unsupported question type/media/asset placement for the endpoint; unreferenced asset; bad key name; nesting > 64 | Fix the request or pin a capable model; do not retry |
| 401 / 402 / 403 | Key, credits, permission | [errors.md](errors.md) |
| 404 | Unknown model or no endpoint after data-policy filtering | Re-check catalog / privacy settings |
| 413 | State/media too large for the model | Shrink state or images |
| 429, 500, 502, 503, 524, 529 | Rate limit or upstream failure | Backoff and retry; the call has no side effects |

Error bodies use the OpenRouter envelope
`{"error":{"code":<int>,"message":"..."}}` (see [errors.md](errors.md)).

## Related

- [decisions-design.md](decisions-design.md) — question design, model choice, gates, probing, limits
- [extractions.md](extractions.md) — typed fields on the same envelope
- [model-list.md](model-list.md) — catalog filters
- [README.md](README.md)
