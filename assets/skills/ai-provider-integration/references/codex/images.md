# Codex / ChatGPT — Image generation & edits

Dedicated image endpoints on the **Codex provider base URL** (not chat/Responses).
Auth and host follow `chatgpt-backend.md`; request/response shapes differ from
platform Image API in `../openai/images.md`.

Sources: [endpoint/images.rs](https://github.com/openai/codex/blob/main/codex-rs/codex-api/src/endpoint/images.rs).

**Hosts**

| Auth | Base | Headers |
|---|---|---|
| ChatGPT session token | `https://chatgpt.com/backend-api/codex` | `Authorization: Bearer <ChatGPT-token>`, `ChatGPT-Account-ID: <account-id>` |
| OpenAI API key | `https://api.openai.com/v1` | `Authorization: Bearer $OPENAI_API_KEY` |

Clients typically also send Codex `originator` / `User-Agent`. Optional turn
correlation: request header `x-codex-image-turn-id`.

## Positive case — generate

```bash
curl https://chatgpt.com/backend-api/codex/images/generations \
  -H "Authorization: Bearer $CHATGPT_TOKEN" \
  -H "ChatGPT-Account-ID: $CHATGPT_ACCOUNT_ID" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-1.5",
    "prompt": "a red fox in a field",
    "background": "opaque",
    "quality": "medium",
    "size": "1024x1536"
  }'
```

Decode `data[0].b64_json`. Capture response header `x-codex-imagegen-request-id`
(distinct from `x-request-id`) for support/billing correlation.

## Positive case — edit (JSON data URLs)

```bash
curl https://chatgpt.com/backend-api/codex/images/edits \
  -H "Authorization: Bearer $CHATGPT_TOKEN" \
  -H "ChatGPT-Account-ID: $CHATGPT_ACCOUNT_ID" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-image-1.5",
    "prompt": "add a red hat",
    "images": [{"image_url": "data:image/png;base64,Zm9v"}]
  }'
```

Reference images are **JSON** `images[].image_url` data URLs — not multipart
files (contrast `../openai/images.md` edits).

## Request contract

Both ops: `POST` relative to the provider base → `images/generations` or
`images/edits`. Body is JSON (Codex DTOs in [images.rs](https://github.com/openai/codex/blob/main/codex-rs/codex-api/src/endpoint/images.rs)).

| Field | Generations | Edits | Notes |
|---|---|---|---|
| `prompt` | required | required | Text instruction |
| `model` | required | required | e.g. `gpt-image-1.5`, `gpt-image-2` |
| `images` | — | required | `[{ "image_url": "data:<mime>;base64,..." }]` |
| `background` | optional | optional | `transparent` \| `opaque` \| `auto` |
| `quality` | optional | optional | `low` \| `medium` \| `high` \| `auto` |
| `size` | optional | optional | e.g. `1024x1024`, `1024x1536`, or `auto` |
| `n` | optional | optional | Often omitted; single-image clients clamp to 1 |

No Codex DTO fields for `output_format`, `output_compression`, `response_format`,
or multipart `mask`.

## Response contract

```json
{
  "created": 1778832973,
  "data": [{ "b64_json": "<base64>" }],
  "background": "opaque",
  "quality": "medium",
  "size": "1024x1536",
  "usage": { "total_tokens": 2846 }
}
```

- **`data` is required** — missing `data` fails decode even on HTTP 200.
- Images are always `b64_json` (no URL mode in this surface).
- Wire may include `usage` / `output_format`; typed Codex clients keep
  `created` + `data` (+ optional `background`/`quality`/`size`).
- Response header **`x-codex-imagegen-request-id`**: non-empty value is the
  imagegen correlation id; empty/absent → treat as unset.

## Differences vs `../openai/images.md`

| | Codex / ChatGPT images | Platform OpenAI Image API |
|---|---|---|
| Path prefix | `{codex-base}/images/...` | `/v1/images/...` |
| Auth | ChatGPT-token + account id **or** API key | API key only |
| Edits | JSON + data-URL `images[]` | Multipart `image` / `mask` files |
| Output knobs | background / quality / size (+ `n`) | + `output_format`, compression, DALL·E `response_format` |
| Correlation | `x-codex-imagegen-request-id` | Standard request ids / usage only |
| Chat tool path | N/A here — see Responses `image_generation` on openai refs | Optional Responses tool |

## Edge cases

- **403 on ChatGPT host** without `ChatGPT-Account-ID` / Codex originator metadata — fix auth headers, do not rewrite the body.
- **Empty `x-codex-imagegen-request-id`** is ignored; do not invent an id.
- **`n` omitted or forced to 1** in many clients — each call may be billable; do not assume multi-image batches.
- **Oversized `b64_json`** (~32 MiB decoded cap in Codex executors) — fail before full decode.
- **`usage_limit_reached` 429** — hard failure with optional `resets_at`; do not blind-retry. Generic 429 may still be rate-limit; 5xx retriable.
- **Edits without `images`** or with bare paths (not data URLs) — wrong contract; do not fall back to platform multipart on the Codex base.
- Switching base URL (ChatGPT ↔ `api.openai.com/v1`) keeps the same path suffix but **must** switch auth accordingly (`chatgpt-backend.md`).

## How upstream codex-rs gets the image model

Checked against `openai/codex` main `cb5b4d837b` (2026-12-17):

- The model list never names an image model, and a `ModelInfo` entry has no
  kind/type field — only `input_modalities` (text/image/audio, i.e. what the
  model accepts as input, not what it generates). Image generation is not a
  model there.
- It is a tool of the `image_gen` extension
  (`codex-rs/ext/image-generation`): tool `image_gen.imagegen`, offered when
  the provider is OpenAI, requires OpenAI auth, or uses OpenAI actor
  authorization, and gated by the provider capability `image_generation`
  (default true, `model-provider/src/capabilities.rs`; reported by
  `modelProviderCapabilities/read` as `{imageGeneration, webSearch}`) and the
  `image_generation` / `defer_image_generation` feature flags.
- The model id is a constant, not configuration: `const IMAGE_MODEL: &str =
  "gpt-image-2"` in `ext/image-generation/src/tool.rs`. Requests send
  `model: gpt-image-2`, `quality: auto`, `size: "auto"`, no `n`, and
  `background` from the tool argument (opaque, or transparent when the owner
  asks for a cutout). Edits take up to 5 images (`MAX_EDIT_IMAGES`); a
  32 MiB generated-image cap is enforced client-side.
- `gpt-image-1.5` appears only in the bundled `imagegen` sample skill
  (`codex-rs/skills/src/assets/samples/imagegen/scripts/image_gen.py`), the
  fallback CLI: `DEFAULT_MODEL = "gpt-image-2"`, any `gpt-image-*` id
  accepted, and `gpt-image-1.5` named for true transparent backgrounds
  (`gpt-image-2` rejects transparent). It also lists `gpt-image-1`,
  `gpt-image-1-mini`, gpt-image-2's flexible size rules, `input_fidelity`,
  `output_format`, `output_compression`, and `moderation`.
- The DTOs (`codex-api/src/images.rs`) take optional `output_format: "gif"`
  with sibling `gif_options {frame_count, frame_duration_ms}` (the flattened
  `ImageOutput`), and each `data[]` item may carry `generation_id` and
  `image_metadata`.

## NusaShell

- A provider on host `chatgpt.com` takes this surface in `coreimage`. It sends no `n`, refuses `count > 1`, and sends edits as JSON `images[].image_url` data URLs. It adds `originator: codex_cli_rs` and `ChatGPT-Account-ID` from the sign-in. It accepts only `b64_json`, capped at 32 MiB + 4 MiB of base64.
- The options it advertises are `quality` and `background`; `size` comes from the call. A `usage_limit_reached` 429 maps to the coded `provider_plan_limit_reached`, with `resets_at` in the message. A 401 asks the owner to sign in again.
- NusaShell serves images as a media role, not a tool on a chat model, so the ChatGPT-plan provider's catalog seeds the plan's image models itself (`core/text/catalog` `codexImageBase` plus `codexImageModels`): `gpt-image-2` and `gpt-image-1.5` fixed, then every OpenAI `gpt-image-*` id on OpenRouter's public image-only model list (`https://openrouter.ai/api/v1/models?output_modalities=image`, no key — `gpt-image-2.5-flare` … `gpt-image-2.6-sunburst` today), vendor prefix stripped and any `:suffix` folded (the `:batch` twins share their base id), kind `image` with text + image input so edits take references. The Codex model list names none of them, so without the seed the Image role has nothing on this provider. Only `gpt-image-2` and `gpt-image-1.5` are proven on the plan (the ids upstream uses); the discovered ids are seeded ahead of the plan accepting them, and a failed discovery read keeps the pair. `gif` output is not offered.
- Checked on 2026-12-15 only for request routing, with an invalid token (see board #224). A real signed-in generation and which image model ids the plan accepts are still unverified.

## Related

- Auth / ChatGPT backend surface: `chatgpt-backend.md`
- Public OpenAI Image API: `../openai/images.md`
