# OpenRouter — Images (generate / edit)

Dedicated Image API (output modality `image`):

| Path | Use |
|---|---|
| `POST /api/v1/images` | **Canonical** synchronous generate and edit (inline base64 or signed URL; optional partial-image SSE) |
| `POST /api/v1/images/jobs` + `GET /api/v1/images/jobs/{jobId}` | Async job; outputs always as signed URLs |
| `GET /api/v1/images/models` | Typed discovery listing |
| `GET /api/v1/images/models/{author}/{slug}/endpoints` | Definitive per-provider parameters, pricing, passthrough allowlist |

Verified 2026-12-10 against OpenAPI operations `createImages`,
`createImagesJobs`, `listImagesJobs` (poll), `listImageModels`,
`listImageModelEndpoints` (<https://openrouter.ai/openapi.json>), the
[Image generation guide](https://openrouter.ai/docs/guides/overview/multimodal/image-generation),
the [Batch API guide](https://openrouter.ai/docs/guides/features/batch-api),
and anonymous live reads of both discovery endpoints (200). No authenticated
call was made.

Auth: `Authorization: Bearer $OPENROUTER_API_KEY` for generation; both
discovery endpoints answered without a key on 2026-12-10.

### Canonical vs compatibility paths

- `/api/v1/images` is the only generation path in the OpenAPI document and
  the guide. **Edits use the same path** with `input_references` (and
  optional `markup`); there is no separate edit route —
  `POST /api/v1/images/edits` returned `404` on 2026-12-10.
- `POST /api/v1/images/generations` exists (anonymous probe → `401`) but is
  not in OpenAPI or the image guide. The Batch API names
  `/v1/images/generations` as a batch target endpoint. Its synchronous
  request/response contract is undocumented: do not build a sync client on
  it; use `/api/v1/images`.
- Chat models that output images (`output_modalities` contains `image` on
  chat-family endpoints) return images through chat/Responses `modalities`,
  not this API. The `openrouter/auto*` routers appeared there on 2026-12-10.

## Discover capabilities (do not guess)

```bash
curl -sS https://openrouter.ai/api/v1/images/models \
  | jq '.data[] | {id, supported_parameters, supports_streaming}'

curl -sS https://openrouter.ai/api/v1/images/models/bytedance-seed/seedream-4.5/endpoints
```

- The listing gives each model's **superset** of parameters and a relative
  `endpoints` URL. Per-endpoint records are definitive: `provider_slug`,
  `supported_parameters` (typed: `enum` values, `range` min/max, `boolean`),
  `allowed_passthrough_parameters`, `supports_streaming`, `pricing`
  (`[{billable, unit, cost_usd}]`), and typed `input_modalities` (e.g.
  `image.supported_inputs.references` min/max).
- A parameter absent from the endpoint record is unsupported there — do not
  send it. Pin a provider with `provider.only` when you need a parameter
  only some endpoints accept.
- `GET /api/v1/models?output_modalities=image` also lists `:batch`-only
  variants and chat models with image output; for this API filter
  `endpoints=/api/v1/images`.

## Request contract

```bash
curl -sS https://openrouter.ai/api/v1/images \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "bytedance-seed/seedream-4.5",
    "prompt": "a red panda astronaut floating in space, studio lighting",
    "aspect_ratio": "16:9",
    "resolution": "2K"
  }'
```

| Param | Notes |
|---|---|
| `model` | Required |
| `prompt` | Required by every model except image-only tools (e.g. background removal) |
| `input_references[]` | ≤16 `{type:"image_url", image_url:{url}}` (data URL or http(s)); per-endpoint max in `supported_inputs.references` |
| `markup` | Transparent PNG overlay (same size as first reference) guiding where an edit applies; honored only by markup-capable models |
| `aspect_ratio` | Normalized enum (`1:1`, `16:9`, `9:16`, …); providers clamp to their subset |
| `resolution` | `512`, `768`, `1K`, `1.5K`, `2K`, `2.5K`, `3.5K`, `4K`, `8K` |
| `size` | Tier (`2K`) ≡ `resolution`; or explicit `WxH`, which some providers treat as authoritative (mismatched `resolution`/`aspect_ratio` → 400) and others reject |
| `quality` | `auto`, `low`, `medium`, `high`, `xhigh`, `max` |
| `output_format` | `png`, `jpeg`, `webp`, `svg` (vectorizers; SVG text base64 in `b64_json`), `gif` (animation models; `frame_count` 2–64, `frame_duration_ms` 20–2000) |
| `background` | `auto`, `transparent` (needs png/webp), `opaque` |
| `output_compression` | 0–100 for jpeg/webp where supported |
| `n` | Upper bound 1–10; providers may return fewer; single-image providers reject >1 |
| `seed` | Determinism not guaranteed |
| `response_format` | `b64_json` (default) or `url` |
| `stream` | Partial-image SSE on `supports_streaming` endpoints; others ignore it and buffer |
| `provider` | `order`, `only`, `ignore`, `allow_fallbacks`, `zdr`, `data_collection`, `sort`, `options.<slug>` (keys from `allowed_passthrough_parameters`) |
| `user`, `session_id`, `trace` | Observability; `user` is hashed before reaching providers |

### Edit (image-to-image)

```json
{
  "model": "<model whose endpoint has supported_inputs.references.max ≥ 1>",
  "prompt": "make the sky purple",
  "input_references": [
    { "type": "image_url", "image_url": { "url": "data:image/png;base64,iVBORw0..." } }
  ]
}
```

## Response contract

```json
{
  "created": 1748372400,
  "data": [{ "media_type": "image/png", "url": "https://storage.googleapis.com/openrouter-generated-media-us/v1/…" }],
  "expires_at": 1748458800,
  "usage": { "prompt_tokens": 0, "completion_tokens": 4175, "total_tokens": 4175, "cost": 0.04 }
}
```

- `data[]`: `b64_json` (default) **or** `url` (when `response_format: "url"`
  was honored), optional `media_type` (prefer it for the file extension),
  optional `layer` metadata for layer-decomposition requests.
- `expires_at`: earliest URL expiry; present only when URLs were issued.
  Signed URLs are bearer links valid ≤24 h; treat as secrets.
- URL delivery **falls back to `b64_json`** for streaming, zero-data-retention
  (account, guardrail, `provider.zdr`, or ZDR endpoint), or storage
  unavailability — always check which field is present.
- `usage` is chat-style (`prompt_tokens`, `completion_tokens`,
  `total_tokens`, `cost`, details); read `cost` when present.

## Streaming (partial images)

`stream: true` on a `supports_streaming` endpoint → `text/event-stream`,
`data:` JSON discriminated by `type`:

| `type` | Payload |
|---|---|
| `image_generation.partial_image` | `b64_json`, `partial_image_index` |
| `image_generation.text_chunk` | `text`, `phase` (`content`/`reasoning`/`draft`) — text formats such as SVG |
| `image_generation.completed` | final `b64_json`, `created`, `media_type?`, `usage?` |
| `error` | `error {message, code?, type?, param?}` after the stream started |

Partial previews are not billed; a stream that ends before `completed` is a
failed generation.

## Async jobs

```bash
curl -sS -X POST https://openrouter.ai/api/v1/images/jobs \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"bytedance-seed/seedream-4.5","prompt":"a lighthouse at dusk"}'
# 202 → {"id":"gen-img-…","polling_url":"https://…/api/v1/images/jobs/gen-img-…","status":"pending"}
# poll polling_url → status pending|in_progress|completed|failed
# completed → {"urls":[…],"expires_at":…,"usage":{…},"generation_id":"…"}
```

- Same body as `/images`; outputs are always signed `urls`.
- Rejected with `400`: `stream: true`, any zero-data-retention setting (even
  one the sync call would not apply), stored URLs unavailable to the
  account, layer decomposition.
- At 15 min cancellation is initiated — keep polling until `completed` or
  `failed`. Completed results are readable until the earlier of 24 h or
  `expires_at`; failed jobs for 24 h.
- Lifecycle rules: `../_shared/modalities.md#async-job-lifecycle`.

## Billing semantics

All-or-nothing: a completed image is billed in full; failed or cancelled
generations are not billed and return `502` instead of a partial result.
With `response_format: "url"`, an image is billed once stored even if the
client disconnects before reading the URL — a lost response is not
recoverable.

## Errors

| HTTP | Notes |
|---|---|
| 400 | Unsupported parameter/value for the endpoint; job constraints above |
| 402 | `error.metadata.limit_source`: `openrouter_in_flight_budget` is transient (honor `Retry-After`); `openrouter_credits` needs credits or a smaller request |
| 403 | `limit_source: "openrouter_key_limit"` — key spend cap |
| 502 | Generation failed upstream (not billed) |
| 401, 404, 413, 429, 500, 524, 529 | [errors.md](errors.md) |

## Related

- [model-list.md](model-list.md), [generations.md](generations.md)
- Contrast: `../openai/images.md`, `../gemini/images.md`
- [README.md](README.md)
