# OpenAI — GPT-Live API (`/v1/live/sessions`)

Full-duplex conversational voice and live video/screen-share sessions
(`gpt-live-1`, `gpt-live-1.1`, `gpt-live-1.2`). **Separate contract** from the
Realtime API (`/v1/realtime`, see [`realtime.md`](realtime.md)): different
endpoints, handshake, delegation model, and per-second session billing.

Auth: `Authorization: Bearer $OPENAI_API_KEY` on server-initiated calls
(WebRTC signaling / SIP / backend WebSocket). Never expose `$OPENAI_API_KEY`
to browsers or mobile apps.

## When to use which path

| Goal | Start here |
|---|---|
| Full-duplex voice + optional live video/screen share + backend delegation | `gpt-live-1.2` on `/v1/live/sessions` (this file) |
| Direct turn-managed voice agent (`/v1/realtime`, `gpt-realtime-2.1`) | [`realtime.md`](realtime.md) |
| Live translation or transcript-only deltas (`gpt-live-transcribe`) | [`realtime.md`](realtime.md) |
| OS cursor/keyboard automation (screenshot loop or hosted desktop) | [`computer-use.md`](computer-use.md) / [`agents.md`](agents.md) |

## Transports

| Transport | Endpoint / setup | Use when |
|---|---|---|
| **WebRTC** | `POST https://api.openai.com/v1/live/sessions` with `transport.type = "webrtc"` and client SDP offer → `201 Created` with SDP answer | Browser / mobile audio + live camera or screen-share video tracks |
| **WebSocket** | `wss://api.openai.com/v1/live/sessions` (no query params; first client frame must be `session.start`) | Server-side audio pipeline |
| **SIP** | `POST https://api.openai.com/v1/live/sessions` with `transport.type = "sip"` + E.164 destination and trunk credentials; attach sideband WS at `/v1/live/sessions/{session_id}/attach` | Telephony / outbound voice calls |

## Positive case — WebRTC session (`gpt-live-1.2`)

`gpt-live-1.2` (released 2026-12-18) supports **full-duplex live video and
screen-sharing input** alongside voice by carrying video streams in the
WebRTC connection (callers can toggle camera/screen mid-session without
restarting).

```bash
curl -s https://api.openai.com/v1/live/sessions \
  -H "Authorization: Bearer $OPENAI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "session": {
      "model": "gpt-live-1.2",
      "instructions": "Be concise. Ask for clarification when needed.",
      "speech_eagerness": "medium",
      "audio": {
        "output": { "voice": "marin" }
      },
      "delegation": {
        "type": "responses",
        "backend_model": "gpt-6.1-terra",
        "tools": []
      }
    },
    "transport": {
      "type": "webrtc",
      "sdp": "<Client_SDP_Offer>"
    }
  }'
```

- Returns `201 Created` with the `session` object and server SDP answer.
- For **WebSocket** (`wss://api.openai.com/v1/live/sessions`), connect without
  query parameters, send `{"type": "session.start", "session": {...}}` as the
  very first message, and wait for `session.started`.

## Session configuration & delegation

- `session.model`: `gpt-live-1.2` (voice + live video/screen share),
  `gpt-live-1.1`, `gpt-live-1`.
- `session.speech_eagerness`: `low` | `medium` | `high` — controls how
  quickly the model begins speaking during conversational pauses.
- `session.delegation`: splits low-latency live perception from heavier
  reasoning/tool execution so the voice stream stays responsive:
  - `client` (default): your app receives tool/delegation events over the data
    channel/socket, runs business logic, and returns results to the live
    session.
  - `responses`: GPT-Live delegates reasoning/tool calls directly to a
    configured Responses backend model (`backend_model`, `tools`) and injects
    results back into the live stream.

## Workflow

1. Confirm whether the feature needs `/v1/live/sessions` (full-duplex
   voice/live video + delegation, per-second live session clock + backend
   tokens) or `/v1/realtime` (`realtime.md`).
2. Keep `OPENAI_API_KEY` on your backend; mint/broker the WebRTC SDP exchange
   on your server and return the SDP answer to the client.
3. Choose `delegation` (`client` for app-owned auth/actions, `responses` for
   managed backend reasoning).
4. For SIP calls, attach a sideband WebSocket to
   `/v1/live/sessions/{session_id}/attach` to observe ringing/answer/hangup
   events because `POST /v1/live/sessions` returns before the callee answers.

## Edge cases

- **Not a Skydive / OS-control API:** `gpt-live-1.2` sees live camera or
  shared-screen video and delegates tools, but it does **not** emit native
  continuous-video OS mouse/keyboard actions like ChatGPT desktop's Skydive
  feature (which has no public API). For UI control, use `computer-use.md` or
  `agents.md`.
- **WebSocket handshake order:** sending audio/events before `session.start` /
  `session.started` fails the socket. Do not pass `?model=...` in the
  `/v1/live/sessions` WebSocket URL.
- **Chat Completions / Responses still reject video:** `video_url` /
  `input_video` on `/v1/responses` or `/v1/chat/completions` returns 400
  (`multimodal.md`); live video input on OpenAI is specific to `gpt-live-1.2`
  over `/v1/live/sessions`.
- **Voices differ from TTS/Realtime:** validate voice ids against the
  GPT-Live list (e.g. `marin`, `luciernaga`, regional voices).

## Error handling

Non-2xx on `POST /v1/live/sessions` returns the standard JSON error envelope
(`errors.md`). For mid-session tool errors under `delegation`, return the
tool failure to the session instead of dropping the live audio/video stream.
