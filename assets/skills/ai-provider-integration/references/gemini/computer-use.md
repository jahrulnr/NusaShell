# Gemini — Computer Use (`computer_use`)

Build browser, mobile, or desktop GUI control agents via an iterative
screenshot → UI action → screenshot loop. Computer Use is **GA** on current
Gemini 3.5+ / Gemini 4 models (such as `gemini-4-hydrogen`), succeeding the
earlier `gemini-2.5-computer-use-preview-10-2025` preview.

Auth: `x-goog-api-key: $GEMINI_API_KEY` on `generativelanguage.googleapis.com`
(or Vertex AI auth per [`vertex.md`](vertex.md)).

## API paths

| Path | When to use | Tool declaration |
|---|---|---|
| **Interactions API** (`POST /v1beta/interactions`) | Recommended for stateful multi-turn agent loops (`previous_interaction_id`) | `{"type": "computer_use", "environment": "browser"}` |
| **`generateContent`** (`generate-content.md`) | Stateless / caller-managed history (`contents[]`) | `{"computer_use": {"environment": "ENVIRONMENT_BROWSER"}}` |

Environments: `browser` / `ENVIRONMENT_BROWSER`, `mobile` /
`ENVIRONMENT_MOBILE`, `desktop` / `ENVIRONMENT_DESKTOP`.

## Positive case — Interactions API

```bash
curl -X POST "https://generativelanguage.googleapis.com/v1beta/interactions" \
  -H "x-goog-api-key: $GEMINI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gemini-4-hydrogen",
    "input": "Search for Gemini API documentation on Google.",
    "tools": [
      { "type": "computer_use", "environment": "browser" }
    ]
  }'
```

When chaining turns with `previous_interaction_id`, send **only the new
turn input/tool result** — do not resend or duplicate earlier conversation
turns in `input`, or the API rejects the state collision. Inspect an existing
session via `GET /v1beta/interactions/{interaction_id}`.

## Execution loop & capabilities

Because Gemini outputs structured UI actions rather than controlling your
host OS directly, pair it with a client driver (Playwright / CDP for browser,
ADB for Android, or a sandboxed desktop driver):

1. **Observe:** capture a screenshot of the viewport and pass it to the model.
2. **Think:** Gemini returns UI actions (click, type, scroll, navigate) plus
   an **`intent`** field explaining why it chose that step.
3. **Safety check (`safety_decision`):** if the model flags a sensitive
   category (e.g. financial transaction, sensitive data modification) with
   `require_confirmation`, pause for explicit human-in-the-loop approval.
4. **Act & reply:** execute the action in your sandbox, capture the updated
   screenshot, and return it in the next turn. If a `safety_decision`
   required confirmation and the human approved, pass
   **`safety_acknowledgement: true`** with the function result and new
   screenshot; if declined, abort cleanly.

Additional controls:

- **Prompt-injection detection:** opt-in screenshot scanning to intercept
  adversarial instructions embedded inside rendered pages.
- **Configurable safety policies:** policy categories, confirmations, and
  overrides.

## Workflow

1. Run the target browser/emulator/desktop inside an isolated sandbox with
   step limits and wall-clock timeouts.
2. Pick **Interactions API** (`/v1beta/interactions`) for server-managed turn
   state via `previous_interaction_id`, or `generateContent` when your app
   owns full history (preserving `thoughtSignature` bytes on Gemini 3+ tool
   turns — see `tools.md` / `thinking.md`).
3. Enforce `safety_decision` confirmation gates before running sensitive
   actions; send `safety_acknowledgement: true` only after explicit approval.
4. Cap repeated identical actions to prevent infinite UI loops.

## Edge cases

- **Duplicating history with `previous_interaction_id`:** sending full past
  turns alongside `previous_interaction_id` causes a state collision error;
  pass only the new turn delta.
- **Ignoring `safety_decision`:** executing a `require_confirmation` action
  without user confirmation bypasses the HITL guardrail, and omitting
  `safety_acknowledgement: true` on continuation fails the safety contract.
- **Screenshot loop, not live video OS control:** public Gemini Computer Use
  operates on step-by-step screenshots, not continuous live video cursor
  streaming (live 1 FPS video/audio conversation belongs to `realtime.md`).

## Error handling

Schema/state errors → 400 (`errors.md`). Local driver errors (target element
gone, browser crash) should be reported cleanly or aborted without claiming
completion.
