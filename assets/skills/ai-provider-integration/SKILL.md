---
name: ai-provider-integration
description: >-
  AI provider integration for applications: choose and integrate a provider API
  or connect the application as a client to an Agent Client Protocol (ACP)
  agent. Use for model requests, streaming, tools, media or jobs on provider
  APIs, and for agent sessions, progress, approvals and cancellation over ACP.
metadata:
  short-description: Build app features with provider APIs or ACP agents
---

# AI provider integration

## Routing: choose who owns the AI work

| Provider API | ACP agent |
|---|---|
| The application sends model requests and owns history, data flow, and any tool loop. Use it for features like a document summarizer with a defined response shape, a chat with application-owned actions, or media generation. | The application is a client of an existing Agent Client Protocol runtime. The agent owns its model and execution loop; the application opens or restores a session, handles progress and any client callbacks, and presents the outcome. Use it, for example, to put an existing workspace agent behind an app's task panel. |
| Start with the matching provider below; then read the exact endpoint contract. | Start with `references/acp/README.md`; use the contract for the negotiated version and the agent you will actually run. |

## Scope: build the AI feature in the target application

Apply the integration to the project the user is building. Reuse that
project's boundaries; this skill is not a framework scaffold, a prompt-design
workflow, or a guide to configuring or extending the assistant host. A model
endpoint is not an agent runtime: don't substitute one for the other just
because they can use the same model.

## Agent workflow

1. Start from the app feature: name the input, expected result, how the app
   recognizes completion or failure, and who owns context and any actions.
   Choose the route above from those needs, not from the provider's brand.
2. Read `references/_shared/integration-lifecycle.md`, then the chosen wire
   contract. Verify the exact endpoint/model or agent/version and the
   features the app actually needs. Use the project's credential setup;
   don't ask the user to paste a secret. Never build a sign-in that spends an
   Anthropic Claude consumer subscription (Free, Pro, Max) or a Google
   Antigravity/Gemini CLI account's OAuth token from third-party code: both
   vendors forbid it. Read plan usage through the vendor's own agent — the
   Antigravity CLI's `usage` command, or ACP `quota/status` on Claude and
   Codex agents; NusaShell never reads those tokens. Use an API key or
   cloud provider, or run the vendor's own
   agent over ACP (NusaShell: `docs/adr/0017-subscription-sign-in-policy.md`).
3. Wire one path from the app action to the AI boundary and back. A summarizer
   should return its usable result from one real request shape. An agent task
   panel should open or restore a session, submit the task, and distinguish
   progress from the terminal outcome. Add tools, replay, or jobs only when
   required by the feature.
4. Verify the wire with a deterministic fixture or a minimal authorized
   smoke test, then assert what the app delivers: result, error, and, when
   relevant, partial output, cancellation, or recovery without duplicate
   work. Report what the fixture cannot tell you about a real model/agent.
   Without a fixture of your own, [FakeAgents](https://github.com/jahrulnr/FakeAgents)
   fakes OpenAI, Anthropic, OpenRouter and ACP locally, with no key or token
   spend (`references/_shared/verification.md`).

## Provider API routes

| Surface | Start here |
|---|---|
| OpenAI | `references/openai/README.md` |
| OpenRouter | `references/openrouter/README.md` |
| Gemini / AI Studio / Vertex | `references/gemini/README.md` |
| Anthropic / Claude | `references/anthropic/README.md` |
| AWS Bedrock Converse | `references/bedrock/README.md` |
| Azure OpenAI / Microsoft Foundry | `references/azure/README.md` |
| OpenAI-compatible, local inference, or a gateway | `references/_shared/openai-compatible-providers.md`, `references/_shared/local-inference.md`, or `references/_shared/gateways.md` |
| Provider comparison and model capabilities | `references/_shared/provider-matrix.md` and `references/_shared/capability-contract.md` |
| Media, conversational audio, embeddings, ranking, typed decisions/extractions, or async jobs | `references/_shared/modalities.md`, then the provider router |
| Media on an OpenAI-compatible provider (NanoGPT, Venice, Vercel, Mistral, Z.ai, Meta Muse, MiniMax, …) | `references/_shared/media-dialects.md` |
| Runnable provider API sample | `scripts/samples/README.md` (raw HTTP Responses API with a Go chat app) |

Read the optional `references/codex/README.md`, `references/copilot/README.md`,
or `references/opencode/README.md` only when the task names that runtime's
specific backend or client behavior. These are not substitutes for the
public provider API or ACP contracts.

Balance readings: OpenRouter (`GET /api/v1/key`), DeepSeek (`GET /user/balance`), Kimi/Moonshot (`GET /v1/users/me/balance`), Vercel AI Gateway (`GET /v1/credits`). No balance endpoint: OpenAI API platform, Groq, Mistral, Gemini.

## Hard rule: protect the prompt cache

Providers call prompt caching optional. In an integration it is not: any
feature that sends more than one request over the same context (a chat, an
agent loop, a compaction, repeated questions over one document) ships with
caching working and verified. Without it every step pays full price for the
whole history again.

Caching is a prefix match: one changed byte makes everything after it full
price. So each request starts with exactly what the previous one sent, then
adds to the end.

1. **Turn it on where it is opt-in, by default.** Anthropic Messages caches
   nothing without `cache_control`. OpenAI, Gemini, DeepSeek and others cache by
   themselves, but some also need a stable key or session header to reach the
   same server. Check the wire's own reference.
2. **Append only.** Never edit, reorder, trim, or re-render a message, tool
   result, image, or reasoning block that was already sent. Replay reasoning
   and signatures unchanged. A correction is a new message.
3. **Freeze the front.** Keep the system prompt and tools identical for the
   whole conversation, with deterministic JSON. Time, ids, and changing state go
   in a later message.
4. **Keep your own copy of attached files.** Reading the original again on each
   request breaks the cache when that file changes or disappears.
5. **Side requests reuse the parent's prefix.** A summary or compaction request
   keeps the same model, system prompt, tools, and messages, and adds its
   instruction as a last user message.
6. **Break it rarely, and once.** Compaction may rewrite history; make every
   other pending change at that same moment. If a limit forces old content out,
   drop a large block at once, not one item per request.
7. **Prove it.** Add a test that captures consecutive request bodies and checks
   that each begins with the previous one, and read the cached-token counters of
   a real second call. Zero cached tokens on a long repeated prefix is a bug.

A truly one-shot request has nothing to reuse and may skip an opt-in cache that
charges for writes. Any other exception is stated to the user with its cost.
Details: `references/_shared/context-management.md` and
`references/anthropic/prompt-caching.md`.

## Cross-provider rules

- Keep credentials out of source code and output. Treat model and tool
  output as data; validate it and apply the app's authorization where
  actions actually happen. See `references/agent-hooks/README.md` for
  tool-output boundaries and runtime hook patterns.
- Give requests, streams, jobs, and any tool loop explicit limits. Preserve
  partial results without claiming success, and retry only documented
  transient failures when the operation is safe to repeat. Record usage or
  costs only when the wire supplies them, cached tokens included.
- For context, orchestration, MCP, or hooks, read only the relevant guide:
  `references/_shared/context-management.md`,
  `references/_shared/usecase-patterns.md`, `references/_shared/mcp.md`, or
  `references/_shared/hooks.md`. For a UI rendering streamed Markdown read
  `references/_shared/streaming-markdown.md`; for provider smoke tests see
  `references/_shared/verification.md`.

## When docs drift

Model catalogs, option sets, and protocol support change. Check the current
provider docs or negotiated agent capabilities rather than inferring support
from names or examples. If a contract differs, retain the exact version,
source, date, and a focused fixture or probe; don't generalize one agent's
behavior to other implementations. `scripts/check_references.sh` checks
this skill's structure and links, not whether a live wire still behaves
as documented.
