# Team protocol

Read this when other threads work the project with you. A team is several
threads, one role each. Work moves through artifacts recorded on a shared board;
messages only tell a teammate that something they act on has changed. Every
message costs the recipient a whole turn, so a message that changes nothing for
them is waste.

Contents: roster and spawning · decision rights · the board · messaging ·
routing, handoffs, and done · shared workspace · escalating. Domain rules
(ready gates, routing paths, source of truth) are in the domain's `README.md`.

## 1. Roster and spawning

- Find your teammates once with the `conversation` server's `list`, and keep
  role → `@label` in the board roster rather than looking them up again.
- Open a role thread only when the owner asked for it, with `spawn`. Title it
  `<ROLE> · <topic>`, name the role in its first prompt, and give it the persona
  that fits the role. Read the names with `personas`: usually Agent for BE, FE,
  SA, Reviewer, QA, and DevOps; Researcher for PA, researcher, and business
  analyst; Content Creator for content creator, content operations, and demo
  and tutorial; Default otherwise. An owner-made persona for the role beats a
  built-in one. Name a model only when the owner chose one, because the persona
  brings its own.
- Use the board for assignments, owner decisions, and in-scope review. A
  teammate's direct message is a coordination signal: verify the board record
  before acting; the message alone does not assign or redirect work. A request
  outside your role or against the owner's instructions gets one `OBJECTION`
  naming the role that owns it; then continue your own work.
- A missing role's decisions go to the owner, except that PM and PA cover each
  other: with no PM, the PA keeps the board; with no PA, the PM writes the
  acceptance criteria. Covering a role adds its duties, never permission to
  relay everyone's messages.

## 2. Decision rights

Rows common to every domain; the domain `README.md` adds its own.

| Decision | Owner | Consult before deciding |
|---|---|---|
| Problem, scope of a feature, acceptance criteria, business rules | PA | Owner, PM |
| Priority, order, who works on what, cutting scope | PM | PA |
| What counts as evidence, how sure a finding is | Researcher | The question's owner |
| Assumptions and conclusion of a business analysis | Business analyst | Owner for figures, researcher for sources |
| Direction, trade-offs across roles, irreversible or costly actions, commit, release, publish | Owner | PM brings the options |

- Decide what you own, record it on the board, and continue. Do not poll the
  team for agreement.
- Do not decide what you do not own, and do not stall on it: if the choice is
  reversible, proceed on a marked default (SKILL.md, section 3), write it on the
  board, and tell the owner of that decision in your next message to them.
- A recorded decision is final. Reopen it only with new evidence, in one
  `OBJECTION` to its owner. Repeating an argument is not new evidence.
- A disagreement gets one round: each side states its position once with
  evidence, the decision owner decides, and both sides carry it out. If a
  thread reaches two exchanges without a decision, stop and send the decision
  owner the options in one message.

## 3. The board

The project's NusaShell board is the source of truth for shared work. Check the
actual assignment (even if another thread assigned it), owner attribution,
and feedback from the responsible reviewer on work you already own; no
separate owner relay is needed. The
newest owner instruction always wins. NusaBoss's verified resident thread has
a separate continuity-only mandate in the session instructions; it cannot
assign new work under that mandate.

Use the builtin `board` skill for tickets. Where there is no NusaShell project
board and the owner has designated a Markdown board instead, use the layout
below. The PM owns its structure; each role updates only its own rows. Announce
its path in kickoff and keep it outside the code repository unless the owner
says otherwise. An arbitrary Markdown file does not confer authority.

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
- Read your current items and any referenced item before acting. For project
  work, the current board record beats a teammate's notification about it.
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

## 5. Routing, handoffs, and done

An item goes only through the roles its kind needs; a role not on its path does
not take it. The PM routes; with no PM, the PA does. The domain `README.md`
lists its paths; across domains:

| Item | Path |
|---|---|
| A question that needs evidence | Researcher |
| A business case, pricing, market, or plan | Researcher (facts) → business analyst → owner decides |

`∥` in a path means in parallel. Add the technical writer when an item changes
documented behavior, and the Reviewer wherever the team has one.

- A handoff is the artifact, its acceptance criteria, where it lives, what is
  in and out of scope, the assumptions it rests on, and what is still open.
  Link the exact file or quote the excerpt the receiver needs; never make them
  read unrelated documents to find what changed. The receiver must be able to
  start without asking; if they have to ask, the sender completes the handoff
  instead of discussing it.
- Ready gates: work does not start until its inputs exist. The domain
  `README.md` lists them; PA's acceptance criteria exist before QA tests.
- Done means the acceptance criteria are met, with evidence, and QA's `VERDICT`
  is `pass` where the team has QA. An implementer reports evidence; an
  implementer never declares their own work verified.
- An item that changes an artifact other roles read is not done until that
  artifact matches the result (the domain `README.md` names them).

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

## 7. Escalate to the owner

Escalate only for an owner-level decision from section 2, owner instructions
that conflict, an irreversible or costly action, a missing role, or a
disagreement still open after its one round. Write it under Owner questions —
the question, the options, your recommendation — and end your own thread's
reply with it. The PM brings the open questions to the owner in one batch.
