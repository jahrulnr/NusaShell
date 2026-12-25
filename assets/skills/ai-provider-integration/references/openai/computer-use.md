# OpenAI — Computer Use (`type: "computer"`)

Drive a browser or desktop UI via an iterative screenshot → action →
screenshot loop on the **Responses API** (`POST /v1/responses`), or delegate
to an OpenAI-hosted desktop sandbox via the **Agents API** (`agents.md`).

Note: OpenAI's consumer **Skydive** feature (live video-stream desktop control
in the ChatGPT desktop app) has **no public API**. Public developer API
computer use uses the screenshot-loop contract below or an `openai_hosted`
desktop in the Agents API.

## Tool contract (GA vs legacy preview)

Use the stabilized **`{"type": "computer"}`** tool with current multimodal
models (`gpt-6.1-terra`, `gpt-6.1-sol`, `gpt-6-astra`). Avoid the legacy
`computer-use-preview` model and `type: "computer_use_preview"` schema on new
work.

| Aspect | Legacy preview (avoid) | Current (`type: "computer"`) |
|---|---|---|
| Model | `computer-use-preview` | `gpt-6.1-terra`, `gpt-6.1-sol`, `gpt-6-astra` |
| Tool declaration | `{"type": "computer_use_preview", "display_width", "display_height", "environment"}` | `{"type": "computer"}` |
| Output actions | Single action per `computer_call` | Batched **`actions[]`** array per `computer_call` |

## Request & loop contract (`POST /v1/responses`)

1. **Request:** include `{"type": "computer"}` in `tools` and send the task
   (plus an optional initial screenshot as `input_image`).
2. **Model output (`type: "computer_call"`):**

```json
{
  "type": "computer_call",
  "id": "cu_...",
  "call_id": "call_abc123",
  "status": "completed",
  "actions": [
    { "type": "move", "x": 250, "y": 120 },
    { "type": "click", "button": "left", "x": 250, "y": 120 },
    { "type": "type", "text": "OpenAI API" },
    { "type": "keypress", "keys": ["Return"] }
  ],
  "pending_safety_checks": []
}
```

3. **Safety checks:** if `pending_safety_checks` is non-empty (e.g.
   `malicious_instructions`, `sensitive_domain`), pause for explicit human or
   policy approval before executing the batch.
4. **Execute & reply (`type: "computer_call_output"`):** run every action in
   `actions[]` sequentially in your sandbox/browser driver, capture a fresh
   screenshot, and pass it back:

```json
{
  "model": "gpt-6.1-terra",
  "previous_response_id": "resp_abc123",
  "input": [
    {
      "type": "computer_call_output",
      "call_id": "call_abc123",
      "acknowledged_safety_checks": [
        {
          "id": "cu_sc_...",
          "code": "malicious_instructions",
          "message": "..."
        }
      ],
      "output": {
        "type": "input_image",
        "image_url": "data:image/png;base64,iVBORw0KGgoAAAANSU..."
      }
    }
  ]
}
```

Only include `acknowledged_safety_checks` when `pending_safety_checks` was
non-empty — omit the field otherwise (sending `null` or invalid entries can
trigger a 400).

## Action types in `actions[]`

Common operations emitted inside `computer_call.actions`:
`click`, `double_click`, `move`, `drag`, `scroll`, `type`, `keypress`,
`wait`, `screenshot`. Handle unknown action types cleanly by failing the
step back to the model or aborting rather than crashing.

## Managed alternative — Agents API

If you do not want to host the browser/desktop sandbox and loop yourself,
use the Agents API (`POST /v1/agents/sessions`, header `OpenAI-Beta:
agents=v1`) with `{"type": "computer_use"}` in `agent.tools` and
`{"type": "openai_hosted", "desktop": {"enabled": true}}` in `environment` —
see [`agents.md`](agents.md).

## Workflow

1. Run the target browser/desktop inside an isolated sandbox (Playwright,
   containerized VM/X11) — never run unreviewed model UI actions on a host
   desktop with ambient credentials.
2. Bound the loop (`MAX_STEPS`, total wall-clock timeout, repeated-action
   circuit breaker).
3. Inspect `pending_safety_checks` before executing `actions[]`.
4. Execute `actions[]` in exact order, wait briefly for UI settle if needed,
   capture one fresh screenshot, and send `computer_call_output`.
5. For long multi-turn loops, consider `context_management` compaction
   (`responses.md`) or `include: ["computer_call_output.output.image_url"]`
   when inspecting stored runs.

## Edge cases

- **Sending `acknowledged_safety_checks: null`** when no safety checks are
  pending → 400 on several endpoint/SDK versions; omit the key when empty.
- **Screenshot bloat:** base64 screenshots rapidly consume context window;
  bound viewport resolution and max iterations.
- **No progress loop:** if the model repeats the same `actions[]` on identical
  screenshots N times, abort with an explicit incomplete/error outcome.
- **Live video vs screenshot:** `type: "computer"` does **not** accept
  continuous video streams; each `computer_call_output` returns a still image.

## Error handling

API 4xx/5xx handling follows `errors.md`. Local driver failures (element/window
gone, sandbox timeout) should be surfaced clearly or aborted cleanly rather
than claiming task completion.
