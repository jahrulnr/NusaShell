# Gemini — Live / realtime voice & video

Bidirectional voice and live vision via the **Gemini Live** / Live
Interactions WebSocket (`v1beta`, `BidiGenerateContent` / Constrained
variant), not `generateContent` HTTP. For browser/mobile WebRTC with echo
cancellation, pair the Live WebSocket backend with an RTC bridge (such as
LiveKit Agents or Pipecat).

Auth: API key on the Google AI Studio Live endpoint.  
OpenClaw: `extensions/google` realtime voice provider + Control UI Talk
(`realtime-talk-google-live*`). Hermes: **no** Live client in the audited
tree — use HTTP TTS ([tts.md](tts.md)) or another realtime provider.

## Endpoint (AI Studio)

```text
wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1alpha.GenerativeService.BidiGenerateContentConstrained
```

(Exact path/version moves — confirm against current Live docs before ship.)

## Models & capabilities

| Model | Behavior | Notes |
|---|---|---|
| `gemini-live-1` | Production turn-based voice + video with barge-in | 70+ languages, configurable thinking levels (`minimal`/`low`/`medium`/`high`), preset voices (default `Fola`) |
| `gemini-live-duplex-1` | Full-duplex on a single continuous timeline | Listens, sees (1 FPS camera/screen input), thinks, and speaks simultaneously with backchannels and smooth barge-in |
| `gemini-3.1-flash-live-preview` | Earlier preview Live model (verify live list) | Drops some older NON_BLOCKING / affective fields (OpenClaw notes) |

- Tool calls over the live session (name rules stricter than HTTP tools).
- Requires a paid-tier `GEMINI_API_KEY` (concurrent session limits apply per
  tier) and `v1beta`; Live Interactions typically requires `store: false`.

## Practical rules

1. Prefer `gemini-live-1` (turn-based production) or `gemini-live-duplex-1`
   (full-duplex audio + 1 FPS live camera/screen); verify active ids via live
   model discovery.
2. `temperature: 0` can yield transcripts **without** audio — avoid for
   spoken agents.
3. Tool names: leading letter/underscore, max length ~128.
4. Session setup is a first WS message (setup/model/voice/modalities); then
   realtime client content / tool responses.
5. Idle / connect timeouts still apply; tear down WS on user stop to halt
   billing.
6. Live API handles audio/video conversation + tool calling, **not** direct
   OS cursor/keyboard control (use `computer-use.md` for GUI automation).

## When not to use Live

- One-shot “read this string aloud” → [tts.md](tts.md).
- Text agent with tools → [generate-content.md](generate-content.md) +
  [tools.md](tools.md).
- Vertex-only environments → confirm Live availability on Vertex before
  depending on the AI Studio WS URL ([vertex.md](vertex.md)).

## Error handling

Auth/setup failures close the socket — surface the setup error payload.
Do not retry setup in a tight loop on 401/403. Quota → [errors.md](errors.md).
