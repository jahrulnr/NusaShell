# OpenRouter — Speech-to-text (STT)

`POST https://openrouter.ai/api/v1/audio/transcriptions` — dedicated
transcription (output modality `transcription`). Three accepted input
shapes, JSON out.

Verified 2026-12-10 against OpenAPI operations `createAudioTranscriptions`,
`listTranscriptionModels`, `getTranscriptionModel`
(<https://openrouter.ai/openapi.json>), the
[STT guide](https://openrouter.ai/docs/guides/overview/multimodal/stt), and an
anonymous live read of `GET /api/v1/audio/transcriptions/models` (200).
Earlier versions of this file (ported from upstream `openrouter-stt`) said
the endpoint was JSON-only and "not multipart"; that is **no longer true**.
No authenticated call was made.

Auth: `Authorization: Bearer $OPENROUTER_API_KEY`.

Not this page: audio input to a chat model, or spoken replies —
[audio.md](audio.md).

## Input shapes

| Shape | Content-Type | Audio field | Limit / note |
|---|---|---|---|
| Inline base64 | `application/json` | `input_audio: { data, format }` | `data` = raw base64 bytes, **no** `data:` prefix; `format` required |
| Provider-fetched URL | `application/json` | `input_audio: { url, format? }` | Public http(s) URL; provider downloads it, so the inline size cap does not apply; `format` defaults to the URL extension. **Only some providers** |
| OpenAI-style multipart | `multipart/form-data` | `file` (binary) **or** `source_url` | `file` ≤ 25 MB, format from filename/part type; exactly one of `file`/`source_url` |

Multipart compatibility means OpenAI SDK transcription clients work with
base URL `https://openrouter.ai/api/v1` and an OpenRouter key.

## Discover models and parameters

```bash
# Typed catalog: merged parameters + per-endpoint parameters
curl -sS 'https://openrouter.ai/api/v1/audio/transcriptions/models' \
  | jq '.data[] | {id, out: .output_modalities, endpoints: [.endpoints[].provider_slug]}'

curl -sS 'https://openrouter.ai/api/v1/audio/transcriptions/models/openai/whisper-1'

# General catalog (pricing, context) for the same set
curl -sS 'https://openrouter.ai/api/v1/models?output_modalities=transcription'
```

Each entry's `output_modalities[]` item with `type: "transcription"` carries
`supported_parameters`, e.g. `response_format` (`["json","verbose_json"]`
when timestamps are supported), `timestamp_granularities`, `diarize`
(`boolean`), `keyterms` (`array` with `max_items`). `endpoints[]` repeats this
per provider and can be narrower than the merged model view; pin providers
with `provider.only`/`ignore` when you need a parameter only some serve.
URL input support is not surfaced as a catalog parameter in the samples
reviewed — treat it as unknown until a probe succeeds.

## Positive cases

JSON + base64 (keep large payloads off argv):

```bash
jq -n --arg data "$(base64 < audio.mp3 | tr -d '\n')" \
  '{model:"openai/whisper-large-v3", input_audio:{data:$data, format:"mp3"}, language:"en"}' \
  > /tmp/stt.json
curl -sS https://openrouter.ai/api/v1/audio/transcriptions \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  --data-binary @/tmp/stt.json
```

Multipart:

```bash
curl -sS https://openrouter.ai/api/v1/audio/transcriptions \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -F model=openai/whisper-1 \
  -F file=@audio.mp3 \
  -F response_format=verbose_json \
  -F 'timestamp_granularities[]=word'
```

URL (JSON form; multipart uses `-F source_url=…`):

```json
{ "model": "<model whose provider fetches URLs>",
  "input_audio": { "url": "https://example.com/call.mp3" } }
```

## Request contract

| Field | Notes |
|---|---|
| `model` | Required; full slug |
| `input_audio` / `file` / `source_url` | Exactly one audio source (see Input shapes) |
| `language` | ISO-639-1 hint; auto-detect if omitted |
| `response_format` | `json` (default) → `{text, usage}`; `verbose_json` adds `task`, `language`, `duration`, `segments` (OpenAI-compatible providers only) |
| `timestamp_granularities` | `segment`, `word`; read only with `verbose_json`. Multipart: `timestamp_granularities[]` |
| `diarize` | Speaker labels on `words`; **requires `verbose_json`** (`json` → 400); includes word timestamps; only some providers; may cost extra |
| `keyterms` | ≤1000 bias terms; 400 if the model cannot use them. Multipart: repeat `keyterms[]` |
| `prompt` | Context, not instructions; takes precedence over provider-specific prompt options (empty string clears them) |
| `temperature` | 0–1 |
| `provider` | Routing + `options.<slug>` passthrough. Multipart: a JSON-encoded string |
| `user`, `session_id`, `trace` | Observability (multipart `trace` is a JSON string) |

`input_audio.format`: provider-dependent (`wav`, `mp3`, `flac`, `m4a`,
`ogg`, `webm`, `aac`, …). `pcm` means headerless signed 16-bit LE mono at
16 kHz. It must match the bytes.

## Response contract

```json
{
  "text": "Hello, this is a test of speech-to-text transcription.",
  "usage": { "seconds": 9.2, "input_tokens": 83, "output_tokens": 30,
             "total_tokens": 113, "cost": 0.000508 }
}
```

- `usage` fields are all optional; duration-priced models report `seconds`,
  token-priced ones report token counts. Read `cost` when present.
- `verbose_json` adds `task`, `language`, `language_confidence`, `duration`,
  `confidence`, `segments[]` (`id`, `start`, `end`, `text`, optional
  `speaker`/`speaker_label`, `channel`, `avg_logprob`, `no_speech_prob`, …),
  and `words[]` (`word`, `start`, `end`, optional `confidence`, `speaker`,
  `speaker_label`, `channel`, `type: "word"|"audio_event"`).
- `entities[]` (`text`, `type`, `start_char`, `end_char` — character
  offsets into `text`, not seconds) appear when the provider runs entity
  detection.
- Response header `X-Generation-Id` (guide) → cost lookup via
  [generations.md](generations.md).

## Edge cases

- Upstream provider timeout is about 60 s (guide): split long recordings or
  use compressed formats; use URL input for large files where supported.
- Uncompressed WAV fills the 25 MB multipart cap at roughly 13 min of 16 kHz
  mono; MP3/Opus go much longer.
- `words[].type == "audio_event"` entries (e.g. "(laughter)") are not speech;
  filter them before word counts or alignment.
- A JSON body with a `data:audio/...;base64,` prefix is rejected — strip it.

## Errors

| HTTP | Cause | Action |
|---|---|---|
| 400 | Wrong/missing field; `diarize` with `json`; unsupported `keyterms`/URL input/format; data-URI prefix (Zod-shaped body possible) | Fix; no retry |
| 413 | Inline payload too large | Compress, split, or use URL input |
| 401/402/403/404 | Key, credits, permission, model slug | [errors.md](errors.md) |
| 429, 5xx, 504, 524 | Transient / provider timeout | Backoff; shorter segments |

## Related

- [tts.md](tts.md), [audio.md](audio.md)
- [model-list.md](model-list.md)
- Contrast: `../openai/stt.md`
- [README.md](README.md)
