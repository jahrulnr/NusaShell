# OpenAI — service tiers (Standard, Flex, Fast, Ultrafast)

`service_tier` picks the processing lane of one request. Same field on
Responses (`/v1/responses`) and Chat Completions (`/v1/chat/completions`);
Ultrafast is documented for Responses only (HTTP and WebSocket).

```json
{"model": "gpt-6.1-sol", "input": "…", "service_tier": "flex"}
```

**API key on `api.openai.com` only.** The ChatGPT-plan / Codex backend and
Codex agents over ACP are a different product and do not take `flex` (see
`../codex/`). Never offer Flex for a subscription sign-in.

| Value | Lane | Price vs Standard | Models |
|---|---|---|---|
| `default` | Standard | 1× | all |
| `flex` | Flex: slower, may be out of capacity | **0.5×** (input, cached input, output) | models with a Flex price; **not** GPT-6.2 Astra/Sol |
| `priority` or `fast` | Fast (was "Priority processing") | 2× | supported models; no fine-tuned models or embeddings |
| `ultrafast` | Ultrafast, own rate limits | 3–6× | `gpt-6.2-astra`, `gpt-6.2-sol`, `gpt-6-astra`, `gpt-6.1-sol` |

Omitted or `auto`: the OpenAI project's own tier setting applies.

Ultrafast on GPT-6.2 Astra/Sol is 3× until 2027-02-28 (Pacific), then 6×;
it is already 6× on `gpt-6-astra` and `gpt-6.1-sol`.

Prices and model lists checked 2026-12-24 — verify before quoting them:
[pricing](https://developers.openai.com/api/docs/pricing),
[Flex](https://developers.openai.com/api/docs/guides/flex-processing),
[Fast](https://developers.openai.com/api/docs/guides/priority-processing),
[Ultrafast](https://developers.openai.com/api/docs/guides/ultrafast-mode).

## A tier the model does not serve

Expect a 4xx when the model (or project, or data residency) does not take the
tier, e.g. `flex` on GPT-6.2 Sol. OpenAI's guides do not document the status
or code for it, so read the error body rather than matching one value.

- Do not retry it unchanged, and do not confuse it with 429
  `flex_unavailable`, which is a capacity error on a supported model.
- Show the provider's message and let the user pick another tier or model.
  Switch tiers automatically only when they allowed it: the price changes.
- No endpoint lists tiers per model, so a UI cannot reliably filter the
  choice up front.

## Flex

The cheap lane for work that can wait: background jobs, evals, enrichment,
non-interactive agent runs.

- **Beta, being wound down.** It stays on supported models, will not come to
  new ones, and has no announced retirement date. Keep the tier a setting the
  user can change, not a hard-coded default.
- **No capacity:** HTTP 429 with code `flex_unavailable`; the attempt is not
  billed. Stop when `x-should-retry` is `false`; otherwise wait
  `retry-after-ms`, then `Retry-After`, else exponential backoff with jitter.
  Turn off the SDK's own retries if you run this loop yourself.
- **Falling back** to `default` costs twice as much: do it only when the user
  allowed it.
- **Timeouts:** the official SDKs default to 10 minutes; OpenAI's Flex
  examples use 15. Do not put a short total timeout on a Flex call.

## Fast and Ultrafast

- The response's `service_tier` says which lane actually served it. A Fast
  request over the ramp-rate limit can be downgraded to `default`; bill and
  report from the response, not from what you asked for.
- On GPT-5.6 and earlier a `fast` request answers `priority`.
