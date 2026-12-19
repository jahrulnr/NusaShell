# OpenAI — Agents API (Beta)

Managed, durable cloud agent sessions and scheduled automations running on
OpenAI's hosted harness (public beta since 2026-09-10). Unlike the stateless
or caller-looped **Responses API** (`responses.md`), the Agents API owns the
agent execution loop, context compaction, subagent orchestration, and optional
hosted execution sandboxes.

Auth & required beta header on **all** Agents API requests:

- `Authorization: Bearer $OPENAI_API_KEY`
- **`OpenAI-Beta: agents=v1`**

## Endpoints

| Surface | Path | Purpose |
|---|---|---|
| Sessions | `POST /v1/agents/sessions` | Create a durable agent session (supports `stream: true`) |
| Sessions | `GET /v1/agents/sessions` | List/query sessions (e.g. by metadata `request_id`) |
| Sessions | `GET /v1/agents/sessions/{session_id}` | Inspect session state, spend, and turns |
| Automations | `POST /v1/agents/automations` | Create scheduled/recurring or one-time agent automations |
| Automations | `GET /v1/agents/automations` | List project automations |
| Automations | `GET` / `POST /v1/agents/automations/{automation_id}` | Retrieve or update an automation |

## Positive case — create a hosted session

```bash
curl https://api.openai.com/v1/agents/sessions \
  -H "Authorization: Bearer $OPENAI_API_KEY" \
  -H "OpenAI-Beta: agents=v1" \
  -H "Content-Type: application/json" \
  -d '{
    "agent": {
      "model": "gpt-6-astra",
      "instructions": "Inspect the workspace and run verification.",
      "tools": [
        { "type": "computer_use" },
        { "type": "web_search" }
      ]
    },
    "environment": {
      "type": "openai_hosted",
      "desktop": { "enabled": true }
    },
    "spend_control": {
      "limit": 500
    },
    "input": "Open the target page and verify the checkout button renders.",
    "stream": true
  }'
```

Official SDKs expose this under beta namespaces (e.g. Python
`client.beta.agents.sessions.create(...)`, Node `client.beta.agents.sessions.create(...)`,
Go `client.Beta.Agents.Sessions.New(...)`) and automatically inject
`OpenAI-Beta: agents=v1`.

## Request contract fields

- **`agent`**: inline configuration (`model`, `instructions`, `tools`) or a
  saved agent reference. Supported `agent.tools` include `function`,
  `web_search`, `mcp`, and `computer_use`.
- **`environment`**:
  - `{"type": "openai_hosted"}` — OpenAI provisions a managed sandbox (shell,
    files); add `"desktop": {"enabled": true}` when using `{"type": "computer_use"}`.
  - `{"type": "none"}` — no OpenAI workspace sandbox; agent uses only external
    tools / functions.
- **`spend_control`**: `{"limit": <integer>}` in **US cents** (e.g. `500` =
  $5.00). Tracks session spend on a best-effort basis and halts execution when
  reached.

## Spend & lifecycle events

When streaming or inspecting sessions, handle budget guardrail events:

- `AgentSessionBudgetConsumedPercentageEvent` — emitted as spend crosses
  configured thresholds of `spend_control.limit`.
- `AgentSessionBudgetReachedEvent` — emitted when the hard cap hits
  (`budget_reached`); the session rejects further input until cleared/raised.

## Workflow

1. Choose **Responses API** (`responses.md`) when your application must own
   the tool loop, local workspace, or exact prompt/message state. Choose
   **Agents API** when you want OpenAI to host the durable session, sandbox,
   and scheduling (`automations`).
2. Always set `OpenAI-Beta: agents=v1` on raw HTTP calls.
3. Always configure `spend_control.limit` on autonomous/scheduled sessions so
   loops cannot burn unbounded budget.
4. Check terminal session status (`completed`, `failed`, `budget_reached`)
   before presenting results.

## Edge cases

- **Missing `OpenAI-Beta: agents=v1`** on raw HTTP calls → 400/404.
- **`spend_control.limit` units:** value is **US cents**, not dollars or tokens.
- **`computer_use` without hosted desktop:** `{"type": "computer_use"}` in
  `agent.tools` requires `environment.type = "openai_hosted"` with
  `desktop.enabled = true`. If you run your own browser/VM driver, use
  `{"type": "computer"}` on `/v1/responses` instead (`computer-use.md`).
- **Beta contract stability:** expect additive fields/events across releases
  while `agents=v1` remains in beta; pin SDK versions in production.

## Error handling

Standard OpenAI HTTP error envelopes apply (`errors.md`). Treat
`budget_reached` as a non-retryable guardrail stop requiring user/owner
approval to raise or reset the budget.
