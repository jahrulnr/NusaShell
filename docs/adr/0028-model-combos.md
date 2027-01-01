# ADR-0028: A model combo answers a turn with the first member that can

## Status

**Accepted — 2027-01-02.** In force for every setting that takes a chat model,
the turn jobs, and the one-shot text calls.

## Context

A thread runs one model. When that model is out of quota, down, or gone from its
provider's list, the turn fails. An owner who is travelling and writes to
NusaBoss from a chat app then has no way to reach anything: the fix is in
Settings, at a computer. A single fallback per feature would have to be built
again for each feature, and one fallback can fail for the same reason.

What exists covers one case only: a deleted provider or model falls back to the
Settings role, for a message the owner sent. A limit, an outage, or an agent
does not.

## Decision

1. **A combo is a named, ordered list of models.** A member is a provider model
   with its reasoning effort, or an ACP agent with its session options. A combo
   holds neither another combo nor a fusion. The same model is listed once.
2. **Three modes pick who starts.** *In order* starts with the first member,
   *taking turns* with the next one each turn, *random* with any. Whoever
   starts, the rest of the list stands behind it, in the listed order, wrapping
   round. Changing the model each turn gives up the provider's prompt cache, and
   the screen that offers the modes says so.
3. **The starter is chosen once per turn, and every turn chooses again.** A turn
   that fell back leaves nothing behind: the next one starts from the top. Steps
   inside a turn stay with the member that is serving.
4. **A combo is picked like a model.** Every place that stores a provider and a
   model stores `combo` and the combo's id: Settings roles, NusaBoss, channels,
   automations, either side of a fusion. Roles that are not a conversation with
   a model (embedding, rerank, transcription, media, vision, guard) refuse it.
5. **A thread names its combo and, apart from that, the member that served
   last.** The model shown, the costs, and the telemetry are that member's.
   Deleting a combo leaves the thread on it, as deleting a fusion leaves its
   lead.

### One turn

```
pick the starter ── can it run here? ── no ──► next member (reason noted)
      │ yes
      ▼
   run it ── answered ──► done; the next turn starts over
      │ failed
      ▼
is the fault this member's? ── no ──► the turn ends as it does today
      │ yes
      ▼
next member that can run here ── none ──► one plain message: nobody answered
      │
      ▼
write one line in the thread: who stepped aside, why, who answers
run it on the thread as it now stands
```

The next member continues from the stored history. Every finished tool call is
in it with its result, so **no tool runs twice**. A call that was cut is recorded
as interrupted; the next model decides what to do about it.

### When the next member takes over

| What happened | Next member? |
| --- | --- |
| Rate limit, quota or credit used up | Yes, at once. The wait the provider asks for is not waited. |
| Server error, connection failure, timeout | Yes, after one quick retry of a server error. A hosted model that sends nothing for 45 seconds counts as timed out. |
| Credential refused, sign-in lapsed | Yes. Other members of the same provider are passed over too. |
| Model or provider deleted, agent removed | Yes |
| The provider refuses the request, or blocks the answer | Yes |
| History too long for the model | Yes; see "Members that differ" |
| The reply broke off after some text | Yes. The cut text stays in the thread, marked as interrupted, and the next model is told to answer in full. |
| The owner pressed Stop, or the server is restarting | No |
| This computer is offline | No: every hosted member would fail. The turn waits as it does today, unless a member on this computer is left. |
| Storage, a hook that blocked the message, the tool-call limit | No |

The last member left gets the ordinary retries and waits, since nobody stands
behind it.

### In a chat

Text that streamed from a member that then failed is dropped before it reaches
the chat, so nothing is sent twice. When nobody answered, the person gets one
sentence. Which models were asked, and what they said, stays in the web UI.

### Where a member may run

One function answers for a place and a member. The picker, a save, the start of
a turn, and every switch ask it. The place is described by what it can do, not
by its name: an environment that cannot run agents is enough.

| Place | Provider model | ACP agent |
| --- | --- | --- |
| This computer | runs | runs |
| SSH machine, Docker machine | runs | skipped |
| Project with local models only (ADR-0021) | a model on this computer runs, any other is skipped | skipped |
| Chat whose contact may not use agents | runs | skipped |
| Sandboxed automation | runs | skipped |
| Fusion side | as its thread's place | as its thread's place |
| Heartbeat, NusaBoss | runs | runs |
| Utility tasks (titles and the like) | runs | runs, as a one-off session |

A combo with nobody left in a place cannot be picked there, and the picker says
why. A place that changes later — a thread moves to an SSH machine, a member is
edited into an agent — is met at the next turn: the member is skipped, or the
turn is refused with the same sentence. A combo never widens what a place
allows; the ADR-0021 gate still stands at the model port.

### Members that differ

- **Images.** When the new message carries an image, members that take images are
  asked before members that do not.
- **Context.** A member whose window the thread has outgrown is asked last. When
  it is its turn, it compacts the thread first. The history is not kept small for
  the sake of the smallest member: that would cost every ordinary turn.
- **Tools.** The tool list is the thread's. An agent brings its own and gets
  NusaShell's through MCP, as it does today.
- **Effort and session options** belong to the member. A thread on a combo takes
  no effort pick of its own.

### Agents as members

An agent keeps its own session, so the turns other members served are missing
from it. The thread remembers the session of an agent it stepped away from, and
up to which message that agent had read. When the agent's turn comes again it
gets the messages it missed, what an earlier member did in the same turn
included. Without this, a combo that falls back to an agent every turn would
open a session and pay for the recap every time.

### One behaviour with the existing fallback

The line in the thread, and the record behind it, are the ones the missing
provider fallback already writes, with the combo and the members passed over
added. When every member of a combo has been deleted, the thread is a thread
whose model is gone, and the existing rule applies. The Settings role never
steps in for a combo whose members are there but failing.

### Deleting

A combo that a Settings role uses cannot be deleted; the answer names the
roles. Threads keep the member that served last. An automation or a fusion side
whose combo is gone fails with a message that says so, like one whose model is
gone.

## Consequences

- A turn can cost up to one failed call per member before it is answered.
- Order is the owner's: a cheap member first is asked first, whatever it is good
  at. NusaShell does not judge members.
- Counting turns for *taking turns* lives in memory. A restart starts the list
  over, which nobody can notice.

## Rejected

- **A fallback list on each role.** It answers the same question once per feature
  and differs between them.
- **Remembering a dead member for a while.** The owner asked that every turn
  starts from the first. A failed first call costs about a second.
- **Choosing per request.** Two models would alternate inside one tool loop, each
  paying for the whole prompt again.
- **Weighted, cost-based, or fastest-first modes.** Not asked for, and each needs
  numbers NusaShell would have to guess.
- **A fusion as a member.** A fusion is two threads working together. Swapping one
  out in the middle of a turn has no clear meaning yet.
