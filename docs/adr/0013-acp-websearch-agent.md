# ADR-0013: ACP web search is an explicit agent backend

## Status

**Accepted — 2026-12-03.** This decision replaces the earlier probe-gated
draft. The probe gate was never built and is dropped.

## Context

NusaShell exposes one stable `web_search`/`web_fetch` surface. Searchwire
owns generic metasearch and fetch extraction; selected providers can serve a
native backend when their wire surface preserves evidence. The result document
carries `backend` and, when a preferred backend failed, `backendFallback`.

ACP agents already own web search and page fetching tools, but ACP has no
raw-search result contract. Their useful output is a synthesized answer with
citations, not ranked metasearch results. The owner accepted that difference:
an agent backend may answer as grounded evidence when it is explicitly
selected, while the metasearch remains the fallback and the sole fetch backend.

## Decision

### 1. `acp` is explicit and never part of `auto`

`websearch.backend` admits `acp`. The routing matrix is:

| Backend | `web_search` | `web_fetch` |
|---|---|---|
| `auto` | Existing provider-native resolution, otherwise Searchwire. Never ACP. | Existing provider-native resolution, otherwise Searchwire. Never ACP. |
| `searchwire` | Searchwire. | Searchwire. |
| `provider` | Existing provider-native behavior with Searchwire fallback. | Existing provider-native behavior or Searchwire. |
| `acp` | The configured ACP agent, with Searchwire fallback when the agent attempt fails. | Always Searchwire by design. |

No agent identity, model choice, slash command, tool activity, or room binding
may select `acp` implicitly. There is no per-room override.

`web_fetch` is excluded because an agent fetch surface does not contractually
preserve Searchwire's status, headers, extracted text, links, `llms.txt`,
truncation, and spill semantics. Reporting a model-processed page as a fetch
document would be false provenance. The same holds for the metasearch-only
tools — `web_search_media`, `web_search_products`, and `web_search_places`:
no provider-native or agent path exists for them under any backend, and the
product and place tools exist only while the `serper` source is enabled
and its key resolves.

### 2. The owner picks an agent and ordinary session picks

`websearch.agent` names the configured agent searches use.
`websearch.agent_options` is the ordered `[{id,value}]` pick list agents and
personas already use. The picks sit over the agent's own defaults; the model is
the pick with id `model`, while effort, mode, and every other option remain
ordinary agent-specific picks. There is no separate `agent_model` key.

`backend=acp` requires a non-empty `agent`. Setting `agent` to an unknown
configured id is `400`, and the whole settings write is refused before anything
is stored.

### 3. One fresh constrained session serves one search

A production search never reuses the calling room or its agent session. Each
search opens one fresh ACP session with:

- an empty dedicated `<storage>/websearch` working directory;
- zero MCP servers and no extra folders;
- the `websearch-agent` instructions instead of NusaShell's normal session
  guidance;
- no owner profile;
- no persona, transcript, or thread binding.

When the owner has not picked `mode`, NusaShell asks the runtime for the
agent's offered options and prefers the first offered mode whose value matches,
case-insensitively and in this order, `read-only`, `readonly`, `ask`, or
`plan`. The agent-default mode is replaced by that exact offered value. The
owner's explicit `mode` pick always wins.

The search session never inherits the agent's configured approval policy.
Its approval callback allows only actions classified `read`, `search`,
`fetch`, or `think`; every other action, including execute and edit, is
rejected. Elicitations are declined because no person is present. After the
turn — success, error, or cancellation — the session is synchronously
discarded: deleted when the agent supports deletion, otherwise closed. The
agent process itself may remain shared with ordinary rooms.

### 4. Output is honest grounded evidence

An ACP success returns:

```json
{
  "query": "owner query",
  "resultType": "grounded_answer",
  "answer": "Markdown answer from the agent",
  "results": [
    {
      "title": "citation title",
      "url": "https://example.test/",
      "sources": ["acp:<agent-id>"]
    }
  ],
  "backend": "acp",
  "backendAgent": { "id": "<agent-id>", "model": "<model when reported>" }
}
```

`resultType` is required and must be `grounded_answer`. `answer` remains the
agent's Markdown synthesis. `results` is extracted from Markdown links in that
answer, in order, deduplicated by URL, and capped at the requested limit. Only
parseable absolute `http`/`https` URLs with a host count. The harness invents
no snippets, score, usage, or model; `backendAgent.model` is omitted when the
agent reports none.

### 5. Failure and cancellation

Zero valid citations is an ACP failure with the exact cause `the agent cited
no web page`. Agent startup, turn, invalid-answer, and zero-citation failures
fall back to Searchwire in the same call. The resulting document keeps
`backend: "searchwire"` and carries bounded `backendFallback` text beginning
`acp failed: `. Cancellation is different: a canceled call returns the
context cancellation and does not fall back to paid or network work.

Normal Searchwire output, key scrubbing, budgeting, middle truncation, and
conversation-owned spill behavior are unchanged. `web_fetch` has no ACP path
and therefore carries no ACP fallback note merely because the configured
backend is `acp`.

### 6. Why no probe gate

The earlier draft required an owner-triggered, process-local probe before any
production search. That gate resets on every server or worker restart and on
configuration drift, so the owner would have to re-test before searches work
again without gaining durable evidence about a heterogeneous agent surface.
The accepted backend replaces it with validation on every call: an answer
counts only when it cites usable `http`/`https` pages, and the permission
filter confines every search session to read/search/fetch/think regardless of
the agent's stored approval policy. This evidence is fresh for the call being
served instead of a process-local claim about an earlier call.

### 7. Trade-offs

- The agent process is shared with ordinary rooms; there is no separately
  restricted client process. Isolation comes from the fresh session, empty
  workspace, missing MCP/folder inputs, instruction replacement, mode pick,
  approval filter, and mandatory discard.
- An agent running in a mode that never asks permission is limited only by
  that mode for operations the agent performs internally without asking the
  client. The read-only preference mitigates this but does not create a
  vendor-enforced sandbox.
- Concurrent searches open parallel fresh sessions. There is no hidden queue
  or cross-search serialization in this slice.
- Cost is one agent turn per search; the fallback does not refund a failed
  agent turn.
- Because output is a cited answer, callers do not receive raw ranked
  metasearch results from the ACP backend. That is explicit in
  `resultType: "grounded_answer"` rather than hidden behind the searchwire
  result shape.
