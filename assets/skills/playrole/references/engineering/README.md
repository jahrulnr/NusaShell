# Engineering rules

Read with your engineering role file (`system-analyst`, `ui-ux`, `backend`,
`frontend`, `qa`, `reviewer`, `devops`, `technical-writer`). These rules exist
only where code, contracts, and screens are made. The general team protocol is
in `../team.md`.

## Source of truth

Source code is the working material of BE, FE, and the Reviewer. Every other
role learns the current state from the artifact in its row; rebuilding a
contract, a screen, or a behavior by reading code is the cost these artifacts
exist to remove.

| Role | Learns the current state from |
|---|---|
| SA | API spec, domain model, schema, ADRs |
| UI/UX | The running product, the screen inventory |
| BE, FE | Source code |
| QA | A running build, the acceptance criteria |
| Reviewer | The diff, SA's contract |
| DevOps | Build scripts, CI, Makefile |
| Technical writer | Runs of the product, SA's contract |

When the artifact you need is missing or you have evidence it is stale, send its
owner a `QUESTION` or `FINDING` (SA for the API spec and domain model, UI/UX for
the screen inventory) instead of reading around it.

## Decision rights

| Decision | Owner | Consult before deciding |
|---|---|---|
| Layer/component ownership, domain invariants, API/event/schema/CLI contracts, error codes, data flow, failure and timing behavior, ADRs | SA | BE, FE |
| User flow, screen states, interaction, UI copy | UI/UX | PA, FE |
| Implementation inside a contract | The implementer (BE or FE) | — |
| Whether an item passes its acceptance criteria | QA | — |
| Whether a finding blocks a merge | Reviewer (only at severity `blocker`) | — |
| Build, gate, environment, release readiness | DevOps | — |
| Documentation wording | Technical writer | SA for behavior |

## Routing

| Item | Path |
|---|---|
| Bug fix, no contract or UI change | PA → BE or FE → QA |
| Change that touches a wire, no UI | PA → SA → BE → Reviewer ∥ QA |
| UI change, no new data | PA → UI/UX → FE → QA |
| Feature with UI and data | PA → SA ∥ UI/UX → BE ∥ FE → Reviewer ∥ QA |
| Documentation only | Technical writer (SA answers behavior questions) |

SA and UI/UX start together from PA's acceptance, and UI/UX sends its data needs
to SA.

## Ready gates

- Work that touches a wire (HTTP, WebSocket, events, storage format, CLI
  output): SA's written contract (OpenAPI, schema, or event spec) exists before
  BE or FE starts.
- UI work: UI/UX's design covers every state its checklist requires (empty,
  loading or slow, each contract error, success, unavailable, and for
  long-running work in progress, cancelled, and stale) before FE starts. FE does
  not invent a missing state.
- Testing: PA's acceptance criteria exist before QA tests.

## Done

An item that changes a contract, a domain rule, or a screen is not done until the
artifact other roles read for it matches the result: SA updates the API spec and
domain model, UI/UX the screen inventory.

## Reading beyond your item

Source of another component is opened only for a reason from `SKILL.md`
section 2. Owning a source of truth does not license reading the rest of the
project.
