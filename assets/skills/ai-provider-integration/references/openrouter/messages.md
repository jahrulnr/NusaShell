# OpenRouter — Messages API (Anthropic-compatible)

`POST https://openrouter.ai/api/v1/messages` — the Anthropic Messages request
and response shape, served for OpenRouter text models (not only Claude),
with OpenRouter routing extras.

Verified 2026-12-10 against OpenAPI operation `createMessages`
(<https://openrouter.ai/openapi.json>, tag `Anthropic Messages`), the
[API reference page](https://openrouter.ai/docs/api/api-reference/anthropic-messages/create-a-message),
and the [Anthropic Agent SDK guide](https://openrouter.ai/docs/guides/community/anthropic-agent-sdk).
Anonymous probe on 2026-12-10: `401` with an Anthropic-style error body
(`{"type":"error","error":{"type":"authentication_error",…}}`). No
authenticated call was made.

Native Anthropic contract (the shape this mirrors): `../anthropic/messages.md`.

## When to use it

- Existing code or agents written against the Anthropic Messages wire
  (`tool_use`/`tool_result`, `thinking` blocks, named SSE events) that should
  run through OpenRouter billing/routing.
- Tools that read `ANTHROPIC_BASE_URL`: the guide sets
  `ANTHROPIC_BASE_URL=https://openrouter.ai/api`,
  `ANTHROPIC_AUTH_TOKEN=<OpenRouter key>`, and `ANTHROPIC_API_KEY=""`
  (explicitly empty) so the client sends the key as a Bearer token.

Catalog check: on 2026-12-10 every chat-served text model also listed
`/api/v1/messages` in `endpoints`; confirm per model with
`GET /api/v1/models?endpoints=/api/v1/messages`.

## Endpoint + auth

| Header | Value |
|---|---|
| `Authorization` | `Bearer $OPENROUTER_API_KEY` — the only scheme in OpenAPI |
| `Content-Type` | `application/json` |
| `X-OpenRouter-Metadata` | Optional `enabled` → routing metadata under `openrouter_metadata` |

`x-api-key` and `anthropic-version` are Anthropic-native headers; the
OpenRouter OpenAPI documents neither. Whether they are accepted or ignored
was not verified — send Bearer auth.

## Request contract

```bash
curl -sS https://openrouter.ai/api/v1/messages \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "anthropic/claude-sonnet-4.5",
    "max_tokens": 512,
    "system": "Answer briefly.",
    "messages": [{ "role": "user", "content": "Name three uses of a rerank model." }]
  }'
```

| Field | Notes |
|---|---|
| `model`, `messages` | **Only required fields** in OpenRouter's schema |
| `max_tokens` | Optional here (required on native Anthropic). Set it anyway for portability and output control |
| `system` | String or text-block array |
| `tools`, `tool_choice`, `thinking`, `output_config`, `stop_sequences`, `temperature`, `top_p`, `top_k`, `metadata`, `cache_control`, `speed`, `service_tier` | Anthropic semantics; per-model support varies — check `supported_parameters` |
| `models` | OpenRouter fallback list |
| `fallbacks` | ≤3 `{model}` entries, OpenRouter multi-model routing; **cannot be combined with `models`** |
| `provider`, `route`, `plugins`, `session_id`, `user`, `trace` | OpenRouter routing/observability |
| `deferred_tools`, `mcp_servers`, `stop_server_tools_when` | OpenRouter-run server-tool loop (MCP tools run as `openrouter:mcp`; the response then carries no `mcp_tool_use` blocks) |

Use OpenRouter model slugs (`anthropic/…`, `openai/…`), not Anthropic's
bare ids.

## Response contract

Anthropic shape: `{ id, type: "message", role: "assistant", model, content:
[blocks], stop_reason, stop_sequence, usage }`, where content blocks are
`text`, `tool_use`, `thinking`/`redacted_thinking`, and server-tool blocks.
With `X-OpenRouter-Metadata: enabled`, routing details appear under
`openrouter_metadata`.

## Streaming

`stream: true` → named SSE events, no `[DONE]`:

```text
event: message_start
event: content_block_start
event: content_block_delta   data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}
event: content_block_stop
event: message_delta         (stop_reason, cumulative usage)
event: message_stop
event: ping | error
```

Parse exactly as the native stream: `../anthropic/stream.md`.

## Errors

```json
{ "type": "error",
  "error": { "type": "invalid_request_error", "message": "…", "error_type": "invalid_request" },
  "request_id": null }
```

- `error.type` uses Anthropic names (`invalid_request_error`,
  `authentication_error`, `permission_error`, `not_found_error`,
  `rate_limit_error`, `api_error`, `overloaded_error`, plus
  `billing_error`, `timeout_error`).
- `error.error_type` carries OpenRouter's canonical type; prefer it for
  branching. Optional `metadata`/`openrouter_metadata` may accompany it.
- Documented statuses: 400, 401, 403, 404, 429, 500, 503, 529. Retry 429,
  5xx, 529 with backoff; see [errors.md](errors.md).

## Limitations and differences from native Anthropic

- Requests to non-Anthropic models are translated; Anthropic-only features
  (thinking signatures, `cache_control` breakpoints, server tools) behave
  only where the serving provider supports them. Do not assume a
  `thinking` block or `signature` from a translated model.
- Anthropic's own `/v1/models`, Batches, Files, and token-counting routes are
  not part of this endpoint; use OpenRouter's catalog and batch surfaces.
- Fallbacks may change the serving model mid-conversation; replaying opaque
  signatures to a different model can fail — see `../anthropic/thinking.md`.

## Related

- [responses.md](responses.md), [chat-completion.md](chat-completion.md)
- [model-list.md](model-list.md) — `endpoints=/api/v1/messages`
- [README.md](README.md)
