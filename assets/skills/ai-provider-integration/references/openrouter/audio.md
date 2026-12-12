# OpenRouter — Conversational audio (audio in/out on chat models)

Audio handled **by a chat-family model**: send audio as input parts, and/or
receive a spoken reply plus its transcript through Chat Completions. This is
OpenRouter's `audio` output modality. It is neither dedicated TTS
([tts.md](tts.md), output modality `speech`) nor dedicated STT
([stt.md](stt.md), output modality `transcription`).

Verified 2026-12-10 against the
[Audio guide](https://openrouter.ai/docs/guides/overview/multimodal/audio),
OpenAPI schemas `ChatRequest`, `ChatContentAudio`, `ChatStreamDelta`,
`ChatAudioOutput` (<https://openrouter.ai/openapi.json>), and an anonymous
catalog read. No authenticated call was made.

## Which surface?

| Need | Use | Output modality |
|---|---|---|
| Fixed text → audio file/stream, voices, timestamps | [tts.md](tts.md) `/audio/speech` | `speech` |
| Audio file → transcript (timestamps, speakers) | [stt.md](stt.md) `/audio/transcriptions` | `transcription` |
| Model listens to audio and reasons/answers in text | this page, audio **input** | any text model with `audio` input |
| Model answers **in voice** (and text transcript) | this page, audio **output** | `audio` |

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
- `delta.audio.data` — base64 audio. The guide concatenates all base64
  strings and decodes once. Whether each chunk is independently decodable
  is not documented, so for progressive playback buffer the base64 text and
  decode only whole 4-character groups.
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
- Provider-neutral taxonomy: `../_shared/modalities.md`
- [README.md](README.md)
