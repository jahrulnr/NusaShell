# Service adapters

`infrastructure/service/` holds NusaShell's **outbound adapters**: the code that
translates domain ports into provider wire protocols, repository-backed storage, process
execution, and terminal-facing command mechanics. The ports themselves live in
`infrastructure/domain/service/` — `TextModelService`, `Tool`, `SlashCommand` —
and the domain never imports this tree. The boundary exists so that everything
provider- or OS-shaped accumulates at the edge: a malformed SSE frame, a
provider-specific replay field, or a symlink escape is the adapter's problem,
never the application's. Conversely, adapters own no business rules — route
selection, retries, tool permission, and compaction policy are decided in
domain and application code (see the [service ownership rules](https://github.com/jahrulnr/NusaShell/blob/master/infrastructure/service/AGENTS.md)
and [./architecture.md](./architecture.md)).

This document covers what each adapter does on the wire and on disk, verified
against the current tree. For the port contracts and the domain model they
normalize into, see [./domain-model.md](./domain-model.md).

## Plugins

Plugin support follows the same adapter direction. Domain value objects and
aggregates define package ids, sources, manifests, user configuration, and
marketplace entries. `infrastructure/repository/plugin` owns manifest and
marketplace-file reading, atomic cache copies, SQL rows, and hydration health.
`infrastructure/service/plugin` is the outbound fetcher: it materializes path
and git sources without owning install policy. `application/plugin` sequences
fetch → read → store → save, marketplace lifecycle, enable/config/uninstall,
and projects enabled plugins into two sibling ports: skill scan roots for the
skill repository and contributed MCP servers for `application/mcp`. Delivery
is thin: the CLI and `infrastructure/delivery/http/plugin` parse owner input
and render application projections; secrets stay in the secret store and never
enter plugin, marketplace, skill, or MCP-management responses.

## Wire styles

`enum.Style` (`infrastructure/domain/enum/style.go`) names four API paradigms:
`completion`, `responses`, `messages`, and `generatecontent`. A style is a
property of a `Provider` — the same model id can be spoken through different
paradigms depending on the provider — and `nusashell provider add --style` accepts
all four values (`infrastructure/delivery/cli/admin/provider.go`).

All four are wired in `cmd/nusashell/wire.go` for the local environment, which
builds its service map as

```go
services := map[enum.Style]dservice.TextModelService{
    enum.StyleCompletion:      textcompletion.New(textOpts),
    enum.StyleResponses:       textresponses.New(textOpts),
    enum.StyleMessages:        textmessages.New(textOpts),
    enum.StyleGenerateContent: textgeneratecontent.New(textOpts),
}
```

The map is registered together with the local workspace repository and tools
as one `EnvironmentDriver`. The conversation's stored environment chooses
the entire bundle for a turn; a future remote bundle must provide media-aware
adapters for its own workspace repository.

Every adapter shares the same skeleton: a stateless `Service` built once from
`coretext.Options` (`service/core/text/options.go`) that reads endpoint,
credentials, and stream preference off the `Provider` argument of each `Send`.
They differ in everything the wire demands — auth header, content shape,
streaming grammar, usage counters, and what must replay byte-exact:

| Style | Surface | Auth | Content shape | Stream grammar | Replay-critical artifacts |
|---|---|---|---|---|---|
| `completion` | `POST {endpoint}/chat/completions` | `Authorization: Bearer` | role messages + `tool_calls`/`tool` | unnamed `data:` chunks, `[DONE]` sentinel | `completion.reasoning_content` (DeepSeek-style) |
| `responses` | `POST {endpoint}/responses` | `Authorization: Bearer` | typed input/output items | named SSE events, `response.completed` terminal | `responses.output_items` template (encrypted reasoning, server items) |
| `messages` | `POST {endpoint}/messages` | `x-api-key` + `anthropic-version` | content blocks | named SSE events, `message_stop` terminal | `messages.content_blocks` template (thinking signatures) |
| `generatecontent` | `POST {endpoint}/models/{model}:generateContent` (`:streamGenerateContent?alt=sse`) | `x-goog-api-key` | role-alternated contents of typed parts | `data:` partial responses, EOF terminal — no sentinel | `generatecontent.parts` template + `generatecontent.call_id` per call |

The shared rules all four honor: tools reach the wire only when
`CallableByAgent()`; generation params are omitempty and unset means
"provider default"; adapter-namespaced escape keys (`<style>.<param>` on
`model.OptionalContent()`) flatten verbatim into the request body;
attachments degrade in place (placeholder text, never a failed request) and
local references resolve through `wire` and the injected `FileStore` beneath `FileRoot`; errors map to
the `apperror` status contract (413 → compact, 429 → fallback, 401/403 →
dead credential); and provider quirks — the `x-opencode-session` header on
`opencode.ai` endpoints, `HTTP-Referer`/`X-Title` attribution — live inside
each adapter's request leg where `enum.Provider` can grow more.

The reply contract is shared too (`coretext.EmptyAnswerError`,
`service/core/text/reply.go`): a settled commit must leave something
deliverable — a suppressed answer is a definitive 400, a bare 200 with
nothing is a transient 502; and a settled commit always carries a finish
verdict — adapters normalize a missing reason to their wire's stop word,
so `""` on a persisted turn reliably means "never finished".

### What a style does not change

A style chooses the text request path and nothing else. The provider's model
list, its image, video, speech, music, transcription, embedding, rerank, and
decisions surfaces, and the credential header they carry all key on
`Provider.APIFamily()` (`infrastructure/domain/aggregate/provider.go`) —
`openai`, `anthropic`, or `gemini` — never on `style`. Only `api.anthropic.com`
is the Anthropic family and a `generateContent` base is the Gemini one; an
OpenAI-compatible aggregator stays OpenAI-shaped whatever text wire its turns
take. The catalog adapter (`core/text/catalog`), the media client
(`core/media`), and every generation family (`core/image`, `core/video`,
`core/speech`, `core/music`, `core/transcription`, `core/embedding`, `core/rerank`,
`core/decision`, `core/mediaoption`) read the family. The evidence that made
the split necessary: OpenRouter's `GET /models` switches to an
Anthropic-compatible view — `anthropic/openai/gpt-…` ids its own
`/chat/completions` rejects — the moment the request carries
`anthropic-version`, so asking for the catalog in a `messages` style's wire
replaced every stored model id with one the provider cannot serve.

### The catalog adapter — `core/text/catalog`

`catalog` is the tolerant reader behind model import. `modelLists` names
the lists each known host keeps its models in: OpenRouter's `models` with
`output_modalities=all`; NanoGPT's six, in order — `models`,
`images/models` (kind image), `embedding-models`, `rerank-models`,
`audio-models` filtered to `audio_tts` entries that take text alone, and a
transcription-filtered `models`; Venice's and PPQ's `models?type=all`,
each keeping only the kinds an adapter here can run. A host outside the
table — a lookalike hostname included — is asked for `/models` and
nothing else, and an error in any of a host's lists fails the whole
import, because a partial list would prune the models it missed.

Every optional field of an entry decodes through an `optional` wrapper,
so one field in a shape this reader does not know reads as undeclared
instead of failing the list; `alias_target` takes `{"slug": …}` or a
bare string. Entries that are not objects, or that carry no usable id,
are skipped; a body without a `data` array still fails.

The rate card is read by field name, never by host, from three spellings
in precedence order: the flat `pricing` map, models.dev's `cost` block
(OpenCode zen/go), then Venice's `model_spec.pricing`. In the flat map,
`prompt`/`input`, `completion`/`output`, `input_cache_read`, and
`input_cache_write` are per-token USD unless the card's `unit` says
`per_million_tokens`; the `*_per_1M_tokens` names (PPQ) and
`per_million_tokens` are already per-1M, the camelCase `*Per1kTokens`
names (NanoGPT) are per-1K, and Venice's `{usd, diem}` pairs read the
same way — its `generation` leg is the per-request price. models.dev's
`cost` prices USD per 1M under `text.input`/`text.output` with cache
read/write inside input; cache write as an object of lifetimes takes its
lowest value, a leg or text sub-price carrying a `unit` is a charge
rather than a token rate, and overrides and multipliers are tier rates.
A per-token rate above USD 1,000 per 1M cannot be per token — Chutes
sends per-1M numbers under token names — a negative rate or a non-USD
`currency` makes the card unknown, and `type`, `unit`, `note`, and
`discount` describe the card without blocking a free verdict. Every
other field with a positive number is an other charge; a field that
cannot be read at all blocks a free verdict, and tier, override, or
multiplier rates count only when every base token rate is zero — an
all-zero card that cannot prove it stays undeclared rather than free.
An all-zero card also drops when it cannot price the surface the model
is billed on: endpoints that are all non-chat media wires (OpenRouter's
placeholder zeros), a `per_token` card on a decision model, and a model
outputting image, video, or audio — or a per-item media kind — whose
card states no zero outside the token slots, where the zeros only say
"not billed by tokens" (PPQ's Lyria models bill per request upstream).
A stated $0 on a non-token leg — Vercel's `request:"0"`, a per-second
transcription cost — vouches for the media wire and keeps the verdict;
zeros inside other token-unit fields do not count either way. A dropped
card leaves `pricing` absent, and the `:free`/`-free` id suffix carries
the verdict instead.

A model's kind is read in evidence order: the entry's stated type word
(`type`, including provider dialects such as `openai/image-generations`
or Vercel's `reranking`/`evaluation`), its declared output modalities,
the endpoints it states (`endpoints` and `supported_endpoints` — a chat
leg first, since it makes the model a chat model outright), the
capability flags a host declares (Mistral's `completion_chat`,
`audio_speech`, `audio_transcription`, `embedding` — `completion_chat`
alone makes it a chat model), its `metadata.tags` (`image-gen`, `embed`,
`tts`, a `chat` tag likewise making it chat), and only then the id
guess, whose word list grows only for hosts that state nothing. Venice
names its models in `model_spec.name` with `model_spec.maxCompletionTokens`
as the output limit. An entry that declares no input modalities gets
them from the same flags — Mistral's `vision`/`audio`, Kimi's
`supports_image_in`/`supports_video_in` — and `max_context_length`
fills the context window when no other source does.

The sections below cover `completion` in depth; the other three follow the
same structure, so only their wire-specific mechanics are described after.

## The completion adapter — `core/text/completion`

`textcompletion` is the OpenAI-shaped `/chat/completions` adapter. It is the
widest wire in the ecosystem — OpenAI, OpenRouter, DeepSeek, Groq, xAI,
Mistral, and the compatible long tail all speak it — so one adapter covers
every completion-style provider. `Service` is a stateless translator: endpoint,
API key, and stream preference are read off the `Provider` argument of every
`Send`, so a re-loaded provider (rotated key, moved endpoint) takes effect
immediately and one instance serves all providers (`completion.go`).

### Request leg

`Send` is one POST to `strings.TrimRight(gw.Endpoint(), "/") + "/chat/completions"`.
`encodeRequest` (`encode.go`) maps domain state onto `RequestBody` (`dto.go`):

- The system prompt and every message on the conversation are re-encoded each
  call; the adapter keeps no session state.
- Only tools whose schema is `CallableByAgent()` reach the wire — system-only
  or disabled tools are filtered before marshal.
- Generation parameters are `*T` fields with `omitempty` throughout: unset
  means "provider default," and a zero is never sent. `enum.Effort` maps to
  `reasoning_effort` only when `IsUnset()` is false. A model's
  `reasoningSummary` rides as `reasoning: {"summary": …}` to OpenRouter
  only, beside `reasoning_effort`, and never with effort `none`: OpenAI's
  own chat completions has no summary field. `max_tokens` is emitted
  as `max_completion_tokens`; `top_k` is an OpenRouter extension that the
  compatible wire tolerates.
- `prompt_cache_key` is the conversation id on every chat-completions
  request. It is not gated by the TTL capability, and it is not the TTL.
- `prompt_cache_options` is the object `{ "ttl": "<token>" }`. It is sent
  only when the model's catalog declares `capabilities.prompt_cache.ttl`
  and `conversation.prompt_cache_ttl` is a token that declaration lists.
  The only tokens a request may carry are `5m` and `1h` — the vocabulary
  a chat-completions provider answered with when it rejected `30m` (`422`,
  `Input should be '5m' or '1h'`). A missing declaration, an empty
  setting, or a configured token the declaration does not list means the
  object is absent: never an empty object, never `30m`. The provider
  name, the endpoint host, and the model id are not a declaration.
  No catalog importer fills `capabilities.prompt_cache.ttl` yet. Until
  one does, the declaration is manual: `promptCacheTtl` on the provider
  model is `""` (automatic), `5m`, `30m`, `1h`, `12h`, or `24h` — how
  long the provider keeps the cache. A declared token outside the
  requestable pair still times idle compaction; it is simply never sent.
  This object is not `prompt_cache_retention`, and it is not messages
  `cache_control`. `stream_options.include_usage` always rides with
  `stream: true` because providers omit the final usage chunk otherwise.
- The cache lifetime idle compaction times its fold against
  (`entity.Model.PromptCacheLifetime`) resolves in order: the ttl the
  request actually carried, which the adapter that built the body reports
  on `entity.TextReply.CacheTTL` ("" when the body named none — a
  completion call reads it off `prompt_cache_options`, a messages call off
  its `cache_control`, where a `ttl` outside the requestable pair or no
  `ttl` at all is the wire's own `5m`); the model's declared
  `promptCacheTtl`, unless the provider refused the option this turn; the
  lifetime the provider publishes for the host and model (`30m` for
  GPT-5.5 and later on OpenAI, ChatGPT, and OpenRouter; `1h` on DeepSeek's
  own API); `5m`. A retry that left the option out reports "". It counts
  from the call's start. See
  [Idle compaction](api/contract.md#idle-compaction).
- A `422` that names the TTL does not end the turn. It names the TTL when
  that request included `prompt_cache_options` and the upstream detail
  contains `prompt_cache_options`, or `ttl`, or both `5m` and `1h`. The
  same POST is sent once more with the object omitted and every other
  field unchanged, and only when that call committed no output. The
  rejection is logged and is not the turn's outcome when the retry
  succeeds. The option then stays off for later calls in that turn; the
  config key is not rewritten, so the next turn may send it again. Any
  other `422`, a `422` after committed output, or a failed retry ends
  the turn as an upstream invalid request. There is no second retry.
- Adapter-namespaced escape hatch: any `model.OptionalContent()` key of the
  form `completion.<param>` lands verbatim as a top-level request field —
  `RequestBody.Extra` is flattened into the body by a custom `MarshalJSON`.
  This is how a provider-specific knob (a vendor beta flag) reaches the
  wire without a domain field. `prompt_cache_options.ttl` does not use
  this hatch.

Headers: `Authorization: Bearer <gw.ApiKey()>`, `Content-Type: application/json`,
plus optional `HTTP-Referer`/`X-Title` (OpenRouter attribution, fed from
`Options.Referer`/`Options.Title`). Every adapter also sends `wire.UserAgent()`:
`NusaShell/<version> (+https://github.com/jahrulnr/NusaShell)`. Two provider
quirks are baked in: on an `opencode.ai` endpoint the adapter sets
`x-opencode-session` to the conversation ID, and on the ChatGPT-plan backend
(`chatgpt.com`) the Responses adapter sets `session-id`, `thread-id`, and
`x-client-request-id` to it. That backend picks the machine holding the prompt
cache from `session-id`; `prompt_cache_key` in the body is not enough. There
the system prompt also travels as the first `input` item, role `developer`, and
`instructions` holds one fixed line: `gpt-6.2-sol` never read `instructions`
from the cache, so each step paid for the whole prompt again. Quirks
like these live here precisely so the rest of the system never sees them.

### Messages, tools, and media on the wire

`encodeMessage` emits one wire message per domain message, or an assistant
message followed by `tool`-role messages when it carries executed calls.
Three details matter:

- **Origin vs delegated calls.** Calls of `enum.TooltypeOrigin` are
  model-originated and encode as real `tool_calls` plus `tool`-role
  results. `enum.TooltypeDelegated` calls — work an external ACP agent
  ran inside its own turn — never claim a model call slot. Harness
  context never rides a call at all: standing sections live in the
  system prompt and per-step records are user-role `harness` lines
  wrapped in `<system-reminder>`, encoded as plain user text.
- **Tool output attachments ride a synthetic user message.** The
  chat-completions `tool` role is text-only, so media a call produced is sent
  as an openclaw-style follow-up user message labeling the call it came from.
  Those follow-ups land *after* the entire tool block — strict providers
  require an uninterrupted run of tool messages behind `tool_calls`, so a
  media-bearing call must not interleave.
- **Per-attachment degrade at send time.** Each attachment is checked against
  the bound model's `AcceptsInput` modality list; a modality the model can't
  consume degrades to a text placeholder ("(image attachment omitted: model
  does not accept it)"), as does an unresolvable reference. Because the check
  happens per request, swapping the bound model between turns just works.
  An interrupted call with no recorded output is rendered as an
  `<untrusted_tool>` stub so strict providers still see a result for every
  `tool_call_id`.

`encodeAttachment` maps a stored reference to the part shape for its modality:
`image_url` for images, `video_url` for video (an OpenRouter extension),
`input_audio` for audio — which must arrive as base64 because URL audio is
rejected upstream — and prompt text for everything else, because this wire
has no portable document part: a readable file is inlined whole in an
`<attachment>` block, and anything else leaves one naming line, both from
`wire.AttachmentText` — the text-or-binary call is the payload's, via
`media.IsTextPayload`, never the name's. URI materialization is delegated
to `service/wire` (below).

### Response leg and finish reasons

`decodeMessage` (`decode.go`) normalizes wire content — a bare string or a
parts array — into a domain `Message`, converts `tool_calls` into
`TooltypeOrigin` calls (empty `arguments` become `{}`, which upstreams
legitimately emit), and parses `finish_reason` into `enum.FinishReason`
(`stop`, `tool_calls`, `length`, `content_filter`, `interrupted`; `enum/finishreason.go`).
Unknown finish values are preserved verbatim rather than rejected. A
provider-specific artifact like DeepSeek's `reasoning_content` is stored under
the adapter-namespaced key `completion.reasoning_content` in
`optionalContent`, and re-emitted on the next request — domain never
interprets it. `decodeUsage` routes through `NewUsageFromTotal` because
`prompt_tokens` on this surface is an *inclusive* total with cached tokens as
a subset. The cache write is read from `cache_write_tokens` or
`cache_creation_input_tokens`, inside `prompt_tokens_details` (OpenRouter,
Venice, Alibaba) or beside it (LiteLLM, NanoGPT); a provider that repeats it
under several spellings is counted once.

### Streaming

`streamResponse` (`stream.go`) consumes the SSE body through `wire.ScanSSE`.
The discipline is deliberate: deltas accumulate, `tool_calls` fragments merge
by index (`mergeCallDelta`, bounded by `maxCallIndex = 1024` since the index is
provider-controlled and hostile values must not size the slice), and the
assistant message is committed to the conversation exactly once — on a
terminal `finish_reason` or the `[DONE]` sentinel. EOF with no terminal marker
is a 502 "upstream stream truncated", not a commit. Garbage lines that fail to
unmarshal are dropped rather than fatal, while a mid-stream `{"error": …}`
envelope is remapped through `statusHint` (429 / 401 / 413 heuristics from the
error code and type, defaulting to 502) so application routing sees the same
contract as the non-stream path. In non-stream mode `unaryResponse` emits a
synthetic delta + finished pair so callers consume both modes identically.

Both modes emit the same `event.TurnEvent` kinds (`domain/event/turn.go`):
`Delta`, `Reasoning`, `ToolCall`, `Finished` (finish reason + usage), `Error`.
A nil handler is fine; a slow one applies backpressure on the read loop.

### Options and transport

`Options` (`service/core/text/options.go`, shared by all four text adapters)
is the whole configuration surface:

| Option | Effect |
|---|---|
| `Client` | Inject a custom `*http.Client`; otherwise the adapter builds a shared transport with bounded connection, TLS, and response-header phases. A custom client owns those transport settings |
| `ConnectTimeout` | Deadline for DNS/TCP connection establishment and the TLS handshake on the built-in transport (default 15s) |
| `HeaderTimeout` | Response-header deadline on the built-in transport, after the request is written (default 2m via `config.ServiceConfig.Normalize`) |
| `IdleTimeout` | Per-progress deadline on SSE and unary response bodies (default 90s); expiry is a 502 `stream_idle_timeout` or `body_idle_timeout` |
| `Referer` / `Title` | Sent as `HTTP-Referer` / `X-Title` attribution headers |
| `FileRoot` | Root for local `file://` attachment resolution; empty disables local refs |
| `Logger` | `drepo.Logger` sink for `provider.request` / `provider.response` / `provider.error` / `provider.stream` entries; logging failures never break a send |

`cmd/nusashell/wire.go` feeds `cfg.Service.ConnectTimeout`/`HeaderTimeout`/`IdleTimeout`, `cfg.App.Name` as
`Title`, `cfg.App.Source` as `Referer`, the delivery's workspace root as `FileRoot`
(`serve`'s owner home), and the
redacted repository logger. Response bodies are read under a 32 MiB cap
(`readAll` in `stream.go`).

The built-in transport has no total request timeout: a generation may run
for as long as the stream continues to make progress. DNS/TCP dialing and TLS
handshake each have the configured connection bound; waiting for response
headers uses `HeaderTimeout`; once headers arrive, streaming and unary body
reads use the per-progress `IdleTimeout`. Connect, DNS, TLS, response-header,
body-idle, and stream-idle failures retain distinct telemetry kinds. Caller
cancellation and server shutdown retain their cancellation cause. The turn
loop probes host connectivity after a provider-unreachable failure and waits
for connectivity to return before retrying, up to its existing offline cap.

### Error mapping

The port contract is `apperror` with a status the application routes on
(`domain/service/text.go`): **413** means context overflow → compact rather
than fall back; **429** means rate-limited → try another provider; **401/403**
means a dead credential. The adapter's obligations:

- Non-200 responses go through `wire.StatusError`, which remaps a 400 whose
  code or message mentions `context_length` into 413 and otherwise applies
  `apperror.FromStatus`. The upstream message is surfaced (it describes
  request problems and is frontend-safe); the raw body stays in `Cause`.
- Transport failures are 502 "upstream unreachable"; caller cancellation or
  deadline is 408. Unreadable or malformed bodies, empty `choices`, truncated
  streams, and idle streams are all 502s.
- Every failure path logs what it can to `Logger` before returning.

## The messages adapter — `core/text/messages`

`textmessages` is the Anthropic-shaped `/messages` adapter. Auth is
`x-api-key` plus the required `anthropic-version` header; `max_tokens` is
wire-required so the adapter fills a floor (16384) when the model leaves it
unset.

The wire is content-block shaped end to end. A stored assistant turn replays
through an ordered **block template** kept in `optionalContent` under
`messages.content_blocks`: `{"type":"text"}` and `{"type":"tool_use"}`
entries are bare placeholders refilled from domain state, while `thinking`,
`redacted_thinking`, and server blocks are stored as raw JSON and re-emitted
byte-exact — Anthropic thinking signatures are bound to the prompt prefix,
so those blocks must never be reserialized through a narrower struct. The
decoder is why the DTO's `Content` is `[]json.RawMessage`.

Prompt caching is opt-in on this wire, so every turn, compaction, and
keep-alive request carries the top-level `cache_control`
(`{"type":"ephemeral"}`), the automatic breakpoint that moves with the
conversation. Its `ttl` is `conversation.prompt_cache_ttl` when the model
declares that token, else the model's shortest declared one when it is `5m` or
`1h`, else absent, which is the wire's own `5m`. A one-shot title, guard, or
utility call leaves it out: nothing reads that cache later. The owner's
`messages.cache_control` option replaces it. A host that refuses the field
with a `400` or `422` naming `cache_control` gets the request once more
without it, and the rest of the turn leaves it out.

`messages.anthropic_beta` is the one adapter key that is not a body escape
hatch: a JSON string array, JSON string, or comma/whitespace separated list
is flattened into the comma-separated `anthropic-beta` header and skipped
from `RequestBody.Extra`. This is how interleaved-thinking and context-
management betas reach the wire — putting them in the request body would be
ignored by Anthropic.

Unlike open-source reasoning models, claude emits thinking blocks only when
asked, and the opt-in shape depends on the generation parsed out of the
`claude-*` id: ids older than 3.7 (2.x, 3.0/3.5) reject the field entirely
and get nothing; 3.7 through 4.5 take `{"type":"enabled","budget_tokens":n}`
with the budget mapped from the configured effort (skipped when effort is
unset, or when the budget would not fit under `max_tokens`); 4.6 and newer
take `{"type":"adaptive","display":"summarized"}` so the summary actually
reaches the user. `effort: none` sends nothing — there is no safe disabled
wire across generations. A `messages.thinking` optionalContent entry
suppresses the default entirely, keeping the verbatim escape hatch.

Tool results ride `tool_result` blocks inside the next user turn (the wire
has no tool role); a call's output attachments nest inside its own
`tool_result` block natively. Attachment text rides as `text` blocks —
`wire.AttachmentText` over the payload (`media.IsTextPayload`), the same
rule the other wires use — and only a PDF rides as a binary `document`:
this wire documents PDF and plain text for that block, so any other
document format is named with its local copy instead of failing the whole
request, and an interrupted call yields an
`<untrusted_tool>`-wrapped `(interrupted — no result was recorded)` marker so strict validation still
sees a result per `tool_use`. Streaming is named SSE: blocks accumulate by
`content_block_*` index, `message_delta` carries the terminal `stop_reason`
and cumulative usage, and `message_stop` is the only commit point. Usage is
*disjoint* — `input_tokens` is already the uncached count — so decode goes
through `NewUsage`, not `NewUsageFromTotal`. Anthropic reports context
overflow as a 400 whose message says "prompt is too long"; the adapter
remaps that to the routing 413 itself.

## The responses adapter — `core/text/responses`

`textresponses` is the OpenAI `/responses` adapter. The wire speaks in typed
output/input items rather than role messages: `message`, `function_call`,
`function_call_output`, `reasoning`, plus server-tool items like
`web_search_call`.

Two deliberate stances define the request leg:

- **Stateless by construction.** `prompt_cache_key` is the conversation id,
  the same pin as chat-completions. This adapter does not send
  `prompt_cache_options`. `store: false` is sent always and the full
  item list goes every turn — the repository is the record, and edits would
  break `previous_response_id` chains anyway. `include:
  reasoning.encrypted_content` opts into replayable reasoning so stateless
  turns keep their chain of thought; a stored reasoning item *without* a
  non-empty string blob is dropped at encode (documented ZDR behavior — the
  provider would reject it, and `null` is not a blob). `responses.include`
  is additive: configured values merge with the adapter default instead of
  replacing it.
- **Template replay like messages, one level up.** The turn template sits in
  `optionalContent` under `responses.output_items` — `{"type":"message"}` and
  `{"type":"function_call"}` placeholders refill from domain state, reasoning
  and server items replay verbatim. `responses.id` stores the response id
  for support/debugging.

`function_call` ↔ `function_call_output` pair on `call_id`; a call's
output attachments nest inside its own `function_call_output`, under the
same attachment rules as a message. `usage` is
*inclusive* (`input_tokens` contains `cached_tokens` and
`input_tokens_details.cache_write_tokens`) → `NewUsageFromTotal`.
Streaming is named SSE: text/reasoning deltas stream live,
`response.completed` carries the full response and is the commit point (the
loop closes on it rather than waiting for server EOF), with accumulated
`output_item.done` items as a fallback. `status: "incomplete"` +
`max_output_tokens` maps to finish reason `length`. Effort maps to
`reasoning.effort` exactly as chosen, `xhigh` and `max` included — which
levels a model takes is the model's own rule, and an unsupported one comes
back as the provider's `400` — and asks for `reasoning.summary: "auto"` as
well so the reasoning actually
surfaces to the user rather than running silently.

**Attachments cost no upload unless they have to.** An `input_file` part on
this wire is an upload, and a provider or model without file-part support
rejects the entire request (`400`) for it; because a message's attachments
are re-encoded from history on every turn, one such file would lock the
room until its model binding changed. A file whose bytes are text —
`media.IsTextPayload`, the same byte sniffer the media tools use: a type
it calls `text/*`, valid UTF-8, no NUL byte — therefore rides as an
`input_text` part carrying the same `<attachment name="…" media="…">` block
the completion wire sends, whole up to 256 KiB and above that named rather
than cut, preceded by the local copy's path the model may hand to its
tools. Nothing here consults the extension: a file named `.md` that holds a
zip container is a document, and a source file whose suffix the host could
not name is text. An image stays `input_image`; a binary file (pdf, docx)
stays `input_file` behind the modality the model declares, and falls back
to a `wire.Omitted` line when the model declares it takes no files. A
tool-output attachment follows the same rules inside its own
`function_call_output`.

## The generatecontent adapter — `core/text/generatecontent`

`textgeneratecontent` is the Gemini `generateContent` adapter. Auth is
`x-goog-api-key` (Bearer often fails on this host); the model id lives in
the URL path, so prefixed ids (`google/gemini-3.6-flash`, `models/x`)
normalize to the bare id. `maxOutputTokens` is always sent — the wire's
internal default is low enough to truncate agent turns early.

The wire is role-alternated `contents` of typed parts (`user`/`model` only —
`systemInstruction` is top-level). Its quirks, all handled at encode:

- **Same-role merge.** Adjacent same-role contents are invalid on the wire,
  so encoding folds neighbors together — this is what lets parallel
  `functionResponse` parts legally share one user turn, and what merges a
  following user message into the results turn.
- **Schema subset.** Gemini `Schema` is a subset of JSON Schema;
  `sanitizeSchema` whitelists keywords (`type`, `properties`, `items`,
  `anyOf`, `enum`, bounds…), drops `$schema`/`$ref`/`additionalProperties`,
  stringifies non-string enums, and prunes `required` entries that name no
  property — unsanitized declarations get a 400.
- **Call ids by marker.** `functionCall` parts may carry a provider `id`;
  when present it's stored on the call's `optionalContent` as
  `generatecontent.call_id` and echoed back as `functionResponse.id` for
  correlation. Without one, correlation falls back to name-matching.
- **Thought signatures.** `thoughtSignature` fields on model parts must
  replay byte-exact (function-call turns 400 without them). The template —
  `generatecontent.parts` — stores signed and thought parts verbatim with
  `{"refill":"text"}`/`{"refill":"functionCall"}` placeholders; a verbatim
  signed call still consumes its domain call slot so refills stay aligned.
- **Only model-origin calls become `functionCall`.** A call the model did
  not make carries no provider signature — an unsigned replayed
  `functionCall` is a guaranteed 400 on this wire, so harness reminders
  encode as user-role text and calls on non-assistant carriers never
  fabricate a call part; output is never dropped.
- **Family-aware thinking.** `generationConfig.thinkingConfig` maps effort
  by model family: `gemini-3` ids take `thinkingLevel` (clamped to `high`),
  `gemini-2.5` takes `includeThoughts` alone (invented budgets get
  rejected), `gemma` omits the config entirely, and unknown families get
  `includeThoughts` only.

Images, audio, video, and PDF ride as `inlineData` base64 for local/inline
references or `fileData` for remote URLs; text rides as a `text` part
(`wire.AttachmentText` over `media.IsTextPayload`, the same rule the other
wires use), and a document format this wire does not accept is named with
its local copy rather than sent — an unsupported MIME type is a 400 for the
whole request. Streaming
emits partial `GenerateContentResponse` payloads per `data:` line with **no
terminal sentinel** — EOF is the commit point, so a stream that died before
its first chunk reports truncated while a normal close commits whatever
accumulated. Consecutive same-kind text parts merge (a `thoughtSignature`
on the last fragment binds the merged whole). `usageMetadata` is inclusive
and `thoughtsTokenCount` folds into output tokens.

`wire` holds the mechanics that don't change per adapter family; wire-shaped
part assembly stays inside each adapter.

- `sse.go`: `ScanSSE`/`SplitSSE` cut a stream into event blocks on the earliest
  blank-line boundary (`\r\n\r\n` or `\n\n`, mixed-delimiter safe), with an
  8 MiB scanner buffer for fat chunks. `SSEData` joins a block's `data:` lines,
  skipping keepalive comments; `SSENamed` additionally extracts the `event:`
  name for families whose dispatch keys off it (messages, responses).
- `media.go`: attachment resolution. `MaxAttachmentBytes` caps payloads by
  modality (10 MiB image, 50 MiB audio, 100 MiB video, 20 MiB otherwise).
  `ResolveURI` turns a stored reference into a sendable URL: `data:` passes
  through (size-checked, pin-verified when pinned), `file://` is reopened
  beneath `MediaRoot.Dir` via the injected `repository.Workspace` plus a
  `filepath.Rel` confinement check and
  base64-inlined, and `http(s)://` passes through unfetched — adapters do not
  fetch arbitrary URLs. A `sha256` pin is enforced on resolved bytes and is
  rejected outright on remote references. A local image over 512 KiB is sent
  smaller (`image.go`): PNG and JPEG are scaled to at most 2048 px on the long
  side and re-encoded as JPEG when opaque, since models downscale anyway and a
  conversation that loads many screenshots would otherwise upload tens of
  megabytes on every step. The result is a pure function of the file's bytes
  (finished payloads are cached by digest), so a message encodes identically
  on every request and a provider's prompt cache, which matches on the prefix,
  is not broken; the pin is still checked against the file on disk.
  `ResolveBase64` additionally splits a `data:` URI into payload + the
  payload's own media type (which differs from the attachment's after the
  above; `FormatName` maps `audio/mpeg` → `mp3`) for wires like `input_audio`
  or a base64 `media_type`. The local workspace repository's `OpenRegular`
  uses `O_NONBLOCK` and rejects non-regular files, so FIFOs and device nodes
  cannot stall or confuse readers.
- `error.go`: `StatusError`, the shared status→`apperror` convention above,
  and `UpstreamError` for keeping raw bodies in `Cause`.

## The agent adapter — `service/agent` (ACP)

A room bound to an external agent does not go through a provider wire at all:
`runtime.go` starts the agent as a child process, speaks ACP over its stdio, and
mirrors the agent's session catalog into the room. Two writes keep that mirror
correct, and they deliberately disagree about what a payload means.

**A notification is the offered list — replace.** `config_option_update` carries
every option the agent now offers. The handler (`runtime.go`, the
`config_option_update` case) stores the list as given: an option the update does
not name is gone, even one the room had picked, because keeping it would leave a
ghost the next `session/set_config_option` fails on. An empty list is not a
truncated one — the handler ignores a notification that carries no options
rather than wiping the catalog.

**A response is a patch or the offered list.** `session/set_config_option` sometimes answers with only what the write changed, often one entry and often without the fields that define it. `absorbConfigResponse` (`models.go`) therefore merges per id: an option the response names replaces its stored entry, an id it does not name keeps what the session knew, and an entry carrying none of `name`, `type`, `options`, or `currentValue` says nothing and is ignored — a bare id must not erase a definition.

When the same response carries defining fields for two or more options, it is the offered list. Cursor answers a model change that way and sends no `config_option_update`. `foldConfigResponse` then stores the response as given: an option the response does not name is gone. A one-option echo still merges.

A model-specific agent-options read (`GET /api/agents/{id}/options?modelId=`) applies that model on a throwaway session and does not write the catalog.

**Order decides, not arrival.** Every frame the client reads takes one `wireSeq`
from a single counter (`acp/process.go`), and the `session/new` response stamps
the positions of the state it carries. Both sides then apply only a payload
newer than the newest they hold: `if seq > s.configSeq` for the list, `if seq >
s.modesSeq` for the modes. A notification dispatched before a response but run
after it loses — which is the point, since the response is the newer wire
position even when it was queued first.

**Modes follow the same rule.** `current_mode_update` replaces the current mode
id under the same `modesSeq` guard, and a legacy `session/set_mode` response
(used when the agent reports modes but no config option carries their id) only
lands when its wire position is newer. `s.modes == nil` means the agent
reported no modes at all; the update is dropped there, because there is no
catalog to keep correct.

The two shapes are the rule, not an implementation detail. Treating a one-option
response as the offered list deletes options the write never mentioned; treating
a notification, or a response that defines two or more options, as a patch
leaves options the agent has already removed, so the picker keeps offering a
ghost and the next pick on it fails. Anything that mirrors an agent catalog — a
new ACP method, a second agent runtime — copies these shapes rather than
inventing its own.

**Model selection uses the same short ids.** `selectModel` accepts only an id
from the session's model config option; the stored catalog and the picker must
offer those ids. A bracket model id is either a split (a key the agent
declares as an option is sent as that option) or a group member (an
undeclared key; the advertised id is sent verbatim). Read `members` on
the catalog row, not the id string — see
[Agent model ids](./api/contract.md#agent-model-ids).

**One relay message, one agent-facing text.** A prompt that another thread
relayed reaches the agent with the same text whether it is folded mid-turn
(`Steer` / mid-turn prompt) or sent as a follow-up prompt after the turn
yields. That text is `valueobject.Relay.Head` plus the stored body, assembled
at request build from the committed provenance record
(`Message.ModelText`) — never parsed out of the message body, and never a
third path that omits the head on one timing and adds it on the other. The
ACP content blocks can carry that full string on both paths; there is no
protocol reason for mid-turn to strip the head. If a future transport truly
could not send a head mid-turn, both timings would omit it — two shapes for
the same record are wrong. The same rule covers every line that is not the
owner's: a system event, a fusion lead's handoff, and an automation's or the
project board's prompt (`valueobject.Dispatch`).

**A follow-up prompt keeps every sender apart.** When an agent that cannot take
input mid-turn finishes, the waiting input goes out as one ACP prompt.
`AgentPrompt.Inputs` holds each input as its own message, in history order, and
the runtime renders each one's content blocks with its own head. Only the
owner's plain inputs are joined into one line. Lines with a sender record and
the owner's plain input never share a prompt, so the owner's words cannot read
as another sender's.

**Room stores are session folders, not workspace state.** An owner ACP turn adds the conversation's own room store — the directory holding `active.jsonl`, `tool-output/`, and [`history/`](./persistence.md#the-history-folder) — to the session's folders without adding it to the room's Workspace binding. Agents that advertise `sessionCapabilities.additionalDirectories` receive it in `additionalDirectories` on `session/new`, `session/load`, and `session/resume`; agents that do not are told the same annotated path in the session instructions, and NusaShell's native fs/terminal roots still include it. The room store is never a public project folder. Contact-scoped and AlwaysAsk turns are isolated fresh sessions instead: room-store entries are dropped before session selection, the history folder is neither written nor named, the owner session handle is neither resumed nor overwritten, and the temporary session is released after the prompt. An ACP fusion lead's first session also attaches the room stores of its prepared sidekick and, when the fusion has one, its critic, so it can inspect their journals and tool output from the first handoff.

When an agent reports that it compacted its own context (`compaction_update` with status `completed`), NusaShell sends the owner profile, the room persona, the project instructions, the contact brief, and, for an agent that takes instructions by preamble, the session instructions again. The re-send lands on the next message that is not a slash command, because a slash command carries no standing context. `failed` and `cancelled` compactions change nothing. NusaShell advertises `session.compaction` in its `initialize` request, so agents report compaction through this signal.

**A cut turn is named by who cut it.** Stopping an agent's turn sends `session/cancel`, and some agents settle the running call with their own guess: Claude Code writes that the user rejected it and that the model must stop and wait. A call that fails after the cancel therefore ends with NusaShell's own status line (`dservice.StopLine`, the one the process tools use) instead of that text. The agent's session keeps its version, so the next prompt that is not a slash command carries an "Interruption note from NusaShell" block (`TurnInterruption.AgentNote`) when the cut was not the owner's Stop. It is sent once, appended with the prompt's other context. A tool text block that is one whole code fence is stored without the fence.

## `service/core` — capability map

`core` is laid out by capability rather than by provider. Implemented today:

| Directory | Status |
|---|---|
| `core/text/completion` | **Implemented** — the adapter above |
| `core/text/messages`, `core/text/responses`, `core/text/generatecontent` | **Implemented** — Anthropic Messages, OpenAI Responses, and Gemini generateContent surfaces; all four styles are wired in `cmd/nusashell/wire.go` |
| `core/image` | **Implemented** — `ImageModelService`: OpenRouter `/images` (with `input_references` for edits), OpenAI-shaped `/images/generations` and multipart `/images/edits` (Muse Image on `api.meta.ai` maps an aspect ratio to a pixel `size` of the same shape and never sends `aspect_ratio`), Venice `image/generate` (`variants`; `width` and `height`, or `resolution` and `aspect_ratio`; references are refused, because Venice edits with separate models), NanoGPT `/images` (JSON, `resolution` for a size tier or pixel size, `input_references` for edits), Z.ai `images/generations` (model, prompt, and a pixel `size` only — an aspect ratio picks the nearest recommended size; count, references, and tiers are refused), MiniMax `images/generations`/`images/edits` (a pixel `size` excludes `aspect_ratio`/`area`, a k-tier rides `area`, `aspect_ratio` fills in otherwise), Gemini `generateContent` with image output |
| `core/speech` | **Implemented** — `SpeechModelService`: `/audio/speech` (mp3 asked; PCM answers wrapped as WAV), Mistral's variant of it (`voice_id`, JSON `audio_data` answer, no delivery or speed setting), Gemini `generateContent` audio output (L16 → WAV) |
| `core/music` | **Implemented** — `MusicModelService`: Gemini `generateContent` with the audio response modality, and OpenAI-shaped chat completions with `modalities: ["audio","text"]` streamed and decoded through `coreaudio.DecodeChunks`; other families are refused |
| `core/transcription` | **Implemented** — `TranscriptionModelService`: multipart `/audio/transcriptions`, Gemini `generateContent` reading audio |
| `core/video` | **Implemented** — `VideoModelService`: submit → poll → fetch. OpenRouter-shaped JSON `/videos` (`frame_images`, `input_references`), xAI's `videos/generations` (keyed off its host), and Gemini Omni over the Interactions API with the file polled through the Files API |
| `core/media` | Shared HTTP mechanics for the families above: credential header per wire style, capped idle-guarded reads, the status→`apperror` convention, downloads that send the key only to the provider's own host |
| `core/embedding` | **Implemented** — `EmbeddingModelService`: `/embeddings` (float vectors, batches of 96, `input_type` search_query/search_document on OpenRouter only), Gemini `batchEmbedContents` (`RETRIEVAL_QUERY` / `RETRIEVAL_DOCUMENT`). Memory search is its consumer |
| `core/rerank` | **Implemented** — `RerankModelService`: POST `rerank` on the provider endpoint, OpenRouter shape (`model`, `query`, `documents`, and `top_n` = every document). The answer must score each document once, by `index`, with a finite `relevance_score`; anything else is `502`. Completion and responses surfaces only: messages and generateContent are refused before any request. It runs only when the rerank role and `memory.rerank` are both set; memory recall is its consumer |
| `core/audio` | Shared chunked-audio decoder (`DecodeChunks`) the completion and music adapters read streamed `delta.audio.data` parts through |
| `core/decision` | **Implemented** — `DecisionModelService`: OpenRouter's Decisions API (`/api/alpha/decisions`), other hosts `{endpoint}/systemone`; the contact guard is its consumer |

Modality *input* (images, audio, video, files attached to a conversation) is
not a separate service: it rides the completion wire as content parts. The
generation families are separate ports (`domain/service/media.go`), one
adapter each; the surface follows `Model.WireStyle`, and host-specific
dialects key off `enum.ProviderHost`. `application/media` picks the model
from the media roles in Settings → Models (read live from the config file),
checks it with `Model.ServesType` and its declared input modalities, and
implements `dservice.MediaModels` for the media tools.

## Tool adapters — `service/tool/`

Tools implement the `service.Tool` port (`domain/service/tool.go`): the
constructor builds and validates the `ToolSchema` it advertises, and `Execute`
runs one model-originated call returning `ToolResult{Text, Attachments}`.
`Text` is untrusted evidence — the application turn stores it raw via
`ToolCall.SetOutput`, and provider adapters request the bounded
`<untrusted_tool latency="…">` envelope — while
`Attachments` are stored media references that resolve at send time by the
same rules as message attachments, never consuming the text budget. Execution
failures are recorded *as the tool output* so the model can react; only
context cancellation aborts the turn (`application/job/turn.go`).
Whether a call is permitted is checked against the schema's permission by the
application turn before `Execute` ever runs — tools themselves hold no
permission logic. `emit` is a synchronous live-preview channel; slow consumers
backpressure the tool, and chunks are never persisted.

| Tool | Package | Notes |
|---|---|---|
| `read_file` | `tool/file` (`read.go`) | UTF-8 text under the root; rejects non-regular files and anything over the call's `OutputBudget` before reading |
| `write_file` | `tool/file` (`write.go`) | Create/overwrite; parent dirs `0o700`, new files `0o600` (agent output may carry secrets); confirms rather than echoing content |
| `apply_patch` | `tool/file` (`patch.go`) | Literal search/replace — deliberately not unified diff; files > 4 MiB are rejected in favor of `exec`/`sed`; ambiguous anchors must gain context or `replace_all` |
| `read_media` | `tool/file` (`read_media.go`) | Attaches a non-text file to the result as a pinned reference to the thread's own copy — see below |
| `exec` | `tool/terminal` (`exec.go`) | Shell command, merged output — see below |
| `exec_session` | `tool/terminal` (`exec_session.go`) | Open a persistent terminal session — see below |
| `write_stdin` | `tool/terminal` (`write_stdin.go`) | Write/poll an open session; writes need `tty`, `\x03` maps to Ctrl-C |
| `stop_session` | `tool/terminal` (`stop_session.go`) | End an open session and its whole process tree; an unknown id answers with the sessions still running |
| `media_models` | `tool/media` | Read-only check of each media role: the model it runs or why it cannot, its inputs, saved options, and the options its provider takes |
| `generate_image` | `tool/media` | Text-to-image, or image-to-image from `references`; runs on the image role's model |
| `generate_video` | `tool/media` | Text/first-frame/last-frame/reference-to-video; streams job status, waits up to 30 min |
| `speak` | `tool/media` | Text-to-speech on the speech role's model |
| `generate_music` | `tool/media` | Text-to-music with optional lyrics, duration, and a reference image on the music role's model |
| `transcribe` | `tool/media` | Speech-to-text of an audio or video file on the speech-to-text role's model; answers text |
| `web_search` | `tool/web` (`web.go`) | Searchwire metasearch across Brave/Startpage/Wikipedia/GitHub (+ keyed sources, and opt-in Serper news/Scholar or Google Developer Knowledge/Books/Fact Check when a call names them); ranked results with partial-failure reporting |
| `web_fetch` | `tool/web` (`web.go`) | Searchwire fetch — one URL → readable text; truncated output spilled to a `tempFile` for follow-up `read_file` |
| `web_search_media` | `tool/web` (`web.go`) | Searchwire media search — licensed media (images, audio, video) from Openverse, Wikimedia Commons, and Internet Archive plus keyed Pixabay, Pexels, YouTube, and the opt-in Serper source; links, thumbnails, a direct file link when the source reports one, paged results, attribution; never downloads files |
| `web_search_products` | `tool/web` (`web.go`) | Searchwire Serper shopping search — products with merchant, price, rating; offered only while Serper is enabled with a key; each call spends Serper credits |
| `web_search_places` | `tool/web` (`web.go`) | Searchwire Serper places search — businesses with address, phone, rating, Maps link; offered only while Serper is enabled with a key; each call spends Serper credits |
| `workspace` | `tool/workspace` | Harness-side hydration record — `ToolPermissionSystem`, pins the turn's working directory into history as a completed call |
| `skills` | `tool/skill` | `ToolPermissionGeneral`: the full catalog is recorded as hydration at a conversation's start, after compaction, or on a workspace rebind; later changes land as `skills_changed` notices, and the agent can call it when that catalog is missing from context |
| `read_skill` | `tool/skill` | Agent-callable full SKILL.md read by catalog name, using the turn's selected workspace |
| `memory` | `tool/memory` | System-only hydration of the memory index the thread sees (global, its project's, its own; about its machine or shared); re-recorded only when it changes |
| `memory_save`, `memory_recall`, `memory_mark`, `memory_forget` | built-in `memory` MCP server (`delivery/mcp/memory.go`) | Write, read/search, verify or flag stale, and forget memories; ACP agents get the same server as `save`/`recall`/`mark`/`forget` |
| `summary` | `tool/summary` | Compaction checkpoint contract — injected into `Deps`; its schema rides every room's catalog so turn and fold send the same tools array, and only the fold executes it |

Skill discovery uses the injected `repository.Skills` port. The local repository
reads immediate child directories (including symlinked directories) containing
`SKILL.md` under `<workspace>/.agents/skills/`, `~/.agents/skills/`,
`<storage.dir>/builtin-skills/`, and `<storage.dir>/skills/` (the learned skills,
which agents write with their own file tools; see [skills.md](skills.md)). In a
thread on an SSH machine, the workspace root is read over that thread's
connection. YAML frontmatter
requires nonempty `name` and `description`; optional metadata and multiline YAML
descriptions are supported. The effective catalog is sorted by declared name,
with workspace > global > learned > plugin > builtin precedence. Duplicate names within
one root select the first directory in lexical order and report a diagnostic.
Missing roots are empty; malformed skills and unreadable roots are reported as
diagnostics without dropping valid entries. `read_skill` returns the original
source and its absolute directory; supporting resources are read or executed
from that directory as needed.

ACP agents do not receive the provider-runtime `skills`/`read_skill` tools.
Instead, every ACP session receives the read-only built-in `skill` MCP
server, and composition deliberately does not duplicate that server as
`skill_*` wrappers in the API/provider tool catalog. The harness already
exposes its own workspace and global skill roots, so the server projects
the canonical catalog down to the entries NusaShell contributes — builtin,
learned, and plugin:
`list` answers those skills as catalog JSON, `read` answers one served
skill's name, path, directory, source, digest, the skills' Python path, and
exact file text with plugin variables expanded, and `read_resource` answers a UTF-8 supporting
text file confined inside the selected skill directory. A canonical skill
whose source is workspace or global — including one a hidden root wins by
precedence — answers `unknown skill` to `read` and `read_resource`, so
hidden entries cannot be probed by name. `read_resource` refuses
absolute paths, `..` traversal, symlink escapes, and binary or oversized
files. The server is absent from restricted contact-scoped sessions:
the catalog crosses workspace, global, learned, builtin, and plugin
roots, so the
contact rule engine treats it like the other ambient-privilege built-ins and
fails closed.

The import reads what an agent keeps of its own sessions
(`infrastructure/service/agent/history.go`) in a process that no thread uses,
started for one call and ended with it. That process advertises no files,
terminal, or questions, and is sent only `initialize`, `session/list`, and one
way to replay a session: `_session/read`, the extension of the Claude and Codex
adapters that opens nothing, where the agent advertises `_meta.sessionRead`, or
else `session/load` without MCP servers, which ends once the replay has been
quiet for 200 ms, and `session/close`. The replay goes through the same sink as
a live turn, so text, reasoning, tool calls, plans, and files come out the way
a turn here stores them. A call the history leaves open is stored as failed
with a line that says so. The thread never holds the session's id: sharing it
would let two clients write one session, and deleting the thread would send
`session/delete` for the original.

**Catching up after a lost turn** reads the thread's own session the same way
(`application/job/catch_up.go`). The mark that work may be missing is the one a
death leaves anyway: a stored `running` with no live turn. So a start does no
extra work, and the agent is asked only when the thread is opened or gets its
next message. For this the session's id is stored as soon as the session is
open, not with the turn's save. `findMissed` (`missed.go`) lines the two records
up from the end: by the last tool call both know, or else by the last prompt,
whose text the agent keeps inside what NusaShell put around it, together with
what came before it. White space does not count, because agents lay out a replay
differently. What the agent says after that point must begin with what the
thread already says; if it does not, nothing is added, since a wrong guess would
show old work as new. Text that was cut is taken up at the start of its
paragraph, so that code blocks and tables stay whole. Everything found is
appended, and only a call's own "interrupted" line gives way to its real result.
An interrupted look is repeated and finds what the first one wrote. Over
`session/load` an agent that is still working may hand over an unfinished
record; **Check again** reads it once more.

An ACP agent reads its MCP servers when its session opens, and ACP has no
message that changes the list of a running session: `mcpServers` travels on
`session/new`, `session/load`, and `session/resume` alone. Every owner session
therefore also gets the built-in `owner_mcp` server
(`delivery/mcp/ownermcp.go`), whose two tools never change. `search` takes in
the stored servers, waits up to ten seconds for one that is still connecting,
and answers each server's state with the matching tools and their schemas;
`call` runs one by ref on the model runtime's own connection. So a server that
was added, turned on, or turned off during a turn counts in that turn, also for
an agent that cannot restore sessions or speak the server's transport. The
owner's hooks judge a call as `mcp__<server>__<tool>` of the server it reaches,
never as `owner_mcp`. Computer use is not reachable this way, and contact
sessions do not get the server: theirs open fresh on every turn.

With the thread's next message the agent also gets the changed list itself,
through a resume or a load. When a server left or changed, the session is closed
first, because some agents only add what a resume names. An agent that can do
neither keeps its session when a server was only added, since reopening would
cost it the conversation, and reaches the new server through `owner_mcp`.

Composition embeds and atomically installs `skill-creator`,
`nusashell`, `coding-workflow`, `playrole`, `mcp-creator`, `computer-use`,
`hatch-pet`, `morning-brief`, `quick-capture`, `weekly-review`, `ui-design`,
`server-ops`, `data-analysis`, `office-files`, and `office-writing` into the
application-owned builtin root.
Shipped files are refreshed from the binary on startup; user customizations
belong in global or workspace roots. The source trees are
`assets/skills/skill-creator/`,
`assets/skills/nusashell/`, `assets/skills/coding-workflow/`,
`assets/skills/playrole/`, `assets/skills/mcp-creator/`,
`assets/skills/computer-use/`, `assets/skills/hatch-pet/`,
`assets/skills/morning-brief/`, `assets/skills/quick-capture/`,
`assets/skills/weekly-review/`, `assets/skills/ui-design/`,
`assets/skills/server-ops/`, `assets/skills/data-analysis/`,
`assets/skills/office-files/`, and `assets/skills/office-writing/`; nested
scripts, references, templates, icons, and licenses are embedded and
materialized with each skill.
The command environment provides a lazy Python runtime as described below.

### Python runtime

`LocalEnvironment` is passed through the `CommandEnvironment` port to both
`LocalRunner` and `SessionStore`, so one-shot exec, session pipes, and PTYs
share one environment; it does not mutate the daemon environment. The
command cwd is still selected per command or session, but it is no longer
part of PATH construction. PATH starts with `<storage.dir>/runtimes/bin` —
the managed `python` and `python3` launchers — followed by the inherited
host PATH. Sessions retain the environment captured when they were opened.

The managed launchers invoke `nusashell python [args...]`. This command probes
host interpreters first: Python >=3.11 and <4 with functioning SSL, SQLite,
venv, archive, JSON, HTTP, filesystem, subprocess, and asyncio stdlib modules.
The probe excludes the managed launchers themselves to avoid recursion. If no
host interpreter qualifies, it validates a cached private installation. Only
when neither qualifies does it download pinned CPython 3.13.17 from Astral's
[python-build-standalone 20261021 release](https://github.com/astral-sh/python-build-standalone/releases/tag/20261021).
The published asset digest is checked and the staged interpreter is probed
before the repository atomically publishes its cache pointer. Published
installation paths are immutable so parallel launchers do not move a runtime
another process is using. Provisioning diagnostics go to stderr; program
arguments, stdin, stdout, stderr, and exit codes are forwarded.

Automatic downloads cover amd64/arm64 Linux (glibc or musl), macOS, and Windows.
On Linux the build follows the system's C library: what `ldd --version` names, or
the one dynamic loader that is installed when `ldd` is missing or says something
else. When neither tells, nothing is downloaded and the error asks for a Python on
PATH, because a build for the wrong C library does not start.
Other platforms can reuse a qualifying host interpreter. Runtime downloads are
lazy: shell, Node, and native binaries remain usable without Python or network
access. A valid cached Python works offline. The feature does not install Node,
Go, or ML weights. `NUSASHELL_RUNTIME_DIR`, set in
the child environment, points launchers at the engine's runtime store.

On Windows each launcher is the NusaShell binary under the launcher's name (a hard
link, or a copy across volumes), and it reads its command and runtime root from its
own path. A `.cmd` script would have `cmd.exe` parse the arguments a second time.

Skill scripts use a second launcher, `<storage.dir>/runtimes/bin/nusashell-python`
(`.exe` on Windows), which invokes `nusashell skill-python [args...]`. It never uses
the host's Python, whose version and packages differ between machines. It runs a
virtual environment on the pinned CPython holding the packages locked in
`infrastructure/service/runtime/skills.lock` (python-docx, openpyxl, python-pptx,
pypdf, reportlab, pypdfium2, and what they need, among them lxml and Pillow).
Every wheel is checked against the lock's hashes and no source build runs, so the
owner's pip index and proxy settings may apply. `serve` prepares it in the
background when it starts (`skills.runtime_prefetch`, default `on`); otherwise the
first script does. It takes about 190 MB on disk. A NusaShell version with another
lock or CPython builds a new environment, publishes it with an atomic pointer, and
a later start deletes the replaced one after a day. CPython installations are never
deleted, because a registered MCP server may name one by path.

Beside it, `office2pdf` (`nusashell office2pdf [args...]`) converts Word and
PowerPoint files to PDF for the `office-files` skill, so checking how a document
looks needs no LibreOffice. It is the pinned
[office2pdf 0.12.1](https://github.com/developer0hye/office2pdf/releases/tag/v0.12.1)
release (Apache-2.0), checked against its published digest and run once before it is
stored as `<storage.dir>/runtimes/office2pdf-<version>`, about 90 MB. The same
prefetch prepares it, and its failure does not hold back the Python. Every launch
asks the stored program for its version first (a few milliseconds); one that no
longer runs is downloaded again, and when that fails the error gives both reasons
and the next launch tries again. It leaves
uncalculated Excel formulas blank and draws no Excel charts, so the skill prefers an
installed LibreOffice for workbooks. x86-64 Linux takes the static build whatever
its C library; ARM Linux needs glibc 2.35 or newer, and musl on ARM has no build.

The launchers' own paths never change, because a thread's history keeps naming
them. They carry their runtime root, so an ACP agent's shell can run them without
`NUSASHELL_RUNTIME_DIR`. The `skill` MCP server's `read` answers the Python's as `python`, and
`read_skill` prints it as a `Python:` line, except in a room whose commands run over
SSH or in a sandbox, where the path cannot be reached.
The `skill-creator` frontmatter scripts use the bundled pure-Python PyYAML 6.0.1
modules and license; they do not require system PyYAML or a pip install.

The `web_*` tools are thin adapters over `github.com/jahrulnr/searchwire`
`Searcher.Tools()` — searchwire owns the tool contract (name, description,
input schema, execution) so NusaShell, its MCP server, and any other host share
one definition. `ToolDef.Run` accepts `call.Input()` verbatim and returns a
JSON document that becomes the raw tool text. Searchwire's `answer` tool is
deliberately not registered: it delegates answering to a provider-side model,
while here the bound model should reason over raw search/fetch output itself.
The tools read their settings on every call from `application/websearch`
(`dservice.WebSearchConfigurer`), which resolves the `websearch` config
section: the master switch, the backend policy, the limits, and each keyed
source's switch and key reference. A key reference is `env:NAME` or a vault
reference (`secret:websearch/<source>/api_key`, set from Settings → Web
search); a literal key in the file fails validation. With no reference the
library reads its own variable (`BRAVE_SEARCH_API_KEY`, `SERPER_API_KEY`,
`TAVILY_API_KEY`, `GITHUB_TOKEN`, `PIXABAY_API_KEY`, `PEXELS_API_KEY`,
`YOUTUBE_API_KEY`, `GOOGLE_API_KEY`). `websearch.tavily.enabled` defaults
to `auto`: Tavily joins the default search whenever a key resolves and
`off` vetoes it even with a key. Settings → Web search links each source to
the provider's
page that creates or manages its key. Resolved settings are cached for two
seconds; the app's own writes drop the cache, so an edit reaches the next
call and an edit made with `config set` within two seconds. The searcher is
rebuilt only when the settings that shape it change — `Schema()` and
`Execute` share one compiled tool per settings value, so the model catalog
reads the live Searchwire schema without rebuilding the searcher every
time. With the switch off,
`Schema()` answers the disabled schema, so the next step's tool list leaves
the web tools out, and `Execute` refuses with 409. The tool masks every
source key in its document and errors before they reach the model.
Startpage and Wikipedia are always part of the metasearch: the library has
no switch for them.

An enabled Serper source with a resolved key registers more than the
`serper` web source: the opt-in
`serpernews`/`serperscholar` search sources, the `serper` media source
(Google reports no licence for it — treat results accordingly), and the
`search_products`/`search_places` tool defs. Every opt-in runs only when
a call names it — a `sources` list on `web_search`/`web_search_media`, or
the products/places tool itself — so ordinary searches spend no extra
Serper credits. The Google Cloud key (`websearch.google`) is one
credential for the opt-in `developerknowledge`, `googlebooks`, and
`factcheck` text sources plus a YouTube fallback: YouTube with no key of
its own (`websearch.youtube.key_ref` empty) borrows the Google key while
`websearch.google.enabled` is on, and a dedicated YouTube key always
wins. The Google APIs must be enabled in the key's project first —
nothing probes them.

The `web_*` tools stay one stable surface while their backend is chosen
by the owner's policy (`websearch.backend`): `searchwire` always runs the
metasearch; `provider` uses the provider `websearch.provider` names (with
`websearch.model` for providers that search through a model) whatever the
thread runs on; `auto`, the default, uses the turn's own provider:
`runTurn` binds the resolved provider's identity into the tool
context (`service.WithWebProvider` — `Aggregator` is the provider's declared
aggregator, `Endpoint`/`APIKey` its resolved credentials, built by
`service.WebProviderOf`). A provider is recognized by what it declares or by
its host, never by its id. When it declares `omniroute` or `9router`, the
tool prefers the router's own APIs —
`POST {endpoint}/search` and `POST {endpoint}/web/fetch` — with the
provider's bearer key, normalizing the response into the same JSON document
searchwire emits so the model sees one output contract. Any OmniRoute
failure (missing fetch-provider credentials, transport error, empty
results) falls back to searchwire in the same call, so a router-bound
provider never makes web tools worse than the generic path.

When its endpoint's host is OpenCode's (`enum.OpenCode`), `web_search` prefers the
provider's own Responses API — `POST {endpoint}/responses` with the
`web_search` server tool and the turn's bound model — which works on both
the Zen (`/zen/v1`) and Go (`/zen/go/v1`) lanes since the path resolves
relative to the provider endpoint. The response's `web_search_call`
actions, `url_citation` annotations, and grounded answer are normalized
into the search document. Models behind oa-compat lanes silently drop
non-function tools, so a response recording zero `web_search_call` items
fails loudly into the searchwire fallback rather than passing an
ungrounded answer off as a search. OpenCode has no fetch API, so
`web_fetch` always stays on searchwire — as does `web_search` when the
bound `Model` is absent.

With `backend=acp`, `web_search` instead asks the configured agent for one
fresh constrained session and normalizes its cited Markdown answer as
`resultType: "grounded_answer"` with `backend: "acp"`; failure or zero
citations falls back to searchwire with an `acp failed:` note, while
`web_fetch`, `web_search_media`, `web_search_products`, and
`web_search_places` always remain searchwire — the last two are never
registered without an enabled, keyed Serper source, so no backend can
route them either.

Every document carries a `backend` field (`omniroute`/`opencode`/`acp`/
`searchwire`) plus a bounded `backendFallback` note when the preferred
backend failed. Provider kinds with only model-mediated *answer* surfaces
(OpenRouter/OpenAI) resolve to searchwire directly: no intermediary model
answers on the agent's behalf.

Searchwire truncates over-limit fetch text and writes the FULL extracted
text to a `tempFile` under its temp dir. The adapter re-spills that
artifact into the conversation's `ToolOutput` store (the same reservation
`exec` uses) and rewrites `tempFile` to the reachable reference, removing
the original — the full text lives with the conversation it belongs to
instead of a temp dir a later cleanup sweeps. Likewise any web document
over the call's output budget is
spilled whole and returned middle-truncated with a `full output:` pointer
— matching the exec contract. The searcher is constructed with
`MaxResponseBytes` under the output budget so truncation plus an artifact
triggers consistently instead of silent mid-document elision.

The four file tools receive the same `repository.Workspace` at construction;
`cmd/nusashell/wire.go` also passes the delivery's workspace root as their
fallback root (`serve`'s owner home).
Before any folder decision the path is expanded by one helper
(`infrastructure/system/patharg`), shared by the four file tools,
`read_media`, the media tools' input paths and the HTTP preview: a
`file:` URL becomes the local path it names (a host other than empty or
`localhost` is refused), a leading `~` — alone, `~/…` or `~\…` — becomes
the owner's home, and on Windows only `%VAR%` becomes that variable's value
(an unset one is an error naming it, never a literal `%APPDATA%` folder).
`$HOME`/`${HOME}`, `~user`, a `~` in the middle of a path and `%APPDATA%`
on Linux stay literal — they are names a file may legitimately have.
The local repository opens `os.Root` per call: a relative path resolves
inside the workspace, an absolute path inside the thread's folders resolves
there, and any other absolute path anchors at its own deepest existing
folder — so a plan under `~/.memory` or a file in `/tmp` opens like any
other. Traversal (`..`) and symlink escapes still fail from whatever folder
the call opened. `read_media` reaches absolute host paths through
`Workspace.OpenHost` without the root at all (an agent that wrote a
screenshot to `/tmp` names it directly). `read_media` and
`/attach`-style resolution share the same discipline: sniff the first 512
bytes for `http.DetectContentType` (a `.csv` *is* text and is refused — use
`read_file`), enforce `wire.MaxAttachmentBytes` from the stat rather than a
read, then read the content through the opened handle and pin the
`Attachment` with its sha256. Both file readers attach the conversation's own
copy (`ToolOutput.KeepRead`), never the original: a file under the thread's
`tool-output/` named after the path it came from (`/tmp/shot.png` →
`--tmp--shot.png`; other bytes later read at the same path get a content
suffix). History replays the attachment on every request, so an original that
changed or went would rewrite a message already sent and break the prompt
cache from there on. The wire adapter reopens and re-verifies the copy at
send time, so a swapped file degrades to a placeholder instead of sending
unchecked bytes. For references outside
the workspace root the pin is mandatory — `readLocal` only opens a host
path when a sha256 was recorded by the producing tool, so an unmediated
`file://` escape stays rejected. How those attachments
ride back to the model — a labeled synthetic user message after the tool
block — is covered in the completion adapter section.

The wire boundary also decides whether resolved image bytes may cross at
all: `prepareImage` decodes every image attachment (inline `data:` and
local `file://` alike, still under the byte and pixel caps) and normalizes
to a payload the vision routes carry — PNG and JPEG pass through, resized
past the usual limits; static WebP and GIF are re-encoded to PNG or JPEG (a GIF
keeps its first frame); anything that does not decode, exceeds the
dimensions, or is an unsupported format resolves to the same placeholder a
missing file would. The original bytes, its pin, and remote references are
untouched — conversion happens on the payload only.

### Media tools — `media_models`, `generate_image`, `generate_video`, `speak`, `transcribe`

`tool/media` holds no model choice: it calls `dservice.MediaModels`
(`application/media`), which reads the role from Settings → Models on every
call. An unassigned role answers a 409 the model reads as "set one in
Settings → Models", so the tools stay in the catalog and explain themselves.
`media_models` reads `MediaModels.Roster` to answer the same checks before a
paid call. It reports each role's model or the reason a request would fail,
what the model reads, the saved options, and the provider's options for the
pinned upstream (or up to eight upstreams when none is pinned). A failed
capability read becomes that role's note rather than the tool's error. The
builtin `media-generation` skill tells the model to call it first. ACP rooms
reach the same five tools as the built-in `media` MCP server
(`delivery/mcp/media.go`): the catalog runs the identical tool instances with
the calling thread's conversation id and workspace bound, and a call's
answer is the tool's text plus one line per attachment naming its absolute
saved path — an `image/*` attachment of at most 1 MiB also comes back
inline as an MCP image block, while larger images and every video and audio
file stay path-only because the protocol carries text and images and nothing
else. A tool failure, an unassigned role's refusal included, answers as an
error result rather than a protocol error, and `media_models` alone is
read-only.
Input paths follow `read_media`'s rules — workspace-relative through the
repository session (traversal and symlink escapes fail), absolute through
`Workspace.OpenHost` — with the type sniffed from the bytes (Ogg and audio-only
MPEG-4 are corrected) and the size capped by `wire.MaxAttachmentBytes` before
the read. Results are kept with `ToolOutput.Keep`: a file under the thread's
`tool-output/` named for its media type, sha256-pinned, attached, and named
in the result text so the model can pass it on (an image as a reference or a
video frame) or copy it into the workspace with `exec`. A payload past the
send-time cap is kept but not attached. `generate_video` streams job status
through `emit` and stops waiting after 30 minutes, reporting the job id.

A model's saved `mediaOptions` are edited in **Settings → Models**, on the
role that runs the model (image, video, speech, speech-to-text, music); the provider
page only points there, and `PUT /api/providers/{id}/media-options` writes
them one model at a time. They ride every image and video request the model
serves, and the tool schemas stay unchanged — the model cannot override them.
A speech or speech-to-text model's defaults are different: they fill only the
fields a call left empty (voice, delivery, speed; language, vocabulary hint —
Mistral speech takes only `voice`), so a caller's own choice always wins. `application/media` checks them against
`dservice.MediaCapabilityService` (`core/mediaoption`) before the paid call:
the service reads OpenRouter's image endpoints route or NanoGPT's
`images/models/{id}/endpoints` — one implicit endpoint, so `aggregated` is
false and no upstream can be pinned — or for video the
model-level `/videos/models` passthrough list plus the text
`/models/{id}/endpoints` tags, and caches the answer 15 minutes. An option is
sendable only with a value type — typed by the metadata (enum, range) or by
the small registry of verified provider options (`moderation` on OpenAI
image, `watermark` on Seedance, `negativePrompt` nested under `parameters` on
Veo). OpenAI and xAI publish no option metadata, so `mediaoption/direct.go`
types their image options from their documentation per model prefix
(OpenAI GPT Image: quality, background, moderation, output format and
compression; xAI Grok Imagine: resolution, and quality on 2.0) — one
implicit endpoint, no read. Self-hosted aggregators (OmniRoute, 9router, LiteLLM) publish
no option metadata and rebuild the upstream body from fixed fields, so they
answer unsupported. Anything else, an unreadable capability, or a pinned
upstream that is gone fails the call (409, or the read's status) without
spending. `core/media.WithOptions` lays the checked set onto a JSON body:
values beside — never over — the call's own fields, and when pinned,
`provider.only` (plus `allow_fallbacks: false` on images) with
`provider.options[slug]`; OpenAI's multipart edits carry them as form fields.

xAI has its own dialect on both media families, keyed off `api.x.ai`: images
are JSON on generations and edits alike (references as `image`/`images` data
URIs, at most 5; a size tier becomes `resolution`, a pixel size is refused),
and video submits to `videos/generations`, answers `request_id`, and polls
`videos/{id}` until `done` with `video.url` (an empty URL is a moderation
withhold). A last frame is refused because the reference documents no field
for it.

Gemini's video is Omni (`gemini-omni-*`) on the Interactions API — Veo on the
Gemini API and OpenAI's Sora were shut down in 2026, and their surfaces are
gone. `POST interactions` answers when the video is made; with `delivery:
"uri"` the answer names a Files API entry, polled until `ACTIVE` and fetched
at `files/{id}:download?alt=media` with the key header. One image is the
first frame and a second the last (`task: image_to_video`); reference images
(at most 6) take `reference_to_video`; frames and references together, audio
references, and a silent video (Omni always makes sound) are refused before
the call. The call waits on the media client's response-header timeout
(at least 5 minutes).

A provider that declares an aggregator (`Provider.Aggregator`) is spoken to
the way that software works, read from OmniRoute release/v3.8.55 and
9router v0.5.123. Both take one `POST videos/generations` and pass the body
on in the dialect of the upstream the model id's prefix names, so the body
follows it: `xai/` (and, on 9router, an id without a prefix) takes xAI's
fields, `openrouter/` on OmniRoute takes OpenRouter's, `vertex/` on 9router
takes the fields 9router rebuilds Vertex from; any other upstream gets the
basic fields only, and a frame, reference, or sound switch — whose field
would be a guess — is refused. OmniRoute holds the call until the video is
made and answers the file inline or at a URL on its own host. 9router
answers a job id plus `X-9router-Connection-Id`, which every poll of
`videos/{id}` sends back as `X-Connection-Id` (without it 9router asks
xAI); a job an executor finished at once is not polled. 9router cannot hand
over an OpenRouter upstream's video — the file stays behind OpenRouter's
key — so that is refused. 9router has no image edit route: references ride
the generations body as `image`/`images` data URLs, which its Gemini, Codex,
and Fal adapters read and its OpenAI-shaped adapters drop. OmniRoute's own
multipart edit route takes the default edit body. No media option is
offered through either: they rebuild the upstream request from fixed
fields, so an option can vanish without an error.

### `exec` — terminal execution

`tool/terminal` receives a `Runner` port and conversation-owned output
repository. Its local runner uses `sh -c` on Linux (own process group via `Setpgid`, group
SIGKILL on cancel — `exec_linux.go`) and `cmd /C` on Windows (`exec_windows.go`,
which can orphan grandchildren since Windows has no portable group kill). It
is inherently unsandboxed — there is no root to confine it to — so the schema
permission and the application turn are the entire gate. The timeout
defaults to its maximum, 240s, which is also the deadline of every tool call
(`service.ToolCallDeadline`); whichever clock fires first, the run reads as
timed out. The owner can stop one running call:
`POST /api/conversations/{id}/commands/stop` cancels that call's context with
`ErrCallStoppedByUser` (`application/job/running_calls.go`), and the turn goes
on with the partial output. `cmd.WaitDelay` (5s) caps how long `Wait`
blocks on pipes inherited by stray grandchildren. The optional `stdin` input
pipes one-shot bytes to the process's stdin (scripted answers, `sudo -S`);
interactive work is delegated to `exec_session`/`write_stdin` below — `exec`
itself deliberately stays one-shot. A broad kill is refused: `pkill`,
`killall`, `fuser -k`, and `kill -9` without an explicit pid (including
`$(pgrep …)` when the command does no lookup itself) answer with the safe path
— `pgrep -af <pattern>` then `kill <pid>` — and `kill -9 -1` stays refused even
for the deliberate machine-wide stop that `allow_broad_kill: true` unlocks. The
guard sees through wrappers (`sudo`, `env`, `nice`, `ionice`, `busybox`,
`timeout`, `xargs`, path prefixes) and through `sh -c`, `eval`, and command
substitutions; it is a guard-rail, not a sandbox. The child environment is
inherited from the daemon — the service unit pins the installer's login
`PATH` plus the stable user bin dirs, so agent commands resolve the same
toolchain the user's shell does.

stdout and stderr share one `outputSink`, so the merged stream keeps arrival
order and every `Write` is also a preview chunk to `emit`. Memory stays
bounded by the call's `OutputBudget`: while output fits, it buffers outright;
the first write past budget asks the injected conversation-owned
`repository.ToolOutput` spill reservation to open a file at
`<storage.dir>/conversations/<id>/tool-output/nusashell-exec-<random>-<sanitized call id>.log` (chosen before
start — the random name gives a reused call ID a distinct file; exclusive
creation fails on collision rather than overwriting a live marker), freezes
the buffer as the head region, and keeps a rolling tail while the stream
continues to disk — capped at 32 MiB. The returned text is a head (~60%) +
tail excerpt joined by a `[... N bytes omitted — full output: <path> ...]`
marker — `spilled output (truncated at 32 MiB): <path>` when the file hit the
cap, `spill to <path> failed: <err>` when the write itself failed — cut on
rune boundaries by `ToolCall.OutputWithMiddleTruncateWindow`; the adapter
supplies bounded stream samples and the spill reference. One status line
closes the result — `(exit 3, 4.4s)`, `(no output, exit 0, 0.2s)`,
`(signal: killed, 3.2s)`, `(killed: out of memory, 1.4s)` — always with the wall time, so a 40-second run and a
40-millisecond one read differently. A run this tool stopped says who stopped
it instead: `(timed out after 120s — partial output above; rerun with
exec_session if it needs longer)`, `(interrupted by user after 12.3s — partial
output above)`, `(interrupted by agent after …)`, `(nusashell restarted after
…)`, or `(canceled after …)` when the caller went away. The line is appended so
it lands inside the tail and at the end of the spill file. A spill-write failure degrades to head+tail with the
error in the marker. The spill file remains available until the user deletes
its conversation; repository deletion removes the whole conversation directory,
including tool output. No age- or process-based sweep removes live history's
referenced files.

`exec` and `exec_session` do not require the NusaShell workload supervisor
or its systemd/cgroup resource boundary. They have no NusaShell CPU or memory
cap; operating-system and container limits still apply. Sandboxed `exec` still
requires its sandbox and fails closed if it is unavailable. On Linux and macOS, cleanup pauses the command's
whole process tree, then kills it, so a child that changed its group or
session goes too; a process that already detached from the tree (a daemon
whose parent exited) can outlive it. Other Unix systems signal the process
group only. Windows uses a lifecycle-only Job Object to end descendants.

Owner shells, agent terminals, hooks, and locally launched agent processes use
the workload supervisor. On Linux it uses a systemd user scope when a user
manager answers, otherwise a directly managed cgroup v2 tree. On Windows it
uses nested Job Objects; macOS has no workload resource boundary. The server
itself is outside the boundary.

For supervised workloads, `terminal.memory.max` caps their combined memory
per NusaShell instance. Zero or absent selects 80% of host RAM, or of a
container's memory limit when the direct-cgroup backend detects one. Linux
also applies a shared CPU quota of half the available CPUs unless an existing
systemd quota is finite. Linux workload OOMs are confirmed from cgroup
`memory.events`; Windows refuses allocations past its memory cap instead.

If Linux cannot set up the boundary, supervised launches are refused and the
Terminal pane reports the cause and any known administrator fix. `exec` and
`exec_session` remain available. Direct cgroup management requires cgroup v2,
delegated CPU and memory controllers, and write access; default Docker or
Podman containers normally do not provide this. See the Terminal pane's
diagnosis before changing the host configuration.

Neither boundary caps disk I/O or processes started outside it.

### `exec_session` / `write_stdin` / `stop_session` — terminal sessions

`exec_session` opens a persistent terminal session through the
`service.TerminalSessions` registry (`tool/terminal/session_store.go`) — one
instance shared across conversations, keyed by conversation id (resolved from
the turn's ctx) because tools are constructed once for all rooms. Unlike
`exec`, the child is spawned without `exec.CommandContext`: a session
outlives the call that opened it and has no time limit, so `Stop` and
`Terminate` — not a job ctx — are the only reapers. The session's reader and waiter goroutines are likewise
detached; ctx cancellation inside `Collect` returns the output gathered so
far and leaves the process running, which is exactly how an interrupted turn
keeps background work alive.

The registry registers the session before the first poll (store-before-yield)
so a racing `TerminateConversation` already sees it; conversely, if
`exec_session`'s ctx dies before the response is built, the tool kills the
session through the store itself — an id that never reached the model would
be an unkillable orphan. `job.Delete` calls `TerminateConversation` for a
removed room and `ConversationApp.Shutdown` calls `TerminateAll`. A room caps
at 64 sessions: a new one replaces the least recently touched *exited* entry,
and when all 64 run it is refused with the list of them. A live session is
never ended to make room.

A stop says who asked. `Stop(conversation, id, actor)` kills the process tree,
and the next answer on that session opens with `Process exited (stopped by
user)` or `(stopped by agent)`. The end of a `wake` session is a completion
that wakes the room. An owner's stop of any other session is a *quiet*
completion: the agent reads it on its next turn.

Each local session is also a row in `exec_sessions`
(`repository/execsession`) from start to end: its pid and the start time the
kernel gave that pid. A server that died leaves its rows, and the next start
ends what still runs (`EndLeftovers`) before any turn resumes, then records
one completion per session (`SettleCut`). A pid is only killed when its start
time, or the conversation variable in its environment, still matches, so a
reused pid is safe. On Windows the Job Object has already ended the processes
with the server; only the completions are left to record. A session on an SSH
machine keeps a row without a pid: its thread is told, and nothing is killed.

Two backends share the session contract: pipes (default) run `sh -c` under
`Setpgid` with merged stdout/stderr and a *closed* stdin — the child reads
EOF immediately, so a blocked `read` can never wait on input no call may
send (codex's `stdin_open=false` for non-tty); `tty:true` allocates a real
PTY on Linux via `/dev/ptmx` + `TIOCSPTLCK`/`TIOCGPTN` ioctls, spawning the
child `Setsid` + `Setctty` so `isatty` probes (password prompts on
`/dev/tty`, REPLs) answer true and stdin stays open for `write_stdin` —
BSD/Windows refuse `tty` with a clear error. Every session inherits the
daemon env with the interactive-unfriendly keys scrubbed — codex's set:
`TERM=dumb`, `NO_COLOR=1`, `COLORTERM=`, `PAGER`/`GIT_PAGER`/`GH_PAGER=cat`,
`C.UTF-8` locale, `NUSASHELL_CI=1` — so output stays textual and
deterministic. Output lands in a 1 MiB rolling buffer drained per `Collect`
("chars since last poll") with an `... N bytes omitted ...` marker when the
cap dropped bytes; after exit the collector waits a short window for the
reader's EOF so trailing output is not lost.

`write_stdin` resolves `session_id` through the store's `Interact`, which
holds the session's interaction semaphore for the whole write+poll —
concurrent calls on one session share the draining buffer, so they queue
rather than race — and re-checks the registry by identity once the lock
lands, so an id reaped or reused while the call queued fails with
"not found" instead of landing on the wrong process (codex's
interaction_lock + ptr-eq guard). The same serialization means a `\x03`
queued behind an in-flight call waits it out — a long empty poll can hold
the semaphore up to the 60 s cap before the interrupt lands. Inside the
interaction, `chars` writes
to the tty master — pipes sessions reject it with "stdin is closed for
this session; rerun exec_session with tty=true" — while an empty `chars`
is a pure poll with a longer default wait. A single `\x03` is not written
but routed to `Interrupt`, which sends the byte through the pty line
discipline on TTY sessions and `SIGINT`s the process group on pipes — it
is accepted on both backends. Both tools return the same header contract —
`Process exited with code N` or `Process running with session ID N`, then
`Wall time` and `Original output: N bytes` (the pre-truncation count —
codex's `original_token_count`, in the bytes unit our budgets use) — so the
model always knows whether another poll is meaningful and the scale of
what was collected. Yield bounds differ by call shape: open waits default
10 s (clamp 250 ms–30 s), writes default 250 ms (clamp 250 ms–30 s, with a
100 ms settle after a tty write so the reaction lands in the same window),
empty polls default 5 s (clamp 5 s–60 s). A poll that drained nothing says so
— `no new output for 60s` — and a poll the turn canceled keeps its bytes and
closes with the same stop line `exec` uses.

### `summary` — the compaction contract

The summary contract (`infrastructure/service/tool/summary`) is not a
user-or-agent tool in the usual sense: its `text` field *is* the result,
and `Execute` merely extracts it. The compaction job
(`application/job/compact.go`) builds a scratch conversation carrying the
room's whole call surface — the same tools array the turn sent — and
drives `Send` until the model answers through the summary schema,
accepting plain text as a fallback. A turn that calls `summary` anyway is
refused in dispatch. It is never registered in a driver's `Tools` map —
the composition root injects it through `Deps.SummaryTool` like the
terminal-session port.

**Prefix-bound replay artifacts.** Signed thinking cannot survive a fold.
The checkpoint replaces the sealed prefix, so the job consults the adapter's optional
`dservice.CompactionSanitizer` on the retained tail it persists. The scratch
request keeps the reasoning, because it must repeat the turns' prefix byte for
byte to read their prompt cache; it is sanitized only when that prefix is lost
anyway (a refit for size) or when the provider refuses the request with a
`400`, and then goes once more. A fold inside a turn commits the room's new
system head right away, so the steps after it and the next turn send one
prompt. `textmessages` drops
`thinking`/`redacted_thinking` blocks (keeping text/tool_use placeholders),
and `textcompletion` drops `completion.reasoning_details` while preserving
plain reasoning text. `textgeneratecontent` implements no sanitizer because
Gemini's stateless `generateContent` requires thought blocks to be sent
back; `textresponses` currently keeps encrypted reasoning. The repository
overlays only the sanitized `optionalContent` onto the stored tail lines —
every other field, plus all tool-output patch lines, remains byte-exact.

## Extending the layer

The invariants to preserve, distilled from `infrastructure/service/AGENTS.md`:

- A new provider paradigm gets a new adapter under `core/text/<family>` (or a
  new capability dir), implements `TextModelService`, and is registered in the
  `services` map at the composition root — `cmd/nusashell/wire.go` today. Reuse
  `service/wire` for SSE framing, media resolution, and status mapping; keep
  provider quirks behind `completion.*`-style adapter-namespaced
  `optionalContent` keys, never new domain fields.
- A new tool is a package under `tool/` whose constructor validates its
  `ToolSchema` and receives an injected storage port if file-bound; wire it into the
  `tools` map in `cmd/nusashell/wire.go`. Permission is declared on the schema and enforced
  by the turn — never inside `Execute`.

See [./extending.md](./extending.md) for a worked example and
[./cli-guide.md](./cli-guide.md) for how delivery consumes the command and
workspace surfaces.
