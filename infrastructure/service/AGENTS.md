# AGENTS.md — infrastructure/service

## Role

This tree implements **outbound adapters**: domain service and tool ports
translated into wire protocols and side effects. Persistent/local-storage I/O
goes through injected repository ports, including workspace files, media
resolution, and conversation-owned tool output. Process execution and network
transport remain service/delivery concerns. It normalizes
provider shapes into the domain model and back; it does not own
provider-independent business rules.

## Ownership

| Area | Owns | Does not own |
|------|------|----------------|
| Text adapters (`core/text/`: `completion`, `responses`, `messages`, `generatecontent`, one per wire style) | One request/response leg in that wire style, streaming frames, finish reasons, provider quirks on the wire | Route selection, retries, conversation mutations, compaction policy |
| Media and model-service adapters (`core/`: image, speech, transcription, video, embedding, rerank, media options) | One request per media/model port in the provider's wire format | Which model serves a media role — application |
| Wire helpers (`wire/`) | Reusable encoding, SSE reading, error and `Retry-After` mapping shared by adapters | Model choice or session state |
| Tool implementations (`tool/`) | Executing a named tool’s side effect (files, terminal, web, media, memory, plan, project, skills, symbol map, MCP passthrough) | Whether an agent may call a tool — decided in domain and enforced in the application turn |
| Workspace flow | Attachment selection and workspace-scoped tool behavior through `repository.Workspace` | Opening, reading, or writing host files directly |
| Agent runtime (`agent/`, `agent/acp/`) | ACP framing, agent processes and sessions, mapping session updates onto turn events | Approval policy, persistence, queueing — domain and application. Callbacks pass values to the turn's owner and never touch the aggregate (ADR-0008); a lost session is reported as `ErrAgentSessionLost`, not cleared here |
| Host capabilities (`browser/`, `channel/`, `shell/`, `runtime/`, `symbol/`, `watch/`, `notify/`, `mcp/`, `plugin/`, `planusage/`, `release/`, `network/`, `password/`, `favicon/`) | The protocol or process behind each port | The use case that decides when to call it |

New external capability: add or extend an adapter here and keep the port
contract in domain. Wire instances
explicitly from composition roots, same spirit as tools in the main binary.

## Constraints

**Must**

- Reject malformed provider or transport data at the adapter; map failures to
  errors callers can handle.
- When behavior must hold for every provider, define it in domain or
  application and make all adapters follow that contract.
- Keep provider-specific replay or metadata in adapter-local namespacing —
  not as new fields on domain entities.
- Preserve a readable end-to-end flow for one request or one command; extract
  only for reuse, a testable algorithm, or a real protocol boundary.
- Keep streaming accumulators at stable addresses. A slot that is appended
  to while earlier slots are still being written (parallel tool calls whose
  argument deltas interleave, content blocks) is a pointer (`[]*acc`):
  growing a slice of values copies a `strings.Builder` that is in use, and
  the next write panics. Test interleaved parallel calls, not one call.
- Inject storage repositories through constructors/options. Do not call
  `os.OpenRoot`, `os.ReadFile`, `os.WriteFile`, or similar host-storage APIs
  from service adapters; put those mechanics in `infrastructure/repository`.

**Must not**

- Encode conversation policy, editability, or tool permission inside tool or
  agent handlers when domain or application already owns it.
- Split a single-use method into pass-through helpers only to shorten it.

## When you change behavior

1. Read root AGENTS.md and the domain layer guide before moving rules.
2. Trace from use case through port to adapter; place each decision at its
   owner and update siblings, not duplicate checks.
3. After adapter changes, run tests that cover the port behavior, not
   internal helper names.

## Source of truth

Subpackages and constructors evolve. **Read the Go tree under this directory**
for current adapters, command packages, and wiring patterns. Do not treat
this file as a file list or API reference.
