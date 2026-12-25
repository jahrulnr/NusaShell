# Gemini — Models & discovery

Snapshot date: **2026-12**. Always re-verify against live list before
shipping — Google retires preview ids often.

## Discovery

```bash
curl "https://generativelanguage.googleapis.com/v1beta/models?pageSize=1000" \
  -H "x-goog-api-key: $GEMINI_API_KEY"
```

Each model entry includes `name` (`models/…`), methods
(`generateContent`, `embedContent`, …), token limits, and supported
generation methods. OpenClaw refreshes its google catalog from this API when
keyed; Hermes keeps a curated picker plus models.dev metadata.

## Naming

| Context | Form | Example |
|---|---|---|
| Native AI Studio | bare id | `gemini-3.6-flash` |
| OpenClaw / OpenRouter style | `google/{id}` | `google/gemini-3.1-pro-preview` |
| Vertex OpenAI-compat | often `google/{id}` | `google/gemini-3.6-flash` |
| Moving aliases | `*-latest` | `gemini-pro-latest`, `gemini-flash-latest` |

Strip `google/` / `gemini/` prefixes before calling native
`:generateContent` unless the Vertex path expects them.

## Text / agent models (snapshot)

Prefer current Flash/Pro from live list. Common ids seen in Hermes/OpenClaw
registries (verify before pin):

| Family | Example ids | Notes |
|---|---|---|
| Gemini 4 (element lineup) | `gemini-4-carbon` (flagship reasoning/SWE), `gemini-4-neon` (frontier coding/agents), `gemini-4-argon` (efficient reasoning), `gemini-4-hydrogen` (fast coding/agents/CUA, released 2026-11-12), `gemini-helium` (Dec 2026 Hydrogen successor for high-volume speed) | Replaces Pro/Flash labels on the Gemini 4 tier |
| Gemini 3.x Flash | `gemini-3.6-flash`, `gemini-3.5-flash` (added `computer_use`), `gemini-3-flash-preview`, `gemini-3.1-flash-lite-preview` | Balanced speed/cost for agents |
| Gemini 3.x Pro | `gemini-3.1-pro-preview`, `gemini-3-pro-preview` | Heavier reasoning; OpenClaw rewrites retired `gemini-3-pro-preview` → `gemini-3.1-pro-preview` |
| Gemini 2.5 | `gemini-2.5-pro`, `gemini-2.5-flash`, `gemini-2.5-flash-lite` | Still listed; use thinkingBudget not thinkingLevel |
| Gemma (eval) | `gemma-4-31b-it`, … | Low free-tier caps; omit thinkingConfig |

Typical context window on current Gemini text models: **1,048,576** input
tokens; max output often **65,536** / **65,535**.

Retired / suppressed in OpenClaw catalog: Gemini **1.5** and many **2.0** /
old 2.5 preview ids — do not start greenfield on them.

## Side-surface models (pointers)

| Surface | Example ids | Ref |
|---|---|---|
| Image (Nano Banana) | `gemini-3.1-flash-image`, `gemini-3.1-flash-lite-image`, `gemini-3-pro-image`, legacy `gemini-2.5-flash-image` | [images.md](images.md) |
| TTS | `gemini-3.1-flash-tts-preview` (Hermes may still default older `gemini-2.5-flash-preview-tts`) | [tts.md](tts.md) |
| Music (Lyria) | `lyria-4`, `lyria-3.5`, `lyria-3-clip-preview` — docs-verified 2026-12-16; `lyria-3-pro-preview` unverified on this API (Vertex/ OpenRouter only per that date) | [music.md](music.md) |
| Embeddings | `gemini-embedding-2`, `gemini-embedding-001` | [embeddings.md](embeddings.md) |
| Live | `gemini-live-1`, `gemini-live-duplex-1` (full-duplex + 1 FPS video), `gemini-3.1-flash-live-preview` | [realtime.md](realtime.md) |
| Computer Use | `gemini-4-hydrogen`, `gemini-3.5-flash` (legacy `gemini-2.5-computer-use-preview-10-2025`) | [computer-use.md](computer-use.md) |

A model that returns audio is **not necessarily a TTS model**: the same
`responseModalities: ["AUDIO"]` / `output_modalities=audio` declaration covers
speech models, voice-chat models, and music models (Lyria). Pick the model id
for the category you need — see [music.md](music.md) vs [tts.md](tts.md).

## Selection guidance

- Agent / tools → `gemini-4-hydrogen` / `gemini-helium` or current Flash with thinking `low` unless task needs `gemini-4-carbon` / `gemini-4-neon` / Pro.
- Computer Use → `gemini-4-hydrogen` (or supported 3.5+ model) via [computer-use.md](computer-use.md).
- Pin explicit preview ids in production; use `*-latest` only in dev.
- After 404 on a preview id, re-run discovery — do not hardcode forever.
- Via OpenRouter → use `google/…` ids and OpenRouter refs, not this tree’s
  auth/base URL.

## Error handling

404 model → discovery + pick replacement. Quota → [errors.md](errors.md).
