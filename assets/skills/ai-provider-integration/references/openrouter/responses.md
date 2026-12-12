# OpenRouter — Responses API (stateless)

`POST https://openrouter.ai/api/v1/responses` — OpenAI Responses-shaped
("OpenResponses") text generation across OpenRouter models, with typed
output items and typed SSE events.

Verified 2026-12-10 against OpenAPI operation `createResponses`
(<https://openrouter.ai/openapi.json>, tags `Responses`, `beta.responses`)
and the guides [Responses overview](https://openrouter.ai/docs/api_reference/responses/overview),
[Basic usage](https://openrouter.ai/docs/api_reference/responses/basic-usage),
[Error handling](https://openrouter.ai/docs/api_reference/responses/error-handling).
Anonymous probe on 2026-12-10: `401`. No authenticated call was made. The
provider-neutral Open Responses standard is upstream-only (see
[README.md](README.md)).

## Responses vs Chat Completions on OpenRouter

| | [Chat Completions](chat-completion.md) | Responses |
|---|---|---|
| Input | `messages[]` | `input` (string or item array) + `instructions` |
| Output | `choices[].message` | `output[]` typed items (`message`, `function_call`, reasoning, …) |
| Stream | `data:` chunks with `choices[].delta`, `[DONE]` | Typed events (`response.*`) |
| State | Client replays history | **Client replays history — stateless**; `store: true` or `previous_response_id` → `400` |
| Conversational audio output | Yes (`modalities` + `audio`) — [audio.md](audio.md) | **No**: `audio` is not accepted; `modalities` is `text`/`image` |
| Audio input | `input_audio` part, many formats | `input_audio` part; guide lists `wav` and `mp3` only |
| Server compaction | — | `context_management` for OpenAI models served by OpenAI/Azure only; dropped elsewhere |

Prefer Responses when the adapter already speaks OpenAI Responses items
(reasoning items, function-call items) and the target model is listed with
`/api/v1/responses` in its catalog `endpoints`. Prefer Chat Completions for
conversational audio output and the widest model coverage.

## Endpoint + auth

`Authorization: Bearer $OPENROUTER_API_KEY`; optional attribution headers
`HTTP-Referer`, `X-Title` as on chat.

## Discover models

```bash
curl -sS 'https://openrouter.ai/api/v1/models?endpoints=/api/v1/responses&supported_parameters=tools' \
  | jq '.data[] | {id, supported_parameters}'
```

`supported_parameters` is a union across providers; per-provider support is
in `/api/v1/models/{author}/{slug}/endpoints` ([model-list.md](model-list.md)).

## Request contract

```bash
curl -sS https://openrouter.ai/api/v1/responses \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "openai/gpt-4o-mini",
    "instructions": "Answer in one sentence.",
    "input": [
      { "type": "message", "role": "user",
        "content": [{ "type": "input_text", "text": "What is OpenRouter?" }] }
    ],
    "max_output_tokens": 200
  }'
```

| Field | Notes |
|---|---|
| `model` | Required; full slug |
| `input` | Required; string, or items. User text = `input_text`; replayed assistant text = `output_text`; images/audio/files as input parts |
| `instructions` | System-level instructions |
| `stream` | `true` → SSE typed events |
| `tools`, `tool_choice`, `parallel_tool_calls`, `max_tool_calls` | Function tools plus OpenRouter server tools (e.g. `openrouter:web_search`); `max_tool_calls` caps server-tool steps (default and max 30) |
| `reasoning`, `text`, `include` | OpenAI-style reasoning/text-format/include controls; support is per model (`supported_parameters`) |
| `store` | Only `false` (default) accepted |
| `previous_response_id` | Must be null; send full history instead |
| `models`, `provider`, `route`, `plugins`, `session_id` | OpenRouter routing/fallback/plugins; `session_id` is also the sticky-routing key |
| `prompt_cache_key`, `service_tier`, `safety_identifier`, `user` | Caching hint, tier (`fast` = `priority`), abuse attribution |

Multi-turn: append the previous turn's assistant output (as `output_text`
items, plus any function-call/output and reasoning items the model requires)
to `input` on the next request.

## Response contract

```json
{
  "id": "gen-1794947580-aB47fruOzZLs4Q1yYYEw",
  "object": "response",
  "model": "openai/gpt-4o-mini",
  "status": "completed",
  "output": [
    { "type": "message", "id": "msg_…", "role": "assistant", "status": "completed",
      "content": [{ "type": "output_text", "text": "OpenRouter is …", "annotations": [] }] }
  ],
  "error": null,
  "incomplete_details": null,
  "usage": { "input_tokens": 12, "output_tokens": 45, "total_tokens": 57 }
}
```

- Concatenate `output_text` parts from `message` items; handle
  `function_call` items as tool requests (see [tools.md](tools.md) for the
  loop rules).
- `status` can be `completed`, `incomplete` (read `incomplete_details`), or
  `failed` (read `error` and `error_type`).
- `usage` carries `input_tokens`, `output_tokens`, `total_tokens`, and when
  present `cost`, `server_tool_use_details` (`tool_calls_requested`,
  `tool_calls_executed`, `web_search_requests`), and for managed
  multi-turn deferred-tool runs `deferred_tools_details` (summed across
  turns). Usage is returned without any opt-in flag.

## Streaming

Typed SSE `data:` events, discriminated by `type`. Read the terminal event,
not the transport close.

```text
data: {"type":"response.created","response":{…,"status":"in_progress"}}
data: {"type":"response.output_item.added",…}
data: {"type":"response.output_text.delta","item_id":"…","output_index":0,"content_index":0,"delta":"Hello","sequence_number":4}
…
data: {"type":"response.completed","response":{…,"usage":{…}}}
```

- OpenAPI enumerates `response.output_text.delta`/`.done`,
  `response.function_call_arguments.delta`/`.done`,
  `response.reasoning_*`, `response.refusal.*`, tool-call progress events,
  and the terminal `response.completed`, `response.incomplete`,
  `response.failed`.
- **Discrepancy (2026-12-10):** the Basic-usage guide's sample stream shows
  `response.content_part.delta` and `response.done` followed by
  `data: [DONE]`; neither event name appears in the OpenAPI enum. Follow the
  OpenAPI names, ignore unknown event types, and tolerate a trailing
  `[DONE]` line.
- Use `sequence_number` for ordering/dedup; use a per-chunk idle timeout.

## Errors

```json
{ "error": { "code": "invalid_prompt", "message": "Missing required parameter: 'model'." },
  "metadata": null }
```

| `error.code` | HTTP | Meaning |
|---|---|---|
| `invalid_prompt` | 400 | Validation or context length |
| `rate_limit_exceeded` | 429 | Backoff |
| `image_content_policy_violation` | 403 | Content filter |
| `permission_denied` | 403 | Policy gate (plugin block, HIPAA refusal) |
| `server_error` | 500+ | Auth failure, provider down/overloaded, timeout — **lossy** |

`server_error` collapses many causes (including authentication). Failed
responses also carry a top-level `error_type` with the canonical OpenRouter
type (`authentication`, `rate_limit_exceeded`, `provider_overloaded`,
`timeout`, …); branch on `error_type` when present. Retry policy:
[errors.md](errors.md).

## Edge cases

- `store`/`previous_response_id` rejection is deliberate, not a transient
  error — do not retry; replay history.
- A model listed for chat may not list `/api/v1/responses`; check
  `endpoints` before routing an adapter here.
- `context_management` compaction items must be replayed in `input`; other
  providers drop the field silently.
- The SDK namespace `beta.responses` is a deprecated alias of `responses`;
  the HTTP path is the same.

## Related

- [chat-completion.md](chat-completion.md), [stream.md](stream.md), [tools.md](tools.md)
- [messages.md](messages.md) — Anthropic-shaped alternative
- Contrast: `../openai/responses.md`
- [README.md](README.md)
