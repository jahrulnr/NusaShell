# Modality taxonomy and wire lifecycles

Provider-neutral map of **what a model produces** and **how that output
travels**. Read it before choosing an endpoint family for anything other than
plain text chat, then read the selected provider's router for the concrete
wire. It does not define any provider's paths: those live in each provider's
own references, and the per-provider support status lives in
[provider-matrix.md](provider-matrix.md#modality-support).

Derived 2026-12-10 from the provider references in this skill. OpenRouter's
catalog is used as the upper-bound example because it currently exposes the
broadest output taxonomy (`../openrouter/model-list.md`); its category names
are not a standard other providers follow.

## Output categories

Classify the task by the output it needs, not by the model family. One model
can sit in several categories (a chat model that also returns images or
audio), and one category can be served by several wire shapes.

| Category | Output | Typical request shape | Typical delivery | Not the same as |
|---|---|---|---|---|
| Text generation | Text, tool calls, structured JSON | Messages/turns + tools | Unary JSON or SSE token stream | Decisions (no generated text) |
| Conversational audio | Spoken reply (plus transcript) from a chat-capable model | Chat turns + output-modality + voice/format | SSE with base64 audio deltas, or a realtime socket | Dedicated TTS (fixed text in, audio out) |
| Image generation / edit | Image bytes | Prompt + optional reference images | Unary JSON (base64 or signed URL), partial-image SSE, or async job | Image *input* to a chat model |
| Video generation | Video file | Prompt + optional frame/reference media | Async job: submit → poll/webhook → download | Video *input* to a chat model |
| Speech (TTS) | Audio for a given text | Text + voice + format | Raw audio bytes, timed JSON, SSE audio deltas, or async job | Conversational audio |
| Music | An audio track (song or clip), often with generated lyrics or a song plan as text | Text prompt + optional lyrics, images, duration, instrumental reference | Unary JSON with an inline base64 audio part, or SSE audio deltas on a chat-family endpoint | Speech (TTS): there is no fixed text to read; Conversational audio: there is no chat reply |
| Transcription (STT) | Text (+ timestamps, speakers) for given audio | Audio upload (multipart, base64 JSON, or URL) | Unary JSON | Audio *input* to a chat model |
| Embeddings | Vectors | Strings, token arrays, or multimodal parts | Unary JSON (float array or base64) | Rerank (scores a query against documents) |
| Rerank | Relevance score per document | Query + documents + `top_n` | Unary JSON sorted by score | Embedding similarity computed client-side |
| Decisions | Typed judgments with probabilities | State + typed questions | Unary JSON, one answer per question | Classification prompts parsed from text |
| Extraction | Typed field values with spans/confidence | State/assets + typed field specs | Unary JSON, one answer per field | Structured outputs from a text model |

Rules that follow from the table:

- **Input modality ≠ output modality.** "Supports audio" can mean audio input
  to chat, conversational audio output, dedicated TTS, dedicated STT, or
  music generation. Five different contracts; never let one flag stand for
  all of them.
- **Dedicated endpoint vs chat-family endpoint.** A dedicated endpoint
  (`speech`, `transcription`, `images`, `videos`, `embeddings`, `rerank`)
  has its own body, response, pricing unit, and limits. A chat-family
  endpoint carries extra modalities as content parts or output modalities.
  Pick dedicated when the task is a pure transform; pick chat-family when
  the model must reason over or converse about the media.
- **Membership is per model, not per family.** A catalog can list one model
  under several output categories, and a category can be served only on a
  batch or alpha surface for some models. Filter by the endpoint a model
  actually serves, not by its name.
- **Judgment vs generation.** Decisions and extraction models return
  probabilities and typed values, never free text. A generative model can
  propose candidates; a decision model can pick among them.

## Capability negotiation per category

Extend the record in [capability-contract.md](capability-contract.md) with
the category-specific fields below. Treat every `unknown` as disabled.

| Category | Load-bearing capability fields |
|---|---|
| Text | context/output limits, tools, structured output, reasoning replay, caching, stream terminator |
| Conversational audio | input audio formats, output voices/formats, whether output requires streaming, transcript placement |
| Image | sizes/aspect ratios/resolutions, reference-image count, edit/mask support, output formats, streaming, URL vs inline delivery, async jobs |
| Video | durations, resolutions, aspect ratios, frame/reference inputs, audio generation, continuation/edit tasks, webhook support |
| Speech | voices, output formats and default, speed/instructions, timestamps, SSE framing, voice cloning/reference inputs, character limits |
| Music | accepted prompt inputs (text, lyrics, images, instrumental audio), duration/length limits, output format and sample rate, single-turn vs multi-turn editing, watermark/provenance, blocked-request signal (HTTP error vs 200-without-audio) |
| Transcription | accepted input shapes (multipart/base64/URL), size and duration caps, formats, timestamps, diarization, language hint, biasing terms |
| Embeddings | dimensions (fixed or reducible), encoding, input type (query/document), multimodal inputs, batch size, normalization |
| Rerank | document shape (text/structured/image), max documents and tokens, `top_n`, score scale (not comparable across models) |
| Decisions | question types, media parts accepted in state, key-name rules, refusal behavior, probability fields present |
| Extraction | field types, null threshold, span units, asset formats, reference-date support |

Discover these from the provider's typed catalog or per-endpoint listing when
it has one; otherwise from the endpoint reference plus a minimal probe. A
parameter absent from a typed capability listing is unsupported for that
endpoint — do not send it and hope it is ignored.

## Delivery and lifecycle patterns

Most non-text outputs use one of five delivery shapes. Implement the shape,
not the provider name.

| Pattern | Signals | Client obligations |
|---|---|---|
| Unary JSON | `200` + JSON body | Parse typed result; read usage/cost from the body |
| Raw bytes | `200` + `audio/*`, `video/*`, `image/*` body | Check `Content-Type` before writing a file; a non-2xx body is JSON error, never media |
| Stream (SSE) | `text/event-stream`; typed `data:` events | Reset the idle timeout on progress; follow the endpoint's encoding boundaries; treat an in-stream `error` event as failure |
| Signed URL | JSON carrying a time-limited download URL and its expiry | Treat the URL as a bearer secret; download before expiry; never log or share it |
| Async job | Accepted response (often `202`) with a job id and a status/polling location; terminal statuses | Persist the job id with its owner, poll with backoff or receive a webhook, stop on terminal states, download with auth when required |

For base64 carried in event payloads, decode each delta separately only if
its contract guarantees independently encoded deltas. Otherwise reassemble
the base64 text for each output stream before decoding. For progressive
playback of one continuous base64 stream, decode complete four-character
groups, carry the remainder to the next event, and handle final padding
according to the wire contract. Event boundaries alone do not establish
base64 boundaries.

### Async job lifecycle

```text
submit → accepted (job id, status location, queued state)
  → poll the status location (backoff; honor 429/Retry-After)
      queued → running → succeeded | failed | cancelled | expired
  → on success: download outputs (authenticated content URL or signed URL)
  → on any other terminal state: surface the error, stop polling
```

Status names, the accepted status code, and where the polling location
appears differ per provider — map them in the adapter (OpenRouter's concrete
mapping: `../openrouter/video.md`, `../openrouter/images.md`,
`../openrouter/tts.md`).

- Use a returned polling URL exactly as given; it may point to a different
  (e.g. regional) host than the submit request.
- Record which end user owns each job id and check ownership before acting
  on an id a client supplies.
- A job deadline belongs to the product, not the HTTP client: keep polling a
  job the provider has not finished, but bound the wait and offer a "still
  running" state.
- Webhooks are an optimization, not a replacement: verify signatures over the
  raw body, reject stale timestamps, deduplicate by the idempotency key, and
  keep a fallback poll for deliveries that exhaust their retries.
- Outputs are retained for a limited window; download and store what the
  product needs before it expires.

## Related

- Per-provider status: [provider-matrix.md](provider-matrix.md#modality-support)
- Capability record and fallback rules: [capability-contract.md](capability-contract.md)
- Webhook handling: [hooks.md](hooks.md)
- Concrete reference provider: `../openrouter/README.md`
