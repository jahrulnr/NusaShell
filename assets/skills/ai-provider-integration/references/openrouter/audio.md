# OpenRouter — Conversational audio and music (audio out on chat models)

Audio handled **by a chat-family model**: send audio as input parts, and/or
receive a spoken reply plus its transcript through Chat Completions. This is
OpenRouter's `audio` output modality. It covers **two different products**:
conversational voice (this page's main subject) and **music generation**
([Music generation](#music-generation) below) — OpenRouter has no separate
music modality; both ride `audio` output on `/api/v1/chat/completions`. It is
neither dedicated TTS ([tts.md](tts.md), output modality `speech`) nor
dedicated STT ([stt.md](stt.md), output modality `transcription`).

Verified 2026-12-10 against the
[Audio guide](https://openrouter.ai/docs/guides/overview/multimodal/audio),
OpenAPI schemas `ChatRequest`, `ChatContentAudio`, `ChatStreamDelta`,
`ChatAudioOutput` (<https://openrouter.ai/openapi.json>), and an anonymous
catalog read. No authenticated call was made. The
[Music generation](#music-generation) section was verified 2026-12-16
against the same guide (re-read), the
[Models API reference](https://openrouter.ai/docs/api_reference/models),
OpenAPI `ChatRequest` (re-read — still no `audio` property), an anonymous
`GET /models?output_modalities=audio` read, and the
[2D game generator cookbook](https://openrouter.ai/docs/cookbook/gaming/2d-game-generator).

## Which surface?

| Need | Use | Output modality |
|---|---|---|
| Fixed text → audio file/stream, voices, timestamps | [tts.md](tts.md) `/audio/speech` | `speech` |
| Audio file → transcript (timestamps, speakers) | [stt.md](stt.md) `/audio/transcriptions` | `transcription` |
| Model listens to audio and reasons/answers in text | this page, audio **input** | any text model with `audio` input |
| Model answers **in voice** (and text transcript) | this page, audio **output** | `audio` |
| Model generates a **song/clip** from a prompt | [Music generation](#music-generation) below | `audio` |

## Discover models

```bash
# Audio output (spoken replies or generated audio from chat endpoints)
curl -sS 'https://openrouter.ai/api/v1/models?output_modalities=audio' \
  | jq '.data[] | {id, in: .architecture.input_modalities, out: .architecture.output_modalities, endpoints}'

# Audio input to chat-family models
curl -sS 'https://openrouter.ai/api/v1/models?input_modalities=audio'
```

On 2026-12-10, four models listed `audio` output, all as `["text","audio"]`
on the chat-family endpoints: two voice-chat models and two music-generation
preview models. So `audio` output ≠ "voice assistant": read each model's
description and input modalities before routing a voice UX to it.

## Audio input

Chat Completions content part (`ChatContentAudio`):

```json
{
  "model": "<model with audio input>",
  "messages": [{ "role": "user", "content": [
    { "type": "text", "text": "Summarise this voicemail." },
    { "type": "input_audio", "input_audio": { "data": "<raw base64>", "format": "wav" } }
  ]}]
}
```

- `data` is base64; the guide says direct URLs are **not** supported for
  audio content.
- Chat Completions accepts any `format` string the provider supports
  (`wav`, `mp3`, `flac`, `m4a`, `ogg`, `aiff`, `aac`, `pcm16`, `pcm24`, …).
- The Responses API accepts `input_audio` with only `wav` or `mp3`
  ([responses.md](responses.md)).
- Billing is per the model's audio-token pricing; long recordings are
  usually cheaper and more accurate through dedicated STT.

## Audio output

Request through **Chat Completions** with `modalities` and `audio`, and
**streaming on** — the guide states audio output requires streaming, and the
Responses API does not accept the `audio` parameter.

```bash
curl -sS -N https://openrouter.ai/api/v1/chat/completions \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "openai/gpt-audio",
    "messages": [{ "role": "user", "content": "Say hello in a friendly tone." }],
    "modalities": ["text", "audio"],
    "audio": { "voice": "alloy", "format": "pcm16" },
    "stream": true
  }'
```

| Field | Notes |
|---|---|
| `modalities` | `["text","audio"]`; OpenAPI enum is `text`, `image`, `audio` |
| `audio.voice` | Provider voice id (e.g. OpenAI voices for OpenAI audio models) |
| `audio.format` | Guide example `pcm16` (raw 16-bit PCM). Other formats are provider-dependent — verify |
| `stream` | `true` (required for audio output per guide) |

**Discrepancy (2026-12-10):** the guide documents the `audio` request object,
but OpenAPI `ChatRequest` has no `audio` property (it does define
`modalities` with `audio`). Typed SDK clients generated from OpenAPI may
drop or reject the field; send it over raw HTTP.

**As implemented (NusaShell completion adapter, checked 2026-12-16):** every
chat turn on a model declaring `audio` output sends `modalities:
["audio","text"]` with `audio: { "voice": "alloy", "format": "wav" }` and
`stream: true` — the `audio` object is sent even though OpenAPI does not
declare it, `stream` is forced on even when the provider's stream
preference is off, and `wav` replaces the guide's `pcm16` example because
the payload then needs no WAV header wrap (see below). Voice and format
are adapter constants, not settings. A provider endpoint without a
verified audio surface is refused with a 400 rather than guessed at.

### Stream anatomy

Normal chat SSE (`data:` lines, `data: [DONE]` terminator,
[stream.md](stream.md)). Audio arrives in `choices[0].delta.audio`
(`ChatAudioOutput`):

```text
data: {"choices":[{"index":0,"delta":{"audio":{"transcript":"Hel"}}}]}
data: {"choices":[{"index":0,"delta":{"audio":{"data":"<base64 chunk>"}}}]}
…
data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{…}}
data: [DONE]
```

- `delta.audio.transcript` — text of what is being spoken; concatenate.
- `delta.audio.data` — base64 audio. Two decode conventions exist in the
  wild: the voice guide concatenates all base64 strings and decodes once,
  while the music cookbook decodes each chunk independently and joins the
  bytes. Providers disagree on chunk boundaries, so keep each chunk
  verbatim until decode time and apply a tolerant rule: strictly
  decodable chunks join per chunk; anything else falls back to the
  concatenated payload (padded alphabet, then raw). Per-chunk decode
  cannot misfire on string fragments — aligned fragments decode to the
  same bytes either way.
- `id` / `expires_at` may appear on the audio object (schema fields); treat
  them as provider references, not download URLs.
- `pcm16` output is headerless: wrap it in a WAV header with the provider's
  sample rate and channel count before saving as `.wav`. The sample rate is
  not in the stream — take it from the provider's documentation for the
  model and verify with a short probe.
- Usage arrives on the final chunk as for any chat stream.

### Lifecycle and cancellation

- Use a per-chunk idle timeout and a product deadline; spoken replies run
  longer than text replies.
- To cancel, close the HTTP connection. Already-generated output may still be
  billed (same as text streaming).
- Play progressively by feeding decoded PCM to the audio sink as it arrives;
  persist the transcript separately for history replay (the next turn's
  assistant message is text, unless the model documents audio replay).
- A mid-stream error event or non-2xx after headers is a failure — do not
  save a partial file as complete.

## Music generation

Music models declare the **same** `audio` output modality as voice-chat
models — there is no `music` modality on OpenRouter (the Models API
reference lists `audio` as "general conversational multimodal models" and
names `google/lyria-3-clip-preview` as an example, checked 2026-12-16). Tell
them apart by the model's `description` and `architecture` fields, not by
the modality flag.

### Which models are music-capable (live check)

Anonymous `GET https://openrouter.ai/api/v1/models?output_modalities=audio`,
checked **2026-12-16** — 4 models total, raw JSON shape per entry:
`{id, architecture.{input,output}_modalities, description, pricing, endpoints}`.
Music-capable ids (descriptions say "music generation"):

| id | output_modalities | pricing | endpoints served |
|---|---|---|---|
| `google/lyria-3-pro-preview` | `["text","audio"]` | `request: "0.08"` ($/song) | chat/completions, completions, messages, responses |
| `google/lyria-3-clip-preview` | `["text","audio"]` | `request: "0.04"` ($/clip) | chat/completions, completions, messages, responses |

Voice-chat models in the same list (for contrast): `openai/gpt-audio`,
`openai/gpt-audio-mini` — token + `audio`/`audio_output` per-unit pricing,
not per-request. **No `:free` music model exists in this list** — both
Lyria entries are paid per request, so the request/response shape below is
documented from the OpenRouter cookbook, not from a live call by this skill.

### Request shape

Chat Completions with `modalities` including `audio` and **`stream: true`**
— audio output requires streaming (same rule as voice; see Audio output
above). The OpenRouter
[2D game generator cookbook](https://openrouter.ai/docs/cookbook/gaming/2d-game-generator)
(checked 2026-12-16) calls `google/lyria-3-clip-preview` with **no `audio`
parameter at all** — no `voice`, no `format`:

```bash
curl -sS -N https://openrouter.ai/api/v1/chat/completions \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "google/lyria-3-clip-preview",
    "modalities": ["audio", "text"],
    "stream": true,
    "messages": [{"role": "user", "content": "Create an instrumental looping soundtrack: upbeat chiptune, no vocals."}]
  }'
```

Whether sending `audio: {voice, format}` to a music model is accepted or
ignored is **unverified as of 2026-12-16** — the cookbook omits it, and the
`audio` request object is still absent from OpenAPI `ChatRequest` (checked
2026-12-16, same discrepancy as noted above). Omit it for music.

### How the audio arrives

Same SSE envelope as voice output: `choices[0].delta.audio.data` carries
base64 chunks, `delta.audio.transcript` may carry text (for music this is
plausibly lyrics/structure — **unverified as of 2026-12-16**, the cookbook
treats only `.data`). The cookbook's decode rule is the per-chunk half of
the tolerant rule above:
decode **each** `delta.audio.data` chunk independently
(`Buffer.from(b64, "base64")` per chunk, then concatenate the **bytes**) —
concatenating raw base64 strings across chunks "corrupts the audio stream at
padding boundaries". Treat per-chunk independence as verified for
`google/lyria-3-clip-preview` by the cookbook recipe; the concatenated
fallback covers providers that split one base64 string mid-chunk. The cookbook saves
the concatenated bytes as `bgm.mp3` and verifies it loads in an `<audio>`
element — so Lyria's stream is an encoded audio file (mp3), **not** the
headerless `pcm16` the voice guide documents for OpenAI audio models. Do not
assume `format: "pcm16"` semantics for music output; record the actual
`Content-Type`/magic bytes of what you save.

### Errors

| Symptom | Cause / fix |
|---|---|
| 400 on `modalities`/`audio` | Model lacks `audio` output, or the upstream rejects the param — music models may reject `audio.voice`/`format` (**unverified as of 2026-12-16**) |
| 200 stream, no `delta.audio.data` | Prompt blocked upstream (artist names, copyrighted lyrics) or model returned text only — check `delta.audio.transcript`/finish reason |
| Garbled file | Base64 concatenated as strings instead of per-chunk decode (cookbook warning) |
| Cost surprise | Lyria bills **per request/song** (`pricing.request`), not per token — a 3-minute song costs the same flat rate; check `usage` |

## Errors

| Symptom | Cause / fix |
|---|---|
| 400 on `audio`/`modalities` | Model lacks `audio` output, or format/voice unsupported |
| Text but no audio deltas | `stream` false, or `modalities` missing `audio` |
| Garbled playback | PCM saved without a header, wrong sample rate, or base64 decoded per chunk across a split |
| 401/402/429/5xx | [errors.md](errors.md) |

## Related

- [tts.md](tts.md), [stt.md](stt.md)
- [chat-completion.md](chat-completion.md), [stream.md](stream.md)
- Same models on Gemini native: `../gemini/music.md`
- Provider-neutral taxonomy: `../_shared/modalities.md`
- [README.md](README.md)
