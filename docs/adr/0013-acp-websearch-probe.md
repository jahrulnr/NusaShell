# ADR-0013: ACP web search is an explicit probe-gated worker backend

## Status

**Accepted — 2026-11-30 — BL-37 conditional probe contract.** Base
`8ff10ab` plus the shared dirty tree. This implements the owner's approval
of the conditional probe assessed in
`~/.memory/media-jahrulnr-storage-workspace-nusashell/assessments/2026-11-30-acp-websearch/`.
It does not make ACP a general production search backend.

## Context

NusaShell exposes one stable `web_search`/`web_fetch` surface. Searchwire
owns generic metasearch and fetch extraction; selected providers can serve a
native backend when their wire surface preserves evidence. The result document
carries `backend` and, when a preferred backend failed, `backendFallback`.

The owner asked whether ACP agents that already have web search can serve as
another backend. The BL-37 assessment found three limiting facts:

1. ACP v1 has no normative web-search capability and no raw-search result
   contract. Tool names and slash commands are not capability evidence.
2. Agent support is heterogeneous. Some agents expose read-only-like modes
   and session close/delete, but not the same combination; Gemini has public
   web-tool evidence while its stored catalog lacks cleanup evidence.
3. The useful agent output is normally a synthesized answer with citations,
   not raw ranked metasearch results.

The owner still approved a conditional experiment and added the lifecycle
constraint that the worker must be fire-and-forget: the search result is
copied back and the worker room/session is removed. The smallest safe slice
therefore needs a wire contract that makes the experiment explicit without
weakening the existing tool surface.

## Decision

### 1. `acp` is explicit and never part of `auto`

`websearch.backend` gains the value `acp`. The routing matrix is:

| Backend | `web_search` | `web_fetch` |
|---|---|---|
| `auto` | Existing provider-native resolution, otherwise Searchwire. Never ACP. | Existing provider-native resolution, otherwise Searchwire. Never ACP. |
| `searchwire` | Searchwire. | Searchwire. |
| `provider` | Existing provider-native behavior with Searchwire fallback. | Existing provider-native behavior or Searchwire. |
| `acp` | Probe-gated dedicated ACP worker with Searchwire fallback. | Always Searchwire by design. |

No agent identity, slash command, tool activity, model choice, or room binding
may select `acp` implicitly. There is no per-room override in this slice.

`web_fetch` is excluded because an agent fetch surface does not contractually
preserve Searchwire's status, headers, extracted text, links, `llms.txt`,
truncation, and spill semantics. Reporting a model-processed page as a fetch
document would be false provenance.

### 2. The worker is dedicated, hidden, and fire-and-forget

`websearch.agent` names a configured agent dedicated to search work.
`websearch.agent_model` optionally names its model; empty uses the agent's
current/default model. The backend never reuses the calling room's bound
agent session.

One production search uses one fresh ACP session:

1. empty scratch working directory;
2. zero MCP servers and no extra folders;
3. a dedicated ACP client initialized without filesystem or terminal client
   capabilities;
4. a harness-recognized read-only-like session mode applied;
5. every permission and elicitation request declined;
6. one strict prompt carrying the query, the effective limit, and the JSON
   output contract;
7. cancellation on timeout or caller cancellation;
8. mandatory discard through `session/delete` when available, otherwise
   `session/close`.

No visible NusaShell conversation room is created. This is stricter than the
owner's room-deletion constraint: there is no room to delete; the ACP session
is the thing discarded. A restricted worker process may be reused across
searches only when its initialize-time capabilities remain the restricted set
and every session is discarded. Process reuse never implies session reuse.

A worker that can neither close nor delete sessions is ineligible. A cleanup failure
on probe or production search fails the gate until the owner probes again.

### 3. The probe gate is owner-triggered and process-local

ACP cannot tell NusaShell whether an agent really has web search. The only
admissible evidence in this slice is a real owner-triggered probe for the
current worker selection.

`POST /api/websearch/test` with `tool=search` while `backend=acp` is the only
probe trigger. It is synchronous and may incur one real agent turn. Every such
test is a fresh probe, including after an earlier pass. The probe tests the
worker directly and never substitutes the Searchwire fallback: a worker
failure is the probe result. A probe passes only when the lifecycle in
section 2 holds, every reported tool call has ACP kind `search`,
`fetch`, or `think`, the final answer validates as the grounded output
contract, and session cleanup succeeds. A missing kind,
`other`, `read`, `edit`, `delete`, `move`, `execute`, or `switch_mode` fails
the probe because tool names are opaque metadata rather than proof of the
operation.

Probe state is process-local, not persisted configuration. It becomes
`unknown` after server restart, worker process restart, a changed
`agent`/`agent_model` selection, or a changed agent launch definition. This
conservative reset is deliberate: a passing probe is evidence for the current
process and configuration, not a permanent capability claim.

Production `web_search` may use ACP only while the current gate is `passed`.
When the gate is `unknown`, `running`, or `failed`, the worker is not started
and Searchwire serves the call with an explicit fallback note.

### 4. Status exposes selection, eligibility, and probe state

`GET /api/websearch` adds:

- `agent` and `agentModel` — the stored worker selection;
- `agentProblem` — a bounded display-safe selected-worker problem, omitted
  when none exists;
- `agentProbe` — `{ state, agent, agentModel, checkedAt?, reason?,
  durationMs?, cleanup? }`, where state is `unknown`, `running`, `passed`,
  or `failed`, and cleanup is `verified` or `failed` after a completed probe;
- `agents` — configured agents projected as `{ id, name, eligibility,
  reason? }`.

`eligibility` is a preflight hint, not a capability claim:

- `eligible`: current catalog evidence shows either session close or delete
  and a harness-recognized read-only-like mode;
- `unknown`: evidence is absent;
- `ineligible`: current evidence positively misses one of those hard gates.

In this slice a recognized mode is a session option with id `mode` whose
offered values include one of `read-only`, `readonly`, `ask`, or `plan`
(case-insensitive). When several are offered, the worker prefers them in that
order. This is deliberately narrow: a vendor-specific collaboration or
reasoning mode is not evidence of a read-only tool boundary.

The status read never initializes an agent or starts a paid probe. The probe
remains the deciding check because catalog evidence can be stale and says
nothing about search availability.

### 5. Output is honest grounded evidence, not raw search

An ACP success returns the existing search-document envelope with additive
provenance:

```json
{
  "query": "owner query",
  "resultType": "grounded_answer",
  "answer": "synthesized answer from the agent",
  "results": [
    {
      "title": "result title",
      "url": "https://example.test/",
      "snippet": "evidence excerpt",
      "sources": ["acp:<agent-id>"]
    }
  ],
  "backend": "acp",
  "backendAgent": { "id": "<agent-id>", "model": "<resolved model when known>" }
}
```

Rules:

- `resultType` is required and must be `grounded_answer`.
- `backend` is `acp`; `backendAgent.id` identifies the actual worker;
  `backendAgent.model` is omitted when the resolved model is unknown.
- `answer` remains model synthesis. It must never be rewritten or presented
  as raw Searchwire output.
- `results` contains validated citations only. URLs must be absolute
  `http`/`https`.
- `score` is omitted unless the worker supplies a numeric ordering score; the
  harness does not invent one.
- `agentUsage` is optional and copies only usage fields the agent reported
  (`used`, `size`, `cost`). Missing usage is unknown, never zero.
- Existing output budgeting, middle truncation, and conversation-owned spill
  behavior still apply.

The worker's final answer must be exactly one JSON object shaped as
`{ "answer": string, "results": [{ "title": string, "url": string,
"snippet": string, "score"?: number }] }`, with no Markdown fence or prose and
with 1..requested-limit results. Unknown JSON keys are ignored and never
reach the normalized document. Invalid JSON, zero usable citations,
non-HTTP(S) citations, tool activity outside the allowed
`search`/`fetch`/`think` kinds, approval/elicitation requirements,
timeout/cancellation, or cleanup failure invalidates the attempt.

### 6. Failure, cancellation, concurrency, and cost

The first slice serializes ACP work for one configured worker. A concurrent
production search does not queue hidden paid work; it uses Searchwire with a
worker-busy fallback note. A concurrent probe request is `409`.

There is no automatic paid retry. A failed, unavailable, unprobed, timed-out,
or invalid ACP path falls back to Searchwire. The resulting document keeps
`backend: "searchwire"` and carries bounded `backendFallback` text that
distinguishes:

- `acp skipped` — the gate or worker was unavailable and no worker turn ran;
- `acp failed` — a worker turn ran and failed.

Fallback text is display-safe and does not include credential values. If
Searchwire itself fails, the tool error is the Searchwire error as today.

The ACP attempt uses the smaller of the configured web-search timeout and the
existing tool-call deadline. Cancellation sends `session/cancel`, then the
same mandatory discard path. If the agent does not finish cleanup inside the
cleanup grace period, the worker process is stopped as containment; process
termination is not represented as proof of session deletion.

### 7. Settings mutation rules

`PATCH /api/websearch` accepts `agent` and `agent_model` in addition to the
existing keys. `backend=acp` requires a non-empty `agent` in the resulting
configuration. Setting `agent` to an unknown configured id is `400`; empty
clears the selection only while the resulting backend is not `acp`.
`agent_model` is an opaque agent model id and empty clears the pin.

Writes remain all-or-none. Changing `agent` or `agent_model` makes the probe
gate for the new selection `unknown`. The keys may remain stored while the
backend is not `acp`, exactly as provider/model selections can remain stored
while another backend is active.

## Public surface

The exact wire projection and schemas are in `docs/api/contract.md` and
`docs/api/openapi.yaml`:

- `WebSearchStatus` gains `agent`, `agentModel`, `agentProblem`, `agentProbe`,
  and `agents`;
- `WebSearchAgentProbe` defines `state`, `agent`, `agentModel`, `checkedAt`,
  `reason`, `durationMs`, and `cleanup`;
- `WebSearchAgentOption` defines `id`, `name`, `eligibility`, and `reason`;
- `WebSearchACPGroundedOutput`, `WebSearchACPResult`,
  `WebSearchACPBackendAgent`, and `WebSearchACPUsage` define the grounded
  search document;
- the `/api/websearch/test` response may include `probe` after an ACP probe.

## Not covered

- automatic ACP selection through `auto`;
- per-room worker selection;
- ACP-backed `web_fetch`;
- parallel ACP workers;
- persistent probe evidence across restart;
- capability inference from slash commands, tool names, or historical
  transcripts;
- a visible fire-and-forget NusaShell room;
- direct vendor search APIs;
- production support claims for arbitrary ACP agents.

## Acceptance

1. With `backend` unset, `auto`, `searchwire`, or `provider`, no ACP worker is
   started for `web_search`.
2. `backend=acp` requires `agent`; an unknown agent id is rejected and no
   partial PATCH lands.
3. `GET /api/websearch` projects the new fields without starting a process or
   paid probe.
4. A production search with probe state `unknown`, `running`, or `failed`
   does not start the worker and returns Searchwire with explicit
   `backendFallback`.
5. The owner-triggered probe uses a fresh restricted session, zero MCP
   servers, no fs/terminal client capability, a recognized read-only-like
   mode, denied approvals, strict output validation, and verified
   close/delete cleanup.
6. Invalid output, non-search tool activity, timeout/cancellation, or cleanup
   failure marks the probe failed; removing the cleanup invocation makes a
   test fail with an assertion.
7. ACP success emits `backend: "acp"`, `backendAgent`, and
   `resultType: "grounded_answer"`; it never masquerades as raw Searchwire
   output.
8. `web_fetch` always emits the Searchwire fetch contract and never reports
   `backend: "acp"` in this slice.
9. Concurrent ACP work is serialized; the loser falls back or the concurrent
   probe request is `409` as specified.
10. Restart or changing the worker selection makes the probe state `unknown`.

## Handoff boundaries

BE owns the config/domain/service/application wiring and tests for the probe
worker, probe gate, output normalization, settings projection, and fallback
behavior. FE owns only presentation of the new Settings fields and states
after this wire contract is accepted. This ADR does not authorize UI copy
that calls ACP results raw search, provider-native search, or a general ACP
capability.
