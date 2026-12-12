# OpenRouter — Text-to-speech (TTS)

`POST https://openrouter.ai/api/v1/audio/speech` — dedicated speech synthesis
(output modality `speech`). One endpoint, several response shapes selected by
request fields; plus an async job surface.

Verified 2026-12-10 against OpenAPI operations `createAudioSpeech`,
`createAudioSpeechJobs`, `listAudioSpeechJobs` (poll), `listSpeechModels`,
`getSpeechModel` (<https://openrouter.ai/openapi.json>), the
[TTS guide](https://openrouter.ai/docs/guides/overview/multimodal/tts), and an
anonymous live read of `GET /api/v1/audio/speech/models` (200). Anonymous
probes returned `400` validation errors for `/audio/speech` and
`/audio/speech/jobs` (validation runs before auth). No authenticated call
was made.

Auth: `Authorization: Bearer $OPENROUTER_API_KEY`.

Not this page: spoken replies from a chat model — [audio.md](audio.md).

## Discover models, voices, and parameters

```bash
# Typed catalog: merged + per-endpoint supported_parameters
curl -sS 'https://openrouter.ai/api/v1/audio/speech/models' \
  | jq '.data[] | {id, params: (.output_modalities[] | select(.type=="speech") | .supported_parameters | keys)}'

curl -sS 'https://openrouter.ai/api/v1/audio/speech/models/{author}/{slug}'
```

In each entry, the `output_modalities[]` item with `type: "speech"` lists
`supported_parameters` as typed descriptors, e.g.
`voice: {type:"enum", values:[…]}`, `response_format`, `stream_format`
(`audio`, `sse`), `timestamp_granularities` (`word`, `character`), `speed`,
`instructions`, `separate_tracks`. `input_modalities` lists accepted
reference inputs (`text`, `audio`, `image`, `video` across the catalog).
`endpoints[]` repeats this per provider. A parameter missing from the
selected endpoint is unsupported there. (The general catalog's
`supported_voices` also lists voices.)

Voices are provider-namespaced; never reuse a voice id across providers.

## Request contract

```bash
curl -sS https://openrouter.ai/api/v1/audio/speech \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -D /tmp/tts-headers.txt -o speech.out \
  -d '{
    "model": "<speech model id>",
    "input": "Hello! This is a text-to-speech test.",
    "voice": "<a value from supported_parameters.voice>",
    "response_format": "mp3"
  }'
# Inspect Content-Type in /tmp/tts-headers.txt before naming/playing speech.out
```

Take `model` and `voice` from the typed catalog; do not hard-code a roster.
On 2026-12-10 the speech catalog listed no `openai/*` model, so the OpenAI
TTS slug used in earlier versions of this file was not routable there.

| Field | Notes |
|---|---|
| `model` | Required; full (often dated) slug |
| `input` | Required. String, **or** an array of turns `{text, voice?, instructions?}` for multi-speaker on models that support it |
| `voice` | Required by most providers; a few accept none (OpenAPI lists them) |
| `response_format` | `mp3`, `pcm`, `wav`. **Default `pcm`**, or `mp3` when timestamps/separate tracks are requested. Set it explicitly |
| `speed` | Multiplier; honored where supported, else ignored or `400` for non-default |
| `instructions` | Delivery style (tone, pace); only where `supported_parameters.instructions` exists |
| `stream_format` | `audio` (default, raw bytes) or `sse` (typed events) |
| `output_delivery` | `stream` (default) or `url` (signed URL JSON) |
| `timestamp_granularities` | `word` and/or `character` → timed JSON or SSE timestamp events |
| `input_references` | Voice cloning / design / video-matched audio (see below) |
| `separate_tracks` | Split one input clip into tracks instead of synthesizing |
| `provider` | Routing, data policy (`zdr`, `data_collection`), `options.<slug>` passthrough |
| `user`, `session_id`, `trace` | Observability |

### `input_references` (stateless cloning and design)

| Mode | Parts | Routing |
|---|---|---|
| Audio (cloning) | 1–3 `{type:"input_audio", input_audio:{data | url, format?}}`, each optionally followed by its `{type:"text", text}` transcript; plus ≤1 scene `image_url` where supported | Only endpoints that support cloning (and multi-reference for 2–3 clips) |
| Image (voice design) | exactly one `{type:"image_url", image_url:{url}}` | Only endpoints with image references |
| Video | exactly one `{type:"video_url", video_url:{url}}` (public https; data URIs rejected) + optional 1–3 audio clips | Only endpoints with video references |

Reference audio: base64 (optionally a data URI) ≤ 20 MiB of base64 /
15 MiB decoded, or a public URL that OpenRouter downloads (15 MiB max) and
forwards as bytes. On multi-reference providers the Nth clip is addressable
in `input` as `@AudioN`. An empty array means no reference.

## Response shapes

| Request | Status / Content-Type | Body |
|---|---|---|
| default | `200 audio/*` | Raw bytes (`audio/mpeg` for mp3; `audio/pcm` = 16-bit LE) |
| `stream_format: "sse"` | `200 text/event-stream` + `X-Audio-Media-Type` | Events below |
| `output_delivery: "url"` | `200 application/json` | `{url, expires_at, media_type}` |
| `timestamp_granularities` (default framing) | `200 application/json` | `{audio, media_type, words?, characters?}` (base64), or `{url, expires_at, media_type, words?, characters?}` with URL delivery |
| `separate_tracks: true` | `200 application/json` | `{tracks:[{type, description, audio | url+expires_at, media_type}]}` |

Timing entries are `{text, start, end}` in seconds. Always branch on the
response `Content-Type`, never on what you asked for: URL delivery **falls
back** when a signed URL cannot be issued (zero-data-retention, no
workspace, storage failure) — untimed requests fall back to raw bytes,
timed requests to inline base64 JSON. Raw-byte fallback on storage failure
is refused for outputs above 10 MiB.

SSE events (default `data:` frames, no `event:` names, discriminated by
`type`):

```text
data: {"type":"speech.audio.delta","audio":"<base64>"}
data: {"type":"speech.timestamps.delta","words":[{"text":"Hello","start":0.0,"end":0.32}]}
data: {"type":"speech.audio.done","media_type":"audio/mpeg","usage":{"input_characters":38}}
data: {"type":"error","error":{"message":"…"}}
```

Decode each `audio` delta separately, then concatenate bytes.

Limits: buffered timed JSON and separate-track inline output are capped at
10 MiB decoded audio (separate tracks: 32 MiB with URL delivery); use SSE or
shorter input for longer audio. `stream_format: "sse"` cannot be combined
with `output_delivery: "url"`.

Signed URLs are bearer links valid up to 24 h (`expires_at`); the stored copy
is deleted within the following day. Treat them as secrets.

Typed SDKs generated from OpenAPI model the 200 as binary audio; for SSE,
timed, URL, or track responses call the HTTP endpoint directly and parse.

Header `X-Generation-Id` (`gen-tts-…`, guide/prior upstream) correlates
cost via [generations.md](generations.md).

## Async jobs

```bash
curl -sS -X POST https://openrouter.ai/api/v1/audio/speech/jobs \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"<speech model id>","input":"Long chapter…","voice":"<voice>","response_format":"mp3"}'
# 202 → {"id":"gen-tts-…","generation_id":"gen-tts-…","polling_url":"https://openrouter.ai/api/v1/audio/speech/jobs/gen-tts-…","status":"pending"}

curl -sS "$POLLING_URL" -H "Authorization: Bearer $OPENROUTER_API_KEY"
# completed → {…,"status":"completed","url":"…","expires_at":…,"media_type":"audio/mpeg","usage":{"cost":…,"input_characters":…}}
```

- Same body as `POST /audio/speech`; output is always a signed URL.
  Rejected with `400`: any zero-data-retention setting (even one the sync
  call would not apply), no workspace, `stream_format: "sse"`,
  `timestamp_granularities`, `separate_tracks`.
- Statuses: `pending`, `in_progress`, `completed`, `failed` (`error`). A job
  still running after 15 min is cancelled and fails; results stay readable
  24 h. `id` equals `generation_id`.
- Management keys and members without content access get status only (no
  `url`/`expires_at`).
- Lifecycle rules: `../_shared/modalities.md#async-job-lifecycle`.

## Long inputs

Per-request character limits apply and pricing is commonly per input
character (`usage.input_characters`). For long text: split at sentence or
paragraph boundaries and keep model+voice fixed, or submit an async job, or
stream with SSE for faster first audio.

## Edge cases / troubleshooting

| Symptom | Fix |
|---|---|
| "Corrupt"/unplayable file | Default is `pcm`; set `response_format` or wrap PCM in a WAV header; check `Content-Type` |
| JSON where audio was expected | Timestamps, URL delivery, or tracks requested — or a non-2xx error body |
| Expected URL, got bytes | ZDR/no workspace/storage fallback — read `Content-Type` |
| `speed`/`instructions` ignored or 400 | Not in the endpoint's `supported_parameters` |
| 400 ZodError body | Required field missing/wrong type (`model`, `input`, `voice`) |

## Errors

Non-2xx bodies are JSON (OpenRouter envelope or Zod-shaped). Statuses: 400,
401, 402, 403, 404, 413, 429, 500, 502, 503, 504, 524, 529. See
[errors.md](errors.md).

## Related

- [stt.md](stt.md), [audio.md](audio.md)
- [generations.md](generations.md), [model-list.md](model-list.md)
- Contrast: `../openai/tts.md`
- [README.md](README.md)
