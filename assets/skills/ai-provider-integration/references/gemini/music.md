# Gemini — Music generation (Lyria)

Music is its own output category: the model returns an **audio track**
(song or clip), not speech for a fixed text ([tts.md](tts.md)) and not a
spoken chat reply ([realtime.md](realtime.md)). Provider-neutral taxonomy:
`../_shared/modalities.md`.

Verified 2026-12-16 against:

- <https://ai.google.dev/gemini-api/docs/generate-content/music-generation>
  — `generateContent` surface, model table, safety notes (the
  `/docs/lyria/music-generation` URL now serves the same page with the
  Interactions API as the primary surface).
- <https://ai.google.dev/gemini-api/docs/lyria/music-generation> —
  Interactions API request/response shape.
- <https://docs.cloud.google.com/vertex-ai/generative-ai/docs/music/generate-music>
  — Vertex routing note only.

## Models (snapshot — re-verify live)

| Model id | Inputs | Duration | Output | Price per docs |
|---|---|---|---|---|
| `lyria-4` | Text, one instrumental audio reference | ~45 s – 5 min | 48 kHz stereo MP3 (default) or WAV | Paid tier only, **$0.10 per request** incl. each edit turn |
| `lyria-3.5` | Text, up to 10 images | Up to ~3 min | 44.1 kHz stereo MP3 or WAV | **$0.08 per song** |
| `lyria-3-clip-preview` | Text, image | 30 s | 44.1 kHz MP3 | Per-song price not stated on the page — check `/docs/pricing` |

All three serve **both** `generateContent` and the Interactions API, and all
require API version **`v1beta`** — current Gen AI SDKs default to `v1` and
will `404`; pin `v1beta` in the client.

Routing notes (not covered by a curl example here):

- **`lyria-3-pro-preview`** is **not** named on the current Gemini API music
  page (checked 2026-12-16) — unverified on
  `generativelanguage.googleapis.com` as of that date. It **is** a Vertex
  Interactions model id (see below) and an OpenRouter id
  (`google/lyria-3-pro-preview`). Treat the Gemini-API id as unverified.
- **Lyria RealTime (`lyria-realtime-exp`) and the Live Music API were shut
  down on 2026-12-15** with no automatic rerouting (deprecations note on the
  same page). Do not route new work to them; there is no streaming music
  surface on the Gemini API today.
- **Vertex AI** (`../gemini/vertex.md` for auth): Lyria 3
  (`lyria-3-clip-preview`, `lyria-3-pro-preview`) runs the same Interactions
  shape at
  `POST https://aiplatform.googleapis.com/v1/projects/{project}/locations/global/interactions`
  with `Authorization: Bearer` (gcloud token); Lyria 2 (`lyria-002`) is a
  separate `predict` endpoint returning `predictions[].audioContent` base64
  WAV, 32.8 s clips, instrumental text-to-music. Routing note only — the
  Gemini API is the surface this file covers.

## Endpoint + auth

```text
POST https://generativelanguage.googleapis.com/v1beta/models/{model}:generateContent
x-goog-api-key: $GEMINI_API_KEY        # or $GOOGLE_API_KEY
Content-Type: application/json
```

`{model}` is one of the ids above. Long generations need a generous client
timeout — the docs use 300 s for full songs.

## Request contract (`generateContent`)

Minimal text-to-music (docs REST example shape, `lyria-3.5` shown for
image input; text-only is the same minus the `inline_data` part):

```bash
curl -sS -X POST \
  "https://generativelanguage.googleapis.com/v1beta/models/lyria-3.5:generateContent" \
  -H "x-goog-api-key: $GEMINI_API_KEY" \
  -H "Content-Type: application/json" \
  --max-time 300 \
  -d '{
    "contents": [{
      "parts": [
        {"text": "An atmospheric ambient track, 2 minutes, slow evolving pads."},
        {"inline_data": {"mime_type": "image/jpeg", "data": "<BASE64_IMAGE_DATA>"}}
      ]
    }]
  }'
```

- `contents[].parts[]` carries the prompt as `text`; images go in as
  `inline_data` (`mime_type` + base64 `data`) — the docs show up to 10
  images on `lyria-3.5`; the clip's image count is unstated — unverified as
  of 2026-12-16.
  `lyria-4` takes **no** images; it takes one instrumental audio reference
  instead (Files API or inline bytes).
- Custom lyrics ride inside the prompt text with section tags
  (`[Verse]`, `[Chorus]`, `[Bridge]`); `[m:ss - m:ss]` timestamps steer
  structure on `lyria-4`.
- `generationConfig.responseModalities: ["AUDIO","TEXT"]` is used in the
  docs' output-format example; on `lyria-4`,
  `generationConfig.responseFormat.audio.mimeType: "AUDIO_WAV"` selects WAV
  over the default MP3 (REST-only override per docs; typed SDK support goes
  through Interactions). Whether `responseFormat` applies to `lyria-3.5` /
  `lyria-3-clip-preview` is **unverified as of 2026-12-16** (docs show it on
  `lyria-4` only).
- `lyria-4` rejects `system_instruction` and thinking configuration with
  `400 INVALID_ARGUMENT`; `streamGenerateContent` buffers until completion
  rather than streaming audio; `usage_metadata` reports `0` output tokens
  (flat per-request billing). `lyria-3.5` / `lyria-3-clip-preview` are
  single-turn only and return no `thought_signature`.

## Response contract

HTTP `200` JSON. `candidates[0].content.parts` is **interleaved**: `text`
parts carry generated lyrics / the song plan, `inlineData` parts carry the
audio as base64 (`inlineData.data`, MIME in `inlineData.mimeType` — the
docs' examples land on MP3/WAV; the Vertex Interactions response shows
`audio/mpeg`). Do not assume lyrics come first — iterate all parts and
branch on type:

```bash
jq -r '.candidates[0].content.parts[] | select(.inlineData) | .inlineData.data' \
  response.json | base64 -d > song.mp3
```

The response carries **no sample-rate or duration field** — take both from
the model table above (fixed per model: 44.1 kHz for `lyria-3.5` /
`lyria-3-clip-preview`, 48 kHz for `lyria-4`). `usage_metadata` reports
`0` output tokens on `lyria-4` (flat per-request billing), so do not read
token counts as a length signal.

A safety-blocked request also returns HTTP `200` **with no audio parts** —
see Errors. An empty audio part after `200` is a hard failure, same rule as
[tts.md](tts.md).

## Interactions API surface (routing note)

All three non-real-time models also serve
`POST https://generativelanguage.googleapis.com/v1beta/interactions` with
headers `x-goog-api-key` and `Api-Revision: 2026-05-20`:

```bash
curl -sS -X POST "https://generativelanguage.googleapis.com/v1beta/interactions" \
  -H "x-goog-api-key: $GEMINI_API_KEY" \
  -H "Api-Revision: 2026-05-20" \
  -H "Content-Type: application/json" \
  --max-time 300 \
  -d '{"model": "lyria-3.5", "input": "A 2-minute lo-fi hip hop beat."}'
```

Response: `steps[]` entries of `type: "model_output"` whose `content[]`
holds `type: "audio"` blocks (`data` = base64, `mime_type`) and `type:
"text"` blocks (lyrics/plan). Convenience properties `output_audio` /
`output_text` return only the **last** block — iterate `steps` when you need
every block. `lyria-4` multi-turn editing uses `previous_interaction_id`
here (vs `Part.thought_signature` passback on generateContent).
`lyria-3.5` and `lyria-3-clip-preview` are single-turn on both surfaces.

## Workflow

1. Pick the model by need: `lyria-3-clip-preview` for 30 s sketches,
   `lyria-3.5` for songs and image-to-music, `lyria-4` for long songs and
   multi-turn edits (paid tier only).
2. One `generateContent` (or Interactions) call; generous timeout.
3. Iterate `candidates[0].content.parts`, collect `inlineData` audio and
   `text` lyrics separately; check the block signal before trusting output.
4. Keep C2PA metadata and tell users the audio is AI-generated (below).

## Edge cases

- **Blocked requests return HTTP `200` with no audio.** Input/policy blocks
  set `prompt_feedback.block_reason` (`PROHIBITED_CONTENT`, `SAFETY`,
  `BLOCKLIST`, `OTHER`) + optional `block_reason_message`, no candidates.
  Output blocks and lyric/audio recitation set
  `candidates[].finish_reason` (`RECITATION`, `PROHIBITED_CONTENT`,
  `SAFETY`) + optional `finish_message`. On Interactions the same blocks
  surface as HTTP `400` `error.code` (foreground), `status: "failed"` +
  `interaction.errors[]` (background/poll), or an SSE `error` event
  (streaming), with lowercase codes (`prohibited_content`, `recitation`,
  `safety`, `blocklist`, `content_blocked`). Rephrase or replace the input —
  do not retry the same request.
- **Safety rules that block:** artist imitation, existing or lightly
  reworded copyrighted lyrics, real people's voices, and (on `lyria-4`)
  uploads with foreground vocals — uploads must be purely instrumental.
  Describe genre/era/instrumentation/tempo instead of naming artists.
- **Provenance:** every MP3/WAV output carries an imperceptible SynthID
  watermark; `lyria-4` outputs also embed C2PA metadata — keep it when
  distributing.
- **Non-determinism:** results vary between calls even with the same
  prompt.
- **Billing:** the docs state blocked requests that return no audio are not
  billed and that `lyria-4` bills flat per request including every edit
  turn; the same billing rules for `lyria-3.5` / `lyria-3-clip-preview` are
  unverified as of 2026-12-16 (per-song prices are documented, block policy
  is not).

## Error handling

[errors.md](errors.md) for HTTP-level failures (401/403 key, 429 quota,
404 wrong API version or model id). A `200` without audio parts is not an
HTTP error — check `prompt_feedback` / `finish_reason` first.

## Related

- [tts.md](tts.md) — speech for fixed text (different category)
- [realtime.md](realtime.md) — Live API voice (Lyria RealTime is dead)
- [generate-content.md](generate-content.md) — shared generateContent contract
- [model-list.md](model-list.md) — discovery
- `../openrouter/audio.md` — the same models via OpenRouter chat completions
