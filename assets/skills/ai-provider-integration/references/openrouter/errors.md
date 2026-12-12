# OpenRouter — Errors, retries, credits

Verified 2026-12-10 against the
[Errors and debugging guide](https://openrouter.ai/docs/api_reference/errors-and-debugging),
the [Responses error guide](https://openrouter.ai/docs/api_reference/responses/error-handling),
OpenAPI error schemas (`ApiErrorType`, `AnthropicMessagesErrorResponse`),
and anonymous probes (401/400 bodies quoted below).

## Error envelopes by surface

| Surface | Envelope | Canonical type lives at |
|---|---|---|
| Chat Completions, most `/api/v1/*` and `/api/alpha/*` | `{"error":{"code":<int>,"message":"…","metadata":{…}}}` | `error.metadata.error_type` (when a provider error interrupts generation) |
| Validation on some media/catalog routes | `{"success":false,"error":{"name":"ZodError","message":"[…]"}}` — `message` is a JSON array string naming the bad path | — |
| Responses | `{"error":{"code":"invalid_prompt","message":"…"},"metadata":null}`; failed objects add top-level `error_type` | top-level `error_type` |
| Messages (Anthropic-shaped) | `{"type":"error","error":{"type":"authentication_error","message":"…","error_type":"…"},"request_id":…}` | `error.error_type` |

Canonical `error_type` values (OpenAPI `ApiErrorType`, stable across
formats): `context_length_exceeded`, `max_tokens_exceeded`,
`token_limit_exceeded`, `string_too_long`, `authentication`,
`permission_denied`, `payment_required`, `rate_limit_exceeded`,
`provider_overloaded`, `provider_unavailable`, `invalid_request`,
`invalid_prompt`, `not_found`, `precondition_failed`, `payload_too_large`,
`unprocessable`, `content_policy_violation`, `refusal`, `invalid_image`,
`image_too_large`, `image_too_small`, `unsupported_image_format`,
`image_not_found`, `image_download_failed`, `server`, `timeout`, `unmapped`.
Branch on `error_type` when present; HTTP status and surface-specific codes
are lossier (Responses collapses auth failures into `server_error`).

Some routes validate the body **before** authenticating (2026-12-10:
`/videos`, `/audio/speech`, `/audio/speech/jobs` returned `400` to an empty
anonymous body). A `400` therefore does not prove the key is valid.

## Status codes

| HTTP | Meaning | Action |
|---|---|---|
| 400 | Bad request / unsupported param for the routed endpoint / Zod | Fix body — never blind-retry |
| 401 | Bad or missing key | Fix credentials |
| 402 | Credits/spend. See `error.metadata.limit_source` below | Usually not retryable |
| 403 | Permission, guardrail/moderation block, key spend cap, management-key-only route | Fix key type, policy, or cap |
| 404 | Unknown model/route/generation, or no endpoint after data-policy filtering | Fix slug/id/policy |
| 408 | Timeout (e.g. analytics, embeddings) | Narrow/split; retry |
| 409 / 410 | Async job conflict / expired content (video) | See [video.md](video.md) |
| 413 | Payload too large | Compress/split |
| 429 | Rate limit (key/model/free tier) | Backoff; honor `Retry-After` within budget |
| 499 | Client closed request | Your cancellation |
| 500 | Internal (message masked; `error_type` still present) | Retry with backoff |
| 502 | Model down / invalid upstream response (images: failed, unbilled generation) | Retry; consider fallback |
| 503 | No provider meets routing requirements / unavailable | Retry with `Retry-After`; relax routing |
| 504 / 524 | Upstream deadline / edge timeout | Retry; smaller request |
| 529 | Provider overloaded | Backoff; `provider.allow_fallbacks` |

### 402 and spend limits

`error.metadata.limit_source` distinguishes:

| `limit_source` | Retry? |
|---|---|
| `openrouter_in_flight_budget` | **Transient**: in-flight holds filled the budget. Wait for `Retry-After`, then retry. No SDK retries this automatically |
| `openrouter_credits` | No — add credits, or shrink a single request that exceeds the in-flight ceiling |
| `openrouter_guardrail_budget`, `openrouter_workspace_budget` (budget errors) | No — wait for `resets_at` or raise the budget |
| `openrouter_key_limit` (403) | No — raise the key cap or wait for its window |

A `402` without `Retry-After` is not a wait-and-retry case. Budget errors
also carry `scope`, `limit_usd`, `spend_usd`, `resets_at`, `remedy_hint`;
branch on `limit_source`, not on the hint text.

## Streaming errors

- **Pre-stream:** normal HTTP status + envelope; OpenRouter may already have
  retried another provider.
- **Mid-stream:** status is already `200`; the failure arrives as an SSE
  error event (chat: chunk with top-level `error` and
  `error.metadata.error_type`; Responses: `response.failed`; Messages:
  `event: error`; images/TTS: `{"type":"error"}`). Mark the output failed;
  failover stops once partial output was sent.
- **Non-streaming after acceptance:** the status is also already `200`, so a
  provider failure arrives as an error **body** with status `200`. Check for
  `error` in every 200 body before treating it as a result.

## No content generated

A `200` with empty content can come from cold starts, or from a reasoning
model spending all of `max_tokens` on reasoning (`finish_reason: "length"`,
reasoning tokens ≈ completion tokens) — raise `max_tokens` or cap reasoning;
retrying does not help in that case.

## Fallbacks

`models: ["primary", "backup1", "backup2"]` + `provider` prefs reduce the
blast radius of single-provider outages (Messages: `fallbacks`, not combined
with `models`). Inspect `provider_responses` afterwards
([generations.md](generations.md)).

## Retry policy

Same as the skill's cross-provider rules: retry 408/429/5xx/524/529 and
network errors only; cap `Retry-After`; treat the in-flight-budget `402` as
the one retryable `402`; discard failed-attempt side effects before retry.
Async jobs (images/TTS/video) are retried by **polling**, not resubmitting —
resubmission creates and bills a second job.

## Related

Provider differences → `../_shared/provider-matrix.md`.
OpenAI tier limits → `../openai/errors.md`.
