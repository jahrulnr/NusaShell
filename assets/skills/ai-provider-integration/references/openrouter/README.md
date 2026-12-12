# OpenRouter guides

Language-agnostic HTTP guidance for OpenRouter. Read **only** the file for
the API you need. OpenRouter is this skill's most complete concrete provider
reference for non-text outputs; its category names and paths are examples of
one provider's contract, not a universal shape — provider-neutral taxonomy
and job lifecycles live in `../_shared/modalities.md`.

Several files are ported from
[OpenRouterTeam/skills](https://github.com/OpenRouterTeam/skills)
(`openrouter-*` API skills); the 2026-12-10 additions (Responses, Messages,
Embeddings, Rerank, conversational audio, Decisions, Extractions) were
written or adapted from the official OpenAPI document and guides, each
dated in its header. TS SDK / agent scaffolding skills
(`openrouter-typescript-sdk`, `openrouter-agent-migration`, `create-*-agent`,
`*-ori-*`) are **not** ported. The **Open Responses** standard
(provider-agnostic `/v1/responses` protocol, upstream `open-responses` skill,
openresponses.org) is also upstream-only.

## Router by output category

Category = the model's `architecture.output_modalities` value
([model-list.md](model-list.md#output-modality-taxonomy)). A model can sit
in several categories; route by the endpoint it serves.

| Category | Endpoint(s) | Read |
|---|---|---|
| `text` — Chat Completions (OpenAI-shaped) | `POST /api/v1/chat/completions` | [chat-completion.md](chat-completion.md) → [stream.md](stream.md), [tools.md](tools.md) |
| `text` — Responses (stateless) | `POST /api/v1/responses` | [responses.md](responses.md) |
| `text` — Messages (Anthropic-shaped) | `POST /api/v1/messages` | [messages.md](messages.md) |
| `image` | `POST /api/v1/images`, `/images/jobs` (async) | [images.md](images.md) |
| `video` | `POST /api/v1/videos` (async) | [video.md](video.md) |
| `speech` — dedicated TTS | `POST /api/v1/audio/speech`, `/audio/speech/jobs` | [tts.md](tts.md) |
| `transcription` — dedicated STT | `POST /api/v1/audio/transcriptions` | [stt.md](stt.md) |
| `audio` — audio in/out on chat models | `POST /api/v1/chat/completions` + `modalities`/`audio` | [audio.md](audio.md) |
| `embeddings` | `POST /api/v1/embeddings` | [embeddings.md](embeddings.md) |
| `rerank` | `POST /api/v1/rerank` | [rerank.md](rerank.md) |
| `decisions` — typed judgments (alpha) | `POST /api/alpha/decisions`, `POST /api/v1/systemone` | [decisions.md](decisions.md) → [decisions-design.md](decisions-design.md) |
| Extractions — typed fields (alpha; served by some `decisions` and `text` models) | `POST /api/alpha/extractions` | [extractions.md](extractions.md) |

**Decisions and Extractions are not text generation.** They return
probabilities and typed values, never prose, and use their own envelope
(`state` + `questions`/`fields`) outside `/api/v1`. Do not send them chat
bodies, and do not parse a chat model's text when the task is a bounded
judgment or field lookup.

## Cross-cutting

| Need | Read |
|---|---|
| Model discovery, filters (`output_modalities`, `input_modalities`, `endpoints`), typed catalogs, variants | [model-list.md](model-list.md) |
| Async job lifecycle (images/TTS/video), signed URLs, webhooks | `../_shared/modalities.md` (#async-job-lifecycle) + the category file |
| Errors, `error_type`, 402 `limit_source`, retries | [errors.md](errors.md) |
| Per-request cost/latency/content by generation id | [generations.md](generations.md) |
| Usage / spend (management key) | [analytics.md](analytics.md) |
| Benchmark rankings | [benchmarks.md](benchmarks.md) → [benchmarks-api.md](benchmarks-api.md) |
| Browser PKCE sign-in | [oauth.md](oauth.md) |

Batch API (`/api/v1/batches`, `:batch` model variants) is mentioned only for
discovery in [model-list.md](model-list.md); no batch reference is written
here yet.

Parent skill routing: `../../SKILL.md`.
OpenAI counterparts: `../openai/`.
Provider matrix: `../_shared/provider-matrix.md`.
Optional implementation cross-check: `../_shared/sample-implementations.md`
(LiteLLM `llms/openrouter/` + cookbook notebook).
