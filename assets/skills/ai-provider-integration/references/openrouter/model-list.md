# OpenRouter — Models (discovery / capabilities / endpoints)

Discover, filter, and compare models across **every** output category:
pricing, context, modalities, the request paths each model serves,
`supported_parameters`, and per-provider latency/uptime.

Upstream: [openrouter-models](https://github.com/OpenRouterTeam/skills/tree/main/skills/openrouter-models).
Verified 2026-12-10 against OpenAPI operations `getModels`, `listModelsCount`,
`listModelsUser`, `getModel`, `listEndpoints` and the typed per-category
catalogs (<https://openrouter.ai/openapi.json>), the
[Models guide](https://openrouter.ai/docs/guides/overview/models),
[Model variants](https://openrouter.ai/docs/guides/routing/model-variants/overview),
and anonymous live reads (all `200` without a key).

`OPENROUTER_API_KEY` is optional for the catalog reads below; with a key,
`GET /models` also returns presets, and `GET /models/user` applies the
caller's provider preferences, privacy settings, and guardrails.

## Output-modality taxonomy

`architecture.output_modalities` values (OpenAPI `OutputModality` enum) and
where each category is served. Provider-neutral meaning:
`../_shared/modalities.md`.

| `output_modalities` | Meaning | Request paths | Read |
|---|---|---|---|
| `text` | Text generation | `/api/v1/chat/completions`, `/api/v1/responses`, `/api/v1/messages`, `/api/v1/completions` | [chat-completion.md](chat-completion.md), [responses.md](responses.md), [messages.md](messages.md) |
| `image` | Image output | `/api/v1/images` (dedicated) **or** chat-family `modalities` | [images.md](images.md) |
| `video` | Video generation | `/api/v1/videos` (async) | [video.md](video.md) |
| `speech` | Dedicated TTS | `/api/v1/audio/speech` | [tts.md](tts.md) |
| `transcription` | Dedicated STT | `/api/v1/audio/transcriptions` | [stt.md](stt.md) |
| `audio` | Audio output from chat-family models — **voice replies and music generation are both here**; the flag alone does not say which | `/api/v1/chat/completions` with `modalities` | [audio.md](audio.md) |
| `embeddings` | Vectors | `/api/v1/embeddings` | [embeddings.md](embeddings.md) |
| `rerank` | Relevance scores | `/api/v1/rerank` | [rerank.md](rerank.md) |
| `decisions` | Typed judgments | `/api/alpha/decisions`, `/api/v1/systemone` | [decisions.md](decisions.md) |

`speech`, `transcription`, and `audio` are **three different contracts**.
And `audio` output is **not necessarily a TTS model**: it covers voice-chat
models (`openai/gpt-audio`) and music-generation models
(`google/lyria-3-clip-preview`, `google/lyria-3-pro-preview` — live list
2026-12-16 in [audio.md](audio.md#music-generation)). Read the model's
`description` before routing a voice or music UX to it.
Extractions (`/api/alpha/extractions`) is not an output modality: it is
served by some `decisions` and some `text` models — select it with
`endpoints` ([extractions.md](extractions.md)).

A model can list several output modalities (2026-12-10: `image`+`text`,
`text`+`audio`, `text`+`video` combinations existed), so category
membership does not tell you which endpoint to call — the model's
`endpoints` array does.

Dated example only (2026-12-10, `GET /api/v1/models?output_modalities=<v>`
list length): text 474, image 78, video 33, speech 49, decisions 48,
embeddings 47, rerank 13, transcription 37, audio 4. `GET /models/count`
returned slightly different numbers for some categories on the same day
(text 472, speech 51, decisions 46). Never hard-code counts or rosters.

## Discovery surfaces

| Need | HTTP |
|---|---|
| Catalog (any category) | `GET /api/v1/models` + filters below |
| One model (variants/aliases resolved) | `GET /api/v1/model/{author}/{slug}` |
| Per-provider endpoints, latency, uptime, per-provider params | `GET /api/v1/models/{author}/{slug}/endpoints` |
| Count per category | `GET /api/v1/models/count?output_modalities=…` |
| Catalog filtered by the caller's account policy | `GET /api/v1/models/user` (key required) |
| Typed image catalog | `GET /api/v1/images/models` → `/images/models/{author}/{slug}/endpoints` |
| Typed TTS catalog | `GET /api/v1/audio/speech/models` (`/{author}/{slug}`) |
| Typed STT catalog | `GET /api/v1/audio/transcriptions/models` (`/{author}/{slug}`) |
| Video catalog | `GET /api/v1/videos/models` |
| Embeddings / rerank catalogs | `GET /api/v1/embeddings/models`, `GET /api/v1/rerank/models` |

Typed catalogs (images, speech, transcriptions) describe parameters as
descriptors — `{type: "enum", values}`, `{type: "range", min, max}`,
`{type: "boolean"}`, `{type: "array", items|max_items}` — merged per model and
repeated per endpoint. **Per-endpoint values are definitive** and can be
narrower than the merged view. A parameter absent there is unsupported.

## `GET /api/v1/models` filters

**An unfiltered call returns text-output models only** (`output_modalities`
defaults to `text`) and can be several hundred KB. Set `output_modalities`
(comma list or `all`) to see other categories.

| Param | Effect |
|---|---|
| `output_modalities` | Comma list of the nine values above, or `all`. Default `text` |
| `input_modalities` | Comma list. OpenAPI names `text, image, audio, file`; `video` also worked live on 2026-12-10 (the `InputModality` enum includes it) |
| `endpoints` | Comma list of full request paths, including the API prefix; a model must serve **every** listed path. Valid: `/api/v1/chat/completions`, `/api/v1/completions`, `/api/v1/messages`, `/api/v1/responses`, `/api/v1/embeddings`, `/api/v1/rerank`, `/api/alpha/decisions`, `/api/alpha/extractions`, `/api/v1/videos`, `/api/v1/audio/speech`, `/api/v1/audio/transcriptions`, `/api/v1/images`, `/api/v1/batches`. Without `output_modalities`, every category is considered |
| `supported_parameters` | Comma list, e.g. `tools,structured_outputs` |
| `q` | Free-text search on name/slug |
| `sort` | `pricing-low-to-high`, `pricing-high-to-low`, `context-high-to-low`, `throughput-high-to-low`, `latency-low-to-high`, `most-popular`, `top-weekly`, `newest`, `<index>-high-to-low`, `design-arena-elo-high-to-low`. The decision-index sort needs `output_modalities=decisions` or `all` |
| `limit`, `offset` | Pagination; `limit` default 500, max 1000. Omitting both returns the full list |
| `context`, `min_price`/`max_price`, `min_output_price`/`max_output_price` | Numeric filters (prices in $/M tokens) |
| `model_authors`, `providers`, `arch`, `region` (`eu`/`us`), `zdr=true`, `distillable` | Ownership/hosting/policy filters |
| `min_/max_<index>`, `min_/max_tool_success_rate` | Benchmark filters (unscored models excluded; some indexes deprecated) |
| `category` | **Not a filter**: top-20 shortlist by past-week usage; cannot combine with `limit`, `offset`, `supported_parameters` |

```bash
# Everything that serves the Decisions route and reads images
curl -sS 'https://openrouter.ai/api/v1/models?endpoints=/api/alpha/decisions&input_modalities=image'

# Text models that support tools, cheapest first, first page
curl -sS 'https://openrouter.ai/api/v1/models?supported_parameters=tools&sort=pricing-low-to-high&limit=50'

# Every category
curl -sS 'https://openrouter.ai/api/v1/models?output_modalities=all' | jq '.data | length'
```

`GET /models/user` documentation lists its `output_modalities` values
without `decisions`; the shared parameter description includes it. Probe
before relying on that combination.

## Contracts

### Model (high-signal)

| Field | Meaning |
|---|---|
| `id` | Request slug `author/slug[:variant]`; a leading `~` marks a moving alias |
| `canonical_slug` | Dated build behind the id — pin this (or a versioned id) in production |
| `alias_target` | On `~` aliases: `{slug, name}` of the current target |
| `endpoints` | Request paths that serve the model — the routing truth |
| `architecture.input_modalities` / `output_modalities` | See taxonomy |
| `supported_parameters` | Union across providers (may be empty on some categories, e.g. embeddings) |
| `supported_voices` | TTS voices (null elsewhere) |
| `pricing.*` | USD **per token/unit** as strings; also `request`, `image`, etc. by category |
| `context_length`, `top_provider.max_completion_tokens`, `per_request_limits` | Limits |
| `created`, `knowledge_cutoff`, `expiration_date` | Non-null expiration ⇒ deprecating |
| `links.details` | Path to the endpoints listing |
| `reasoning`, `benchmarks`, `is_open_weight`, `hugging_face_id`, `default_parameters` | Extra metadata when present |

For free discovery, check all declared rates, not just prompt and completion: a model can declare zero token rates and a charge for requests, images, or other units. A missing rate card is unknown. A discount is not a rate. Do not infer price from a model id.

### Endpoint (high-signal)

| Field | Meaning |
|---|---|
| Provider name / tag | Upstream serving this model |
| `status` | `0` = operational; non-zero degraded |
| `uptime_last_30m`, `latency_last_30m`, `throughput_last_30m` | Recent performance percentiles |
| Provider pricing, context, quantization | May differ from the catalog's top price |
| `supported_parameters` | **Varies by provider** — do not assume the catalog union |

### Variants and aliases

| Suffix | Kind | Effect |
|---|---|---|
| `:free` | catalog variant (own entry) | Free tier, own limits/endpoints |
| `:batch` | catalog variant | Batch pricing; served only on `/api/v1/batches` |
| `:nitro`, `:floor`, `:exacto` | routing variant (returns base entry) | Provider sort / service tier |
| `:thinking`, `:online`, `:extended` | deprecated | Use `reasoning`, the web-search server tool, etc. |

`:batch` variants appear under their output category (e.g. 5 embeddings and
7 image `:batch` entries on 2026-12-10) but serve only `/api/v1/batches`.
Filter by `endpoints` when building a picker for a synchronous route. Batch
API details are out of scope here; see the
[Batch API guide](https://openrouter.ai/docs/guides/features/batch-api).

## Client-side workflows (no SDK)

1. **Route by need:** pick the output category, then filter with
   `endpoints=<the path you will call>` (and `input_modalities` if needed).
2. **Resolve informal names:** `q=` search, then fuzzy-match `id`/`name`;
   confirm medium-confidence matches with the user.
3. **Check parameters:** read typed catalog/endpoint descriptors for media
   categories, `supported_parameters` for text; pin providers when only some
   support what you need.
4. **Compare:** exact id match only; present per-million pricing, context,
   modalities, notable parameters, cache pricing.
5. **Pin:** store `canonical_slug`; log the response `model` per call.

## Edge cases

- OpenAI's `/v1/models` is a minimal id list; OpenRouter's catalog is rich —
  do not share a parser (`../_shared/provider-matrix.md`).
- Pricing values are strings; parse explicitly.
- Some reformatting scripts map endpoint `status` to labels; raw API is
  numeric.
- Category counts and `/models/count` can disagree; never use either as an
  invariant.

## Errors

| HTTP | Meaning |
|---|---|
| 400 | Bad filter value or illegal combination (e.g. `category` + `limit`) |
| 401 | Bad key on key-requiring paths (`/models/user`) |
| 404 | Unknown `author/slug` |
| 429 / 5xx | Backoff — [errors.md](errors.md) |

## Related

- [README.md](README.md) — full router
- [benchmarks.md](benchmarks.md), [analytics.md](analytics.md)
- `../_shared/capability-contract.md`, `../_shared/modalities.md`
