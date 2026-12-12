# OpenRouter — Rerank

`POST https://openrouter.ai/api/v1/rerank` scores each document against a
query with a cross-encoder-style rerank model and returns them sorted by
relevance. No streaming.

Verified 2026-12-10 against OpenAPI operations `createRerank` and
`listRerankModels` (<https://openrouter.ai/openapi.json>), the
[RAG with Embeddings & Rerank cookbook](https://openrouter.ai/docs/cookbook/evaluate-and-optimize/rag),
and an anonymous live read of `GET /api/v1/rerank/models` (200, 13 models).
Upstream `OpenRouterTeam/skills` has no rerank skill at commit `a110aad`;
this reference is original. No authenticated call was made.

Auth: `Authorization: Bearer $OPENROUTER_API_KEY`.

## Discover rerank models

```bash
curl -sS 'https://openrouter.ai/api/v1/rerank/models' \
  | jq '.data[] | {id, context_length, in: .architecture.input_modalities, pricing}'
# equivalent: /api/v1/models?output_modalities=rerank  or  ?endpoints=/api/v1/rerank
```

- `context_length` bounds query + one document for most rerankers; long
  documents need chunking before rerank.
- `architecture.input_modalities` containing `image` marks a multimodal
  reranker (1 of 13 on 2026-12-10).
- Pricing can be per **request** (`pricing.request`) rather than per token;
  read the pricing object instead of assuming token pricing.

## Request contract

```bash
curl -sS https://openrouter.ai/api/v1/rerank \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "cohere/rerank-v3.5",
    "query": "How do I rotate an API key?",
    "documents": [
      "Billing runs on the first day of each month.",
      "Keys can be rotated from Settings → API keys; old keys stay valid for 24h.",
      "Use provider.order to prefer a provider."
    ],
    "top_n": 2
  }'
```

| Field | Required | Notes |
|---|---|---|
| `model` | yes | Rerank model id |
| `query` | yes | String |
| `documents` | yes | ≥1 item: plain string, or `{ text?, image? }` with at least one of them |
| `top_n` | no | Integer ≥ 1; return only the best N |
| `provider` | no | Routing prefs |
| `user`, `session_id`, `trace` | no | Observability; `user` is never sent to the provider |

Structured/multimodal document (`image` = http(s) URL or `data:image/...`
data URI; only image-capable rerankers):

```json
{ "text": "Red running shoe, size 42", "image": "https://example.com/shoe.jpg" }
```

## Response contract

```json
{
  "id": "<ORID>",
  "model": "cohere/rerank-v3.5",
  "provider": "Cohere",
  "results": [
    { "index": 1, "relevance_score": 0.93,
      "document": { "text": "Keys can be rotated from Settings → API keys; old keys stay valid for 24h." } },
    { "index": 2, "relevance_score": 0.08,
      "document": { "text": "Use provider.order to prefer a provider." } }
  ],
  "usage": { "total_tokens": 61, "search_units": 1, "cost": 0.002 }
}
```

- `results` are **sorted by relevance** (descending). `index` maps back to the
  position in your `documents`; join on it, never on array order.
- `document` echoes the input (`text` and/or `image`).
- `relevance_score` scales are model-specific. Do not compare scores across
  models or reuse a threshold after switching models; recalibrate on your
  data.
- `usage`: `total_tokens`, `search_units` (Cohere-style billing), `cost` —
  each optional.

## Workflow

1. First-stage retrieval (vector search via [embeddings.md](embeddings.md),
   BM25, or both) returns top-k candidates (commonly 20–100).
2. Rerank those candidates with `top_n` set to what the prompt can hold.
3. Apply a model-specific score floor in code, tuned on labelled queries.
4. Feed the reranked texts to the generator; keep `index` for citations.

## Edge cases

- Reranking all documents in a corpus is the wrong tool — cost and latency
  scale with document count; always pre-filter.
- Multimodal documents are rejected by text-only rerankers.
- Duplicate documents get independent scores; dedupe first if they skew
  `top_n`.
- The OpenAPI lists a `text/event-stream` response only to state that rerank
  does not stream.

## Errors and retries

| HTTP | Cause | Action |
|---|---|---|
| 400 | Empty `documents`, bad document shape, image to text-only model | Fix; no retry |
| 401 / 402 / 403 / 404 | Key, credits, permission, model | [errors.md](errors.md) |
| 413 | Too many/large documents | Chunk or reduce candidates |
| 429, 500, 502, 503, 524, 529 | Transient | Backoff; no side effects |

## Related

- [embeddings.md](embeddings.md)
- [decisions.md](decisions.md) — per-item `score` questions are an alternative when relevance needs written criteria
- [model-list.md](model-list.md)
- [README.md](README.md)
