# Media dialects across OpenAI-compatible providers

Chat is close to a shared contract. Media is not: providers that all accept
`/chat/completions` differ in where they list media models, how they say what
a model is, and which fields an image, speech, or video request takes. Read
this before pointing one media client at a second provider.

Read 2026-12-24 from public model lists, vendor docs and OpenAPI files, and
the source of LiteLLM, Vercel AI SDK and new-api. **No authenticated or paid
call was made**, so bodies are documented, not proven. Re-check the vendor's
own page before you ship.

## Where the media models are listed

`GET /models` is common. That it lists media models is not.

| Pattern | Providers |
|---|---|
| One list, kind stated per entry | Vercel (`type`), Poe and Pollinations (output modalities), AIMLAPI (`type` holds the API surface), Electron Hub (`endpoints`), DeepInfra (`metadata.tags`), Mistral (`capabilities` booleans) |
| One list, only with a query | OpenRouter `?output_modalities=all`; Venice and PPQ `?type=all` |
| A path per kind | NanoGPT: `/images/models`, `/video-models`, `/audio-models`, `/embedding-models`, `/rerank-models` |
| A richer list elsewhere | AIHubMix `/api/v1/models`, DeepInfra `/models/list` |
| Own API with a schema per model | fal, Replicate, WaveSpeed |

Rules for reading a list:

- Take the kind from what the entry states, in this order: a type word,
  output modalities, endpoints, capability flags or tags. Guess from the
  model name only when the entry states nothing.
- Decode optional fields tolerantly. The same key has different JSON types
  across vendors: `alias_target` is an object or a string, `capabilities` an
  object or an array, `pricing` an object or an array. One odd field must not
  lose the list.
- A price you cannot read is unknown, never free.
- Key extra lists off the exact host. Do not probe guessed paths: some hosts
  answer 401 for paths that do not exist.
- If you delete stored models that are missing from a list, treat one failed
  list as a failed import. Otherwise an outage deletes that whole kind.

## Image requests

| Dialect | Size fields | Count | Reference images |
|---|---|---|---|
| OpenAI, Meta (Muse) | `size` in pixels | `n` | multipart `/images/edits` |
| MiniMax | `size` in pixels, **or** `aspect_ratio` with `area` (`1K`, `2K`, `4K`); a pixel `size` together with either is a 400 | `n` | `/images/edits`, multipart or JSON |
| Z.ai | `size` in pixels, `glm-image` sides divisible by 32 | one per call, no `n` | none |
| xAI | `aspect_ratio`, `resolution` tier | `n` | JSON `/images/edits` |
| OpenRouter | `aspect_ratio`, `size` or `resolution` | `n` | `input_references` on `/images` |
| NanoGPT | `aspect_ratio`, `resolution` | `n` | `input_references` on `/images`; `provider` is refused |
| BytePlus | `size` in pixels or a tier | per model | on `/images/generations`; no edit route |
| Together | `width`, `height` | `n` | `image_url` |
| SiliconFlow | `image_size` | `batch_size` | `image` |
| Venice | on `/image/generate`: `width` and `height`, or `aspect_ratio` and `resolution`; `/images/generations` takes only a fixed `size` list | `variants` 1–4, or 1 on `/images/generations` | `/image/edit`, with separate edit models |

- `aspect_ratio` is not an OpenAI field. Venice's schema forbids unlisted
  fields; other hosts may drop one silently. Convert the ratio to a pixel
  size where the host takes only pixels.
- Venice documents that an unknown model id on `/images/generations` falls
  back to its default model instead of failing.
- Meta takes any ratio from 1:4 to 4:1 as exact pixels, so compute the size.
  OpenAI's three fixed sizes turn 16:9 into 3:2.
- Accept both `b64_json` and `url` in the answer. Z.ai returns only a URL, and
  Venice's `/image/generate` returns `images`, a list of base64 strings.

## Speech and transcription

- `POST /audio/speech` usually answers raw audio bytes. **Mistral answers
  JSON** with base64 in `audio_data`, and names the voice `voice_id`. It has
  no `instructions` or `speed`.
- Venice's speech schema has `prompt` instead of `instructions`; its
  transcription schema has no `prompt`.
- MiniMax speech is its own API, not `/audio/speech`.
- `POST /audio/transcriptions` as multipart with `model` and `file` is the
  most portable media call: Mistral, Z.ai, Venice, NanoGPT and others
  document it.

## Video

Always a job, and the least portable of all. The submit path alone varies:

| Provider | Submit | Notes |
|---|---|---|
| OpenRouter, DeepInfra | `POST /videos` | bodies differ |
| Meta (Muse Video) | `POST /videos`, poll `/videos/{id}`, file at `/videos/{id}/content` | `duration`, `ratio`, `reference_images` |
| xAI, Z.ai | `POST /videos/generations` | different bodies; Z.ai's result is read from another path |
| MiniMax | `POST /v2/video_generation` | outside `/v1` |
| NanoGPT | `POST /api/generate-video` | outside `/api/v1` |
| Venice | `POST /video/queue` | with quote, retrieve and complete calls |

The same path is no evidence of the same body. Write one adapter per
contract.

## Chat only

DeepSeek and Kimi (Moonshot) documented no media generation. Kimi's model
list states `supports_image_in` and `supports_video_in`, which describe
input, not output.

## Sources

- https://docs.mistral.ai/openapi.yaml
- https://docs.z.ai/api-reference/image/generate-image
- https://dev.meta.ai/docs/muse-image and https://dev.meta.ai/docs/muse-video
- https://platform.minimax.io/docs/api-reference/image-generation-h3-generations
- https://platform.kimi.ai/docs/api/list-models
- https://docs.nano-gpt.com/api-reference/image-generation
- https://docs.venice.ai/api-reference/endpoint/image/generations
- https://api.deepinfra.com/openapi.json
- https://github.com/BerriAI/litellm, https://github.com/vercel/ai, https://github.com/QuantumNous/new-api

Related: [modalities.md](modalities.md),
[openai-compatible-providers.md](openai-compatible-providers.md),
[provider-matrix.md](provider-matrix.md).
