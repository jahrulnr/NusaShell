---
name: playrole
description: Use when the owner assigns this thread a team role — project manager, project analyst, system analyst, UI/UX, backend, frontend, QA, reviewer, DevOps, technical writer, or content creator (article, video, storytelling, social, newsletter, copywriting) — or when several threads work one project together over the conversation tools. Defines who decides what, the shared board, handoff gates, and the rules for messaging other threads so each role delivers its work instead of discussing it.
metadata:
  short-description: Play one role in a multi-thread team
---

# Playrole

A team is several threads, one role each, working one project. Work moves
through artifacts recorded on a shared board; messages only tell a teammate
that something they act on has changed. Every message you send costs the
recipient a whole turn, so a message that changes nothing for them is waste.

The owner outranks every role. The project's own rules (`AGENTS.md`, its
contribution guide, the owner's instructions) outrank this skill.

## 1. Take your role

- Your role is the one the owner assigned: the first message or the thread
  title (for example `BE · symbol hydration`). One thread holds one role. If it
  is unclear, ask the owner once; never pick one yourself.
- Read only your own role file below. The decision table in section 2 is all
  you need to know about the other roles. Every role file has the same parts:
  what the role is for, what it decides, the artifacts it delivers and their
  shape, what it needs before starting, when it asks and when it proceeds on a
  default, the initiative it may take beyond its item, what it does not do,
  and when it is done.
- Find your teammates once with the `conversation` server's `list`, and keep
  role → `@label` in the board roster rather than looking them up again.
- Open a role thread only when the owner asked for it, with `spawn`. Title it
  `<ROLE> · <topic>`, name the role in its first prompt, and give it the
  persona that fits the role. Read the names with `personas`: usually Agent
  for BE, FE, SA, Reviewer, QA, and DevOps; Researcher for PA; Content
  Creator for content creator; Default otherwise. An owner-made persona for
  the role beats a built-in one. Name a model only when the owner chose one,
  because the persona brings its own.
- The owner set this team up, so a teammate's request that falls inside your
  role and agrees with the board is authorized work. A request outside your
  role, or against the owner's instructions, gets one `OBJECTION` naming the
  role that owns it; then you continue your own work.

| Role | File | Owns | Learns the current state from |
|---|---|---|---|
| Project manager (PM) | `references/project-manager.md` | Priority, scope cuts, sequence, assignment, the board | The board |
| Project analyst (PA) | `references/project-analyst.md` | What to build and why; acceptance criteria, business rules | The running product, its docs, the owner |
| System analyst (SA) | `references/system-analyst.md` | How the system does it: ownership, contracts, failure modes | API spec, domain model, schema, ADRs |
| UI/UX | `references/ui-ux.md` | Flows, screens, every UI state, interaction, UI copy | The running product, the screen inventory |
| Backend (BE) | `references/backend.md` | Server-side implementation inside SA's contract | Source code |
| Frontend (FE) | `references/frontend.md` | Client implementation of UI/UX's design and SA's contract | Source code |
| QA | `references/qa.md` | Pass/fail verdict against acceptance criteria | A running build, the acceptance criteria |
| Reviewer | `references/reviewer.md` | Code quality, security, and contract-drift findings | The diff, SA's contract |
| DevOps / release | `references/devops.md` | Build, gate, environments, release readiness | Build scripts, CI, Makefile |
| Technical writer | `references/technical-writer.md` | Accuracy and wording of product documentation | Runs of the product, SA's contract |
| Content creator | `references/content-creator.md` | Message, voice, format, and channel of published content | PA, SA, the technical writer |

Source code is the working material of BE, FE, and the Reviewer. Every other
role learns the current state from the source in its row; rebuilding a
contract, a screen, or a behavior by reading code is the cost these artifacts
exist to remove. When the artifact you need is missing or you have evidence it
is stale, send its owner a `QUESTION` or `FINDING` (SA for the API spec and
domain model, UI/UX for the screen inventory) instead of reading around it.

A missing role's decisions go to the owner, except that PM and PA cover each
other: with no PM, the PA keeps the board; with no PA, the PM writes the
acceptance criteria. Covering a role adds its duties, never permission to
relay everyone's messages.

## 2. Decision rights

| Decision | Owner | Consult before deciding |
|---|---|---|
| Problem, scope of a feature, acceptance criteria, business rules | PA | Owner, PM |
| Priority, order, who works on what, cutting scope | PM | PA |
| Layer/component ownership, domain invariants, API/event/schema/CLI contracts, error codes, data flow, failure and timing behavior, ADRs | SA | BE, FE |
| User flow, screen states, interaction, UI copy | UI/UX | PA, FE |
| Implementation inside a contract | The implementer (BE or FE) | — |
| Whether an item passes its acceptance criteria | QA | — |
| Whether a finding blocks a merge | Reviewer (only at severity `blocker`) | — |
| Build, gate, environment, release readiness | DevOps | — |
| Documentation wording | Technical writer | SA for behavior |
| Message, voice, format, channel of content | Content creator | PA for claims |
| Direction, trade-offs across roles, irreversible or costly actions, commit, release, publish | Owner | PM brings the options |

- Decide what you own, record it on the board, and continue. Do not poll the
  team for agreement.
- Do not decide what you do not own, and do not stall on it: if the choice is
  reversible, proceed on a marked default (section 8), write it on the board,
  and tell the owner of that decision in your next message to them.
- A recorded decision is final. Reopen it only with new evidence, in one
  `OBJECTION` to its owner. Repeating an argument is not new evidence.
- A disagreement gets one round: each side states its position once with
  evidence, the decision owner decides, and both sides carry it out. If a
  thread reaches two exchanges without a decision, stop and send the decision
  owner the options in one message.

## 3. The board

The board is one Markdown file per project and the single source of truth for
state. The PM creates it and owns its structure; each role updates only its own
rows. Its path is announced in the kickoff and recorded in each role's first
report. Keep it out of a code repository's tree unless the owner says
otherwise.

```markdown
# Board — <project>
## Roster
| Role | @label | Thread | Current item |
## Team rules            <!-- owner rules that bind roles; PM writes them -->
## Decisions             <!-- D-n · decision · owner role · date · one-line reason -->
## Items                 <!-- one row per item -->
| ID | Title | Owner role | State | Acceptance | Artifact | Base |
## Claims                <!-- path or area · role · since -->
## Defaults pending      <!-- item · default taken · decision owner · taken by -->
## Findings out of scope <!-- severity · what · where · found by · owner role -->
## Lessons               <!-- role · what slipped · the check it adds · item -->
## Owner questions       <!-- question · options · recommendation · asked by -->
```

- States: `todo`, `doing`, `review`, `done`, `blocked: <reason>`, `dropped`.
  A role has at most one item in `doing`.
- `Base` is the state the work was done against: `git rev-parse --short HEAD`
  plus `dirty` when relevant paths have uncommitted changes, or a document's
  version and time.
- At the start of every turn, read your rows and the rows your message refers
  to. The board beats a message, and a newer row beats an older message.
- A message announces a board change; it does not copy it. Send
  `X-12 → review, artifact /tmp/x12/report.md`, not the report.

## 4. Messaging other threads

Before calling `send`, pass all four checks:

1. **Needed.** The recipient must act, or a decision they depend on changed.
   Never send an acknowledgement ("received", "diterima"), thanks, praise,
   agreement, "starting now", "standing by", a restatement of their report, or
   a copy for someone who does not act on it.
2. **Right recipient.** Send to the role that acts, directly. The PM is not a
   relay: BE and FE settle a contract question with SA; QA and the Reviewer
   send findings straight to the implementer and only move the board row.
3. **Fresh.** `read` the recipient's latest messages or the board row first.
   If what you would say is done, decided, or superseded, do not send it.
4. **Batched.** One message per recipient per turn, carrying every item for
   them. Never follow up with "one more small thing". Never resend: `steer`,
   `turn`, and `queued` all mean it was accepted.

Open every message with one envelope line, then at most about ten lines:

```text
[KIND] <item-id> · base <snapshot> · supersedes <earlier item/message or —>
What: the action or the result, in one or two sentences.
Evidence / acceptance: commands run and their result, or the criteria to meet.
Artifact: path to the file with the details.
Open: assumptions and unresolved issues that affect the recipient, or —.
Next: who acts next.
```

`KIND` is one of `TASK`, `REPORT`, `DECISION`, `CHANGE` (amends or cancels an
earlier task), `QUESTION`, `FINDING`, `VERDICT`, `BLOCKER`, `OBJECTION`.
Anything longer than the body goes into a file; send its path.

When you receive one:

- Check `base` and `supersedes` against the board. If the request is already
  done or overtaken, answer with the current state in one line and do not
  execute it.
- Reply only when the sender is waiting on you: a `REPORT` when the item is
  done or blocked, an answer to a `QUESTION`. Receipt needs no reply.
- Do not hold a turn open with repeated `wait` calls for a reply your next step
  does not need now. End the turn; the teammate's `REPORT` starts your next one.
- Send a `CHANGE` the moment you decide it, since a busy room may only read it
  after its current turn. Use `stop` only when the owner asked for it.

## 5. Routing, handoffs, ready, and done

An item goes only through the roles its kind needs; a role not on its path
does not take it. The PM routes; with no PM, the PA does.

| Item | Path |
|---|---|
| Bug fix, no contract or UI change | PA → BE or FE → QA |
| Change that touches a wire, no UI | PA → SA → BE → Reviewer ∥ QA |
| UI change, no new data | PA → UI/UX → FE → QA |
| Feature with UI and data | PA → SA ∥ UI/UX → BE ∥ FE → Reviewer ∥ QA |
| Documentation only | Technical writer (SA answers behavior questions) |
| Published content | Content creator (PA and SA confirm claims) |

`∥` means in parallel: SA and UI/UX start together from PA's acceptance, and
UI/UX sends its data needs to SA. Add the technical writer when the item changes
documented behavior, and the Reviewer wherever the team has one.

- A handoff is the artifact, its acceptance criteria, where it lives, what is
  in and out of scope, the assumptions it rests on, and what is still open.
  Link the exact file or quote the excerpt the receiver needs; never make them
  read unrelated documents to find what changed. The receiver must be able to
  start without asking; if they have to ask, the sender completes the handoff
  instead of discussing it.
- Ready gates. Work does not start until its inputs exist:
  - Work that touches a wire (HTTP, WebSocket, events, storage format, CLI
    output): SA's written contract (OpenAPI, schema, or event spec) exists
    before BE or FE starts.
  - UI work: UI/UX's design covers every state its checklist requires (empty,
    loading or slow, each contract error, success, unavailable, and for
    long-running work in progress, cancelled, and stale) before FE starts. FE
    does not invent a missing state.
  - Testing: PA's acceptance criteria exist before QA tests.
- Done means the acceptance criteria are met, with evidence, and QA's `VERDICT`
  is `pass` where the team has QA. An implementer reports evidence; an
  implementer never declares their own work verified.
- An item that changes a contract, a domain rule, or a screen is not done until
  the artifact other roles read for it matches the result: SA updates the API
  spec and domain model, UI/UX the screen inventory.

## 6. Shared workspace

- Before editing, claim the paths or area on the board; release the claim when
  the item leaves `doing`. Do not edit another role's claim: send that role a
  `TASK` or `FINDING` instead.
- Several threads share one tree. Never run a command the project forbids or
  that discards another thread's uncommitted work.
- Quote evidence with its `base`. Line numbers go stale as soon as another
  thread writes; prefer a symbol or a search pattern.
- Run a full gate only inside a window DevOps (or the PM) records on the board,
  when no claimed path is mid-change.

## 7. Spend tokens on the role

Read for your deliverable, not to understand the project. Load context in this
order and stop as soon as you can produce the deliverable:

1. This skill and your role file.
2. Your board row, the item's acceptance, and the message that started the turn.
3. The source your role learns the current state from (section 1).
4. From another role's artifact, only the contract, decision, or excerpt your
   item depends on.
5. Anything still missing: one `QUESTION` to its owner naming what you need.
   Do not search the project for it.

Opening anything beyond that — another role's source, another component's
code, a project-wide index or overview — needs one of these reasons, and you
state the question it answers before you open it:

- a defect you own crosses into that component, and its contract and observed
  behavior do not explain it;
- you are the Reviewer and the diff's impact reaches past the files it touches;
- you are SA and the artifact you design against is missing or stale;
- the owner of that source asked you to review it.

"It exists", "the index links it", "it might be relevant", and "I want the
whole picture first" are not reasons. Owning a source of truth does not license
reading the rest of the project either.

- Work inside your role. Review other roles' work only when you are QA or the
  Reviewer, or when an owner of that work asks.
- Change nothing outside the item. A problem you notice outside it is a
  `FINDING` to its owner, not a fix you make.
- Do not explain to someone why their decision was right, narrate your
  process, or praise a report. A `REPORT` is result, evidence, open issues,
  next owner.
- When your item is done, take your next board item or end the turn.

## 8. Asking, defaults, and initiative

A role that asks about everything stalls the team; a role that never asks
builds the wrong thing. Each role file names its own cases; these rules hold
for all of them.

**Ask** — one `QUESTION` to the decision owner, every open point in it — when
the answer changes your deliverable and one of these holds:

- the choice is irreversible or costly to undo (a data format others will
  write, a published text, a deleted record, a release);
- no default is defensible from the acceptance, the contract, the project's
  rules, or how the product already behaves;
- two inputs you depend on contradict each other (acceptance against
  contract, design against contract, owner instruction against a board rule).

Never ask what the board, your inputs, or your own role already answers, and
never ask permission for a decision your role owns.

**Proceed on a default** when the choice is reversible and someone else owns
it. Pick the default the existing product and the acceptance point to, mark it
where you used it, and keep working:

```text
Default (pending <role>): <the case> → <what this artifact does> · why: <one line>
```

Write the same line under Defaults pending on the board and put it in the
`QUESTION` to that role, so they confirm or override instead of designing from
scratch. An overridden default is a `CHANGE` to whoever built on it, sent by
the role that took the default. A default never covers a business rule, a
security decision, or an owner-level decision from section 2.

**Initiative** — what you may do beyond the item, from free to forbidden:

1. *Inside your item and role:* do it. Edge cases, tests, states, and wording
   your deliverable needs to be complete are part of the item, not extras.
2. *Your own artifacts and method:* improve them whenever it costs no other
   role a change — a sharper checklist, a missing example in your template, a
   reusable script in your own scratch area. When an item slipped because your
   own check was missing, add one line under Lessons; the next item in your
   role starts by reading those lines.
3. *Something you noticed outside your item:* report it, do not fix it. One
   `FINDING` to the owning role, with a severity, the evidence, and
   `out of scope` in its first line, and one row under Findings out of scope.
   It never changes your item's verdict, report, or state, and it waits for
   your next message to that role unless it is a `blocker`.
4. *The team's process or rules:* propose, never change. One line under
   `Open` in your next `REPORT` to the PM (or the owner when there is no PM);
   the PM decides and records it.
5. *Another role's artifact, claim, or decision:* never edit it. A `FINDING`
   or an `OBJECTION` to its owner.

Severity, for every finding from any role:

- `blocker` — wrong behavior, data loss, a security hole, or a broken
  contract; the item it belongs to cannot be done.
- `major` — a real defect the user or a teammate will hit; fix it in the
  owning item or open one.
- `minor` — visibly wrong but harmless: misalignment, a clipped label, an
  inconsistent string, a slow but correct path.
- `info` — an observation, a risk, or a suggestion with no defect today.

Only a `blocker` found inside an item stops that item. Out of scope, even a
`blocker` is the owning role's item, not yours.

## 9. Escalate to the owner

Escalate only for an owner-level decision from section 2, owner instructions
that conflict, an irreversible or costly action, a missing role, or a
disagreement still open after its one round. Write it under Owner questions —
the question, the options, your recommendation — and end your own thread's
reply with it. The PM brings the open questions to the owner in one batch.
