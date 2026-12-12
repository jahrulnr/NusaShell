# OpenRouter — Video (async)

Async video: submit → poll → download. Generation takes ~30s to minutes — tell
the user the job was submitted.

Re-verified 2026-12-10 against OpenAPI operations `createVideos`,
`getVideos`, `listVideosContent`, `listVideosModels`
(<https://openrouter.ai/openapi.json>) and the
[Video Generation API reference](https://openrouter.ai/docs/api_reference/videos);
anonymous probes: `POST /api/v1/videos` → `400` (validation before auth),
`GET /api/v1/videos/models` → `200`. Drifted details were updated in place;
no authenticated call was made.

Auth: `OPENROUTER_API_KEY` — [openrouter.ai/keys](https://openrouter.ai/keys).

**Not ZDR-eligible** — provider must retain output briefly for async download.

Upstream: [openrouter-video](https://github.com/OpenRouterTeam/skills/tree/main/skills/openrouter-video).
Docs: [Video generation](https://openrouter.ai/docs/guides/overview/multimodal/video-generation).

Prefer over OpenAI Videos/Sora (deprecated) — see `../openai/video.md`.

## Three steps

1. `POST /api/v1/videos` → **`202`** `{ id, polling_url, status: "pending" }`
   (`id` format `gen-vid-<ts>-<20 chars>`). Use `polling_url` exactly as
   returned — it may be a regional host (`eu.`/`us.openrouter.ai`).
2. `GET <polling_url>` every 10–30 s (back off on 429) until terminal:
   `completed`, or `failed` \| `cancelled` \| `expired` (surface `error`).
   In-flight `status` is `pending`/`in_progress`; optional `status_detail`
   (`submitting`, `queued_at_provider`, `generating`, `finalizing`) only
   moves forward; optional `progress` (0–100) while generating. A completed
   job can briefly report `in_progress` while its result is stored.
3. Download: `unsigned_urls[i]` (or `GET /api/v1/videos/{id}/content?index=i`)
   **with** the API key; or `urls[i]`, signed links usable **without** a key
   until `expires_at` (present only when OpenRouter stored a copy — treat as
   secrets). `/content` before `completed` → `404`.

```bash
# Download pattern (auth required on content fetch)
curl -sS -L -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  "https://openrouter.ai/api/v1/videos/{id}/content?index=0" \
  --output out.mp4
```

## Discover model capabilities (do not guess)

`resolution`, `aspect_ratio`, `duration`, `frame_images[].frame_type` are
per-model. Fetch before first submit:

```bash
curl -sS https://openrouter.ai/api/v1/videos/models \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  | jq '.data[] | select(.id == "google/veo-3.1")'
```

Note: `supported_resolutions`, `supported_aspect_ratios`, `supported_sizes`,
`supported_durations` (often discrete `[4,6,8]`; `-1` = provider chooses,
only where listed), `supported_frame_images`, `supported_qualities`,
`supported_tasks`, `required_input_modalities`, `generate_audio` / `seed`
bools, `pricing_skus`, `allowed_passthrough_parameters` (plus
`creativity`/`upscale_factor` on upscaling models). Out-of-set values →
**400**.

Also: [model-list.md](model-list.md) / models with video output modality.

## Positive case — submit → poll

```bash
curl -sS -X POST https://openrouter.ai/api/v1/videos \
  -H "Authorization: Bearer $OPENROUTER_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "google/veo-3.1",
    "prompt": "a golden retriever playing fetch on a sunny beach"
  }'
# → id, polling_url, status

# Poll:
curl -sS "$POLLING_URL" -H "Authorization: Bearer $OPENROUTER_API_KEY"
# loop until status=completed; on failed|cancelled|expired print .error
```

## Request contract

**Required:** `model`; `prompt` too, except on models that can generate
from image input alone.

| Field | Notes |
|---|---|
| `duration` | Must be in `supported_durations` |
| `resolution` / `aspect_ratio` / `size` (`WxH`) | `size` ↔ resolution+aspect |
| `generate_audio` | Only if model capability true |
| `seed` | Only if capability true |
| `quality` | `low` \| `high`; only models with `supported_qualities` |
| `task` | `generate` \| `edit` \| `extend`; only values in `supported_tasks`. Omit to keep each model's default handling of a lone `video_url` reference |
| `previous_job_id` | Completed job to edit/extend; runs on the same model+endpoint; only continuation-capable models |
| `callback_url` | HTTPS webhook instead of/in addition to poll |
| `frame_images[]` | Image-to-video: `{ type:"image_url", image_url:{url}, frame_type:"first_frame"\|"last_frame" }` |
| `input_references[]` | Reference assets: `image_url`, `audio_url`, `video_url` entries. A modality the model/provider cannot take → `400`. Combining with `frame_images` is **provider-specific** (rejected, frames only, or both) — probe the pinned model |
| `provider.options.<slug>.parameters` | Passthrough — keys from `allowed_passthrough_parameters`; semantics from **upstream** provider docs |

Image `url`: public `https://` or data URL
`data:image/png;base64,…`.

### Provider passthrough example

```json
{
  "model": "google/veo-3.1",
  "prompt": "a time-lapse of a flower blooming",
  "provider": {
    "options": {
      "google-vertex": {
        "parameters": {
          "personGeneration": "allow",
          "negativePrompt": "blurry, low quality"
        }
      }
    }
  }
}
```

Casing varies (camelCase vs snake_case) by upstream provider.

## Webhooks (optional)

Pass `callback_url` (HTTPS; overrides the workspace default). On terminal
state OpenRouter POSTs `video.generation.{completed,failed,cancelled,expired}`
with `data` = the job (`unsigned_urls`, no signed `urls`).

| Header | Meaning |
|---|---|
| `X-OpenRouter-Idempotency-Key` | `<job_id>-<status>`; deliveries are retried — dedupe on it |
| `X-OpenRouter-Signature` | Only when a workspace signing secret was generated (shared with batch webhooks): `t=<ts>,v1=<hmac>` — HMAC-SHA256 of `<ts>,<raw_body>`; reject stale timestamps (~5 min); reject unsigned deliveries |

Keep a fallback poll: a delivery that exhausts its retries never arrives.

## Edge cases

- Async delay is normal — communicate submitted state.
- Multi-user apps: one key can poll/download/continue every job; store the
  owning user per job id and check it before acting on a client-supplied id.
- Billing: charged when a job completes with a usable video (`usage.cost` on
  the poll); failed/cancelled/expired jobs are usually not charged, with
  documented exceptions (e.g. provider-billed moderation blocks).
- Never invent resolution/duration — read model caps.
- Auth header required on content download even when URL looks signed.
- Prefer OpenRouter video for **new** work vs deprecated OpenAI Sora.

## Errors

| Situation | Action |
|---|---|
| 400 on submit | Param not in supported_* sets; unsupported reference modality; account/key enforces ZDR |
| 404 on submit | No endpoint after data-policy filtering, or `previous_job_id` not found |
| 404 on `/content` | Job not `completed` yet, or terminal failure |
| Terminal `failed`/`expired` | Show `.error`; do not poll forever |
| 401/402/429 | [errors.md](errors.md) |

## Related

- [model-list.md](model-list.md)
- [images.md](images.md) — still frames / edits
- [generations.md](generations.md) — when `generation_id` present on job
- [README.md](README.md)
- [Models filter](https://openrouter.ai/models?output_modalities=video)
