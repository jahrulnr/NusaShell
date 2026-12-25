# OpenAI — Multimodal router (chat input + dedicated APIs)

Read **only** the file for the API you need. This page is the index + chat
input rules — it is not a substitute for the dedicated contracts.

## Chat / Responses input modalities

Chat Completions and Responses accept **text, image, audio, file** content
parts. There is **no video input** on OpenAI (`video_url` / `input_video` →
400). That extension exists on OpenRouter.

| Part type | Supported | Notes |
|---|---|---|
| `text` | yes | — |
| `image_url` / `input_image` | yes | URL or base64 data URL |
| `input_audio` | yes | `wav`/`mp3` base64 — **audio-capable chat models only** |
| `file` | yes | PDFs/files via base64 or `file_id` (Files API) |
| `video_url` / `input_video` | **no** | 400 — OpenRouter or extract frames client-side |

400 responses that reject a part often list allowed types
(`text`, `image_url`, `input_audio`, `refusal`, `audio`, `file`) — use that
list to see which modality failed.

## Chat audio output

Audio-capable chat models (`gpt-audio-*`, `*-audio-preview` — see
[model-list.md](model-list.md)) can answer in a spoken voice on Chat
Completions. NusaShell's completion adapter sends this on **every** turn
for a model whose catalog declares `audio` output — there is no per-turn
switch:

```json
{
  "modalities": ["text", "audio"],
  "audio": { "voice": "alloy", "format": "wav" }
}
```

- `voice` and `format` are the implementation's constants (`alloy`, `wav`),
  not request-time choices. `wav` keeps the payload self-describing — a
  `pcm16` answer is headerless and needs a WAV header (provider sample
  rate and channels) before it plays as a file.
- The unary reply carries `message.audio.data` (base64) and
  `message.audio.transcript`; `message.audio` is absent or null when the
  model produced no audio. The transcript doubles as the message text
  when no text part arrived.
- With `stream: true` the same fields arrive as `delta.audio.data` /
  `delta.audio.transcript` chunks — decode per the tolerant rule in
  `../openrouter/audio.md` (per-chunk first, concatenated fallback).
- Streaming is **not** required on this surface the way OpenRouter's is;
  the adapter reads the unary `message.audio` when the provider does not
  stream.

## Dedicated APIs (split refs)

| Need | Read |
|---|---|
| Image generate / edit | [`images.md`](images.md) |
| File speech → text (STT) | [`stt.md`](stt.md) |
| Text → speech file (TTS) | [`tts.md`](tts.md) |
| Async video generate (Sora — deprecated) | [`video.md`](video.md) |
| Live voice + live video/screen share (`/v1/live/sessions`) | [`live.md`](live.md) |
| Live voice / live STT / translate (`/v1/realtime`) | [`realtime.md`](realtime.md) |
| Vectors / RAG embeddings | [`embeddings.md`](embeddings.md) |
| HTTP errors / retries / tiers | [`errors.md`](errors.md) |

## Classification cheat-sheet

1. **Understand media inside a chat turn** → content parts above (not
   generation endpoints).
2. **Generate an image/audio/video artifact** → dedicated API file.
3. **Live mic + optional live camera/screen share** → `live.md` (`/v1/live/sessions`, `gpt-live-1.2`) or `realtime.md` (`/v1/realtime`, not request/response STT/TTS).
4. **Video understanding in chat/Responses** → OpenRouter or frame extraction — never
   `video_url` on OpenAI chat (live WebRTC video input belongs to `live.md`).
5. **New video generation** → prefer OpenRouter (`../openrouter/video.md`);
   OpenAI Videos/Sora is deprecated with a scheduled 2026-09-24 shutdown;
   verify the official status and do not assume an OpenAI replacement.
