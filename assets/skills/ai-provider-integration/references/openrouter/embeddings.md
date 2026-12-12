# OpenRouter — Embeddings

`POST https://openrouter.ai/api/v1/embeddings` — OpenAI-shaped request and
response, plus multimodal inputs and contextual (document-chunk) embeddings.
No streaming.

Verified 2026-12-10 against OpenAPI operations `createEmbeddings` and
`listEmbeddingsModels` (<https://openrouter.ai/openapi.json>), the
[Embeddings guide](https://openrouter.ai/docs/api_reference/embeddings), and
an anonymous live read of `GET /api/v1/embeddings/models` (200). Upstream
`OpenRouterTeam/skills` has no embeddings skill at commit `a110aad`; this
reference is original. No authenticated call was made.

Auth: `Authorization: Bearer $OPENROUTER_API_KEY`.

## Discover embedding models

```bash
# Dedicated catalog (public; offset/limit pagination, limit ≤ 1000)
curl -sS 'https://openrouter.ai/api/v1/embeddings/models' \
  | jq '.data[] | {id, context_length, in: .architecture.input_modalities, pricing}'

# Same set via the general catalog, filtered by served endpoint
curl -sS 'https://openrouter.ai/api/v1/models?endpoints=/api/v1/embeddings'
```

- `output_modalities=embeddings` also lists `:batch` variants that serve only
  `/api/v1/batches` (2026-12-10: 47 vs 42 served on `/api/v1/embeddings`).
  Filter by `endpoints`, or check each model's `endpoints` array.
- Image-capable models show `image` in `architecture.input_modalities`.
- On 2026-12-10 the embeddings catalog returned **empty**
  `supported_parameters` arrays, so support for `dimensions` and
  `input_type` is not discoverable from the catalog. Verify per model
  (vendor docs or a probe) and treat as unsupported until verified.

## Request contract

```bash
curl -sS https://openrouter.ai/api/v1/embeddings \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "openai/text-embedding-3-small",
    "input": ["How do I reset my password?", "Billing cycle starts on the 1st."],
    "encoding_format": "float"
  }'
```

| Field | Required | Notes |
|---|---|---|
| `model` | yes | Embedding model id |
| `input` | yes | One of the shapes below |
| `dimensions` | no | Integer ≥ 1; only models that support reduced dimensions |
| `encoding_format` | no | `float` (default) or `base64` |
| `input_type` | no | e.g. `search_query`, `search_document`; provider-specific. Contextual input requires a document type (`"document"` in the guide) |
| `provider` | no | Routing prefs (`order`, `only`, `allow_fallbacks`, `data_collection`, …) |
| `user`, `session_id`, `trace` | no | Attribution/observability |

`input` shapes (per OpenAPI):

| Shape | Use |
|---|---|
| `"text"` | Single string |
| `["a", "b"]` | Batch of strings — one embedding each |
| `[[1, 2, 3]]` / `[1, 2, 3]` | Token arrays |
| `[{ "content": [parts…] }]` | Multimodal: parts `text`, `image_url {url}`, `input_audio`, `input_video`, `input_file` (`{data, format?}`). Several parts in one item → one joint embedding |
| `[["chunk1","chunk2"], ["chunk1"]]` | Contextual: each document is an ordered chunk list; one embedding per chunk. Only models with contextual support |

Multimodal example (guide: `image_url` accepts an http(s) URL or data URL):

```json
{
  "model": "<image-capable embedding model>",
  "input": [{ "content": [
    { "type": "text", "text": "a plate of scones" },
    { "type": "image_url", "image_url": { "url": "https://example.com/scones.jpg" } }
  ]}],
  "encoding_format": "float"
}
```

## Response contract

```json
{
  "object": "list",
  "id": "<response id>",
  "model": "openai/text-embedding-3-small",
  "data": [
    { "object": "embedding", "index": 0, "embedding": [0.0123, -0.0456, …] },
    { "object": "embedding", "index": 1, "embedding": [ … ] }
  ],
  "usage": { "prompt_tokens": 14, "total_tokens": 14, "cost": 0.00000028 }
}
```

- `data[].embedding` is a float array, or a base64 string when
  `encoding_format: "base64"` (decode as little-endian float32, the OpenAI
  convention — verify against the model before relying on it).
- `data[].index` is the position in `input`. For contextual input, `index`
  counts across all chunks and `document_index` gives the source document.
  OpenRouter flattens providers' nested per-document responses into this
  single list.
- `usage`: `prompt_tokens`, `total_tokens` (required), `cost`,
  `cost_details`, `is_byok`, and `prompt_tokens_details`
  (`text_tokens`, `image_tokens`, `audio_tokens`, `video_tokens`,
  `file_tokens`) only when the input mixes 2+ modalities and the provider
  reports them.
- Sort by `index` before zipping with inputs; do not assume order.

## Workflow

1. Pick a model from the endpoint-filtered catalog; record its vector size
   from a first call (or docs) and size the vector store to it.
2. Batch inputs per request within the model's `context_length` per item;
   chunk long documents at semantic boundaries.
3. Store vectors with model id (and `dimensions` if set). Vectors from
   different models or dimensions are not comparable — re-embed on change.
4. Embed queries with the query-side `input_type` when the model uses one.
5. Use cosine similarity; optionally rerank top-k with [rerank.md](rerank.md).

## Edge cases

- Embeddings are deterministic per model; cache by (model, dimensions,
  input_type, text hash).
- Text beyond a model's input limit may be truncated or rejected depending on
  provider — chunk instead of relying on either.
- The OpenAPI lists a `text/event-stream` response only to state that
  embeddings do not stream.
- Provider fallback can change the serving provider; the vector space is the
  model's, but confirm with the vendor that providers serve the same
  weights/precision when strict reproducibility matters.

## Errors and retries

| HTTP | Cause | Action |
|---|---|---|
| 400 | Bad `input` shape, unsupported `dimensions`/`input_type`/modality | Fix; no retry |
| 401 / 402 / 403 | Key, credits, permission | [errors.md](errors.md) |
| 404 | Not an embedding model / no endpoint | Re-check catalog |
| 408, 499, 504, 524 | Timeout / client closed / upstream deadline | Retry with smaller batch |
| 413 | Batch too large | Split |
| 429, 500, 502, 503, 529 | Transient | Backoff; `provider.allow_fallbacks` |

Embedding calls have no side effects, so retries are safe.

## Related

- [rerank.md](rerank.md) — second-stage relevance scoring
- [model-list.md](model-list.md) — catalog filters
- Contrast: `../openai/embeddings.md`, `../gemini/embeddings.md`
- [README.md](README.md)
