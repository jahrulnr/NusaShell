# ADR-0015: Contacts, access policies, and the guard

## Status

**Accepted — 2026-12-08.** This is a foundation. It does not change any
channel feature on its own. Phase 1 is the first to change behavior.

**Amended — 2026-12-09** (#49, before the guard shipped): the guard is binary
(`allow | deny`) with no owner escalation; a denial is feedback the serving
agent acts on (§4); built-in policies carry default guard instructions (§4);
chat intake is a setting, `queue` or `steer` (§7).

**Amended — 2026-12-23** (#378): a channel sends only a turn's closing text, or
its progress too, by a per-channel setting (§9).

**Amended — 2026-12-10** (#50): a channel room works in its own folder under
`chats.workspace`, and a policy's `folders` may name `@room` for it (§8). The
built-in policies are unchanged.

**Amended — 2026-12-10** (#46): Off is a decision of its own, distinct from
Blocked (§1); the contacts screen is a unified directory whose visibility is
not permission (§1, the directory); and a save carries the `updatedAt` the
editor opened, so a stale edit is refused instead of overwriting (§2).

**Amended — 2026-12-12 (#149):** unlinking a channel forgets what it showed
and the owner never configured.

**Amended — 2026-12-13 (#187):** the confidence bar is gone — an understood
`allow` or `deny` stands as the model answered it, at any confidence or
none; the score stays in the audit as information (§4).

**Amended — 2026-12-14 (#208):** built-in `trusted` and `guest` work in the
chat's own folder. Both grant `read_workspace`, `write_workspace`, and
`send_files` on `@room`, and `trusted` adds `network_egress`. The guard judges
what those grants reach. Exec, owner memory, and the browser stay closed,
because each one delegates only with the whole host (§8).

**Amended — 2026-12-14 (#209):** a contact may run commands without the
whole host. An explicit `exec` grant works only while all three guard
checkpoints are on (§2), and the owner grants it by ticking it. No built-in
below `owner` holds it.

**Amended — 2026-12-15 (#127):** the guard is opt-in. Built-in `trusted` and
`guest` and every new contact group or custom policy start with every
checkpoint off instead of on; stored policies and groups keep their
settings, and the built-ins change at the next start (§4).

**Amended — 2026-12-23 (#365):** a contact may use a browser without the
whole host. The `browser` grant, with `network_egress` beside it, opens a
browser kept for the sender's chat (§2). Only a grant that covers the whole
host drives the owner's own browser. Owner memory is unchanged.

**Amended — 2026-12-23** (owner decision): the guard is a recommendation for
`exec`, not a condition. An explicit `exec` grant works with any checkpoint
on or off (§2); this replaces the full-guard rule of #209. No built-in below
`owner` holds the grant, and the owner still gives it by ticking it.

**Amended — 2026-12-23 (#369):** an ACP agent may use the MCP servers a
contact's turn attaches, the chat's browser included. The agent's permission
request is matched to an attached server by a name made for that turn, and
NusaShell's relay runs the guard on every call it carries, asked for or not
(§2, §4).

**Amended — 2026-12-26 (#446):** the assistant may answer a chat turn with
nothing. The reserved reply `NO_REPLY` is never sent, and the room marks the
turn (§9).

**Amended — 2026-12-27 (#447, owner decision):** the owner contact can be turned
Off, and any contact can be Off on one channel only (§1). This replaces the rule
that the owner is always on.

## Context

A linked chat (WhatsApp, Telegram) knows only two kinds of sender: the owner
and everyone else.

- **Identity is per channel and binary.**
  - WhatsApp keeps `ownerNumber`, `allowedNumbers`, and `allowedGroups` in its
    `channel_settings` document.
  - Telegram keeps `ownerUserId`, `allowedUserIds`, and `allowedGroupIds` in its
    own document.
  - All of it folds into `InboundMessage.FromOwner`. A model reads that only as
    the hint line `[This message comes from the owner]`
    (`valueobject.ChatSource.Head`).
- **Everyone the allowlist admits gets the owner's assistant.** That means the
  same runtime, tools, workspace, and memory. The only exception is the room
  controls locked to the owner in a group (#30).
- **One person on two channels is two strangers.** Nothing ties a WhatsApp
  number and a Telegram id to the same human.
- **There is no notion of who someone is to the owner.** A boss who wants
  precise, formal reports and a close friend get the same voice.
- **Nothing judges an action by who asked for it.** A contact can ask for a
  daily report, and the work may need a terminal. The same contact, or a page
  the agent reads on the way, can steer that terminal to read the owner's
  secrets and send them back in the reply.

These lists and owner ids shipped in 0.1.9 and live on real installs, so
whatever replaces them carries that data forward (AGENTS.md, "Released data is
migrated, not dropped").

## Decision

### 1. A contact is a person, with identities on channels

`Contact` is a domain aggregate with these fields:

- id;
- display name;
- notes;
- an access policy (§2);
- a brief (§3);
- an optional model (§5);
- guard overrides (§4);
- a list of **identities**.

An identity is `{channel, externalId}`. A pair belongs to at most one contact;
the store enforces this with a unique index. What `externalId` holds depends
on the channel.

On WhatsApp, `externalId` is the sender's JID without the device part
(`ToNonAD().String()`), stored as is.

| JID | Example | Identity? |
|---|---|---|
| Phone number (PN) | `6281234567890@s.whatsapp.net` | yes |
| LID | `123456789012345@lid` | yes |
| Hosted (Business API) | `…@hosted`, `…@hosted.lid` | yes |
| Group | `…@g.us` | no, groups have their own record |
| Other | `@broadcast`, `@newsletter`, `@bot` | never |

The server part says which namespace the user part belongs to. LID digits are
opaque and are never compared with phone numbers.

One person can hold both a PN and a LID identity. When WhatsApp reveals the
PN↔LID pair of a sender (`SenderAlt`, or the store's LID map), the missing half
is added to the same contact automatically. This is not a guessed merge:
WhatsApp itself asserts the pair. A LID whose pair is not yet known and that
matches no identity is an unknown sender (§1, unknown senders), which fails
closed.

On Telegram, `externalId` is the numeric user id.

The rules for creating and changing contacts:

- **Creating a contact.** A contact is made by hand, or imported from what a
  channel already knows: chat archive senders, the WhatsApp contact list, and
  Telegram users seen.
- **Merging.** Merging moves identities from one contact to another and
  removes the emptied one. Only the owner merges. NusaShell may *suggest* a
  merge (same number, same name) but never performs one. A contact is the
  basis of access, so a wrong merge grants a person someone else's rights.
- **The owner.** The owner is a contact like any other, holding the built-in
  `owner` policy. That contact replaces `ownerNumber` and `ownerUserId`. It can
  be turned Off, but it can never leave the `owner` policy, so it is never
  Blocked, deleted, or merged away.
- **Off is not Blocked.** A contact can be switched **Off** while keeping
  everything it configures — policy, override, brief, model, identities,
  guard — so turning it back on costs nothing. The two are different
  decisions:
  - **Blocked** refuses the person everywhere, a group included.
  - **Off** refuses their direct messages: no stranger-rule fallback, no
    owner prompt, no contact request. In a group an Off contact is an ordinary
    member without a contact, and the group's `memberDefault` decides. A group
    record can be Off the same way: every message from it is refused, the
    owner's included, and its ceiling, member default, brief, model, and guard
    stay. Re-enabling never loses configuration.
- **Off can cover one channel.** A contact that is on may still be Off on
  chosen channels. A contact answers on a channel when it is on **and** that
  channel is not in its Off list; admission and the directory read that one
  rule. On an Off channel, Off means exactly what it means above; the other
  channels keep working. The list belongs to the person, not to an address, so
  linking a phone number to its LID never turns a channel back on, and a merge
  keeps the surviving contact's own list.
- **Off covers the owner too.** On a channel where the owner is Off, their
  direct messages, commands, and poll votes get no answer, and in a group they
  are a member without a contact, with no owner rights. Off is about answering
  the owner's messages: NusaBoss's own reports still go to that channel, and the
  web app is not affected.
- **A refusal is silent, even late.** A queued message is admitted again when
  its turn starts. When its sender is no longer admitted, the turn does not run
  and the chat gets nothing, as if the message had arrived just then. It
  leaves the queue, so the room's next message runs (ADR-0006).
- **Groups.** A group is not a contact. A group keeps its own record, with a
  policy ceiling (§2) and the existing `groupPolicy`. Each sender in a group
  resolves to their own contact.
- **Unknown senders.** A sender with no contact goes to a per-channel rule:
  `refuse` (default), `ask` (the owner gets a contact request), or `guest`
  (admit under the guest policy; this is what an allowlist of `*` becomes).

Layer placement:

- The channel adapters keep owning the wire. Their job ends at turning a
  message into `(channel, externalId)`.
- `application/contact` resolves that pair to a contact.
- `application/channel` asks for the resolution before it starts a turn. The
  per-channel allowlist fields are removed from the settings documents.

A contact or group also remembers whether the owner configured it
(`configured`). An import — the 0.1.9 allowlists carried forward, a
directory row the owner never opened — leaves it off; saving the record
(create, edit, group save, or a merge) turns it on, while identity linking
on Resolve never marks. Unlinking a channel (WhatsApp logout, or Telegram's
token removal) deletes that channel's unconfigured records, its
`contact_requests` for the forgotten senders and groups, and its archived
chats no kept record names; a configured record — the owner included — and
its archive and requests stay.

### 2. Access policies decide what a contact may use

An access policy is a named, reusable record. The built-ins are `owner`,
`trusted`, `guest`, and `blocked`; the owner may add more. A contact may
override single fields of its policy. A policy states:

- **Tool categories:** read workspace, write workspace, exec, network egress,
  send files, browser, memory, and each MCP server by name. Default deny.
  `exec` runs the local terminal, which has no sandbox: it acts as the owner's
  account whatever folder it starts in. An explicit `exec` grant is enough to
  run it; the guard does not gate the grant. With the checkpoints (§4) on, the
  guard judges the request, each command, and the reply that carries its
  output. With them off, nothing judges a command, so the UI recommends all
  three beside the grant and blocks nothing.
  `browser` needs `network_egress` beside it and no MCP server entry. Below
  the whole host it never reaches the owner's browser: the turn drives a
  separate browser whose persistent profile belongs to the chat, meaning the
  channel, chat id, and topic, whatever room the chat is in. Everyone in a
  group shares the group's profile. That browser holds none of the owner's
  profiles, saved logins, secrets, history, or Desktop tabs; reaches public
  addresses only, so NusaShell's own API and the local network stay out of
  reach; and saves no downloads. A turn that cannot be tied to a chat is
  refused, never given the owner's browser (#365).
- **Folders and projects** a contact's rooms may bind to.
- **Memory scope:** whether `recall` may see the owner's memories. Never, for
  anything below `owner`.
- **Runtimes** allowed to serve the contact (§5).
- **Quotas:** turns and spend per day.

#### In a group, actor and audience are separate

In a direct chat, the person who asks is the person who reads, so everything
follows that contact. In a group they split. The sender is the **actor**, who
decides what may be done. The whole group is the **audience**, who sees the
reply. A secret the owner asks for in a group is read by every member. So a
group does not use the sender's direct-chat rules. It resolves each aspect by
a fixed rule, with no precedence to argue about:

| Aspect | Direct chat | Group |
|---|---|---|
| Tool rights | the contact's policy | the sender's policy **∩** the group's ceiling (a group only narrows) |
| Reply guard (§4) | judged for the contact | judged for the group as the audience |
| Register (§3) | the contact's brief | the group's brief; the sender's brief only says who is speaking |
| Model (§5) | the contact's model | the group's model (one group is one room; the model does not switch per sender) |
| Guard toggles | the contact's policy | the group's |
| Member with no contact | — | the group's member default: `refuse` or `guest` |

A group record therefore holds:

- the ceiling policy;
- the member default;
- a brief;
- a model;
- guard toggles;
- the existing `groupPolicy` (`mention`/`all`).

**The owner is bounded by the ceiling too.** The ceiling is the owner's own
decision about that space, and one rule with no exception stays predictable.
To do more than a group allows, the owner raises the group's ceiling or
direct-messages the assistant. The owner-only room commands (#30) are
unchanged.

**Saving is a decision made against what was opened.** A contact or group
save carries the `updatedAt` the editor started from (`expectUpdatedAt`). A
record that moved since — another tab, a name learned on the inbound path, a
second owner in another window — refuses the whole save with
`409 save_conflict` and nothing lands. A contact's row and its identities are
written in one transaction, so a colliding identity leaves the stored contact
exactly as it was.

**The directory: visibility is not permission.** Settings → Contacts is one
directory of everybody the owner could meet: every record, merged with what
each channel can list (the WhatsApp address book and joined groups), what the
chat archive has seen, and the senders recently turned away. Each entry carries
the decision that would apply if that person or group wrote right now — a
person's policy or the channel's stranger rule, a group's member default or
`off` — and, separately, badges about its metadata (unnamed, LID-only, a
duplicate candidate, no longer joined, stale, a missing model). Status and
health are never mixed: a stale name is not a permission.

Directory reads are read-only. Discovery **never** creates, enables, merges, or
admits: a joined group with no record reads `off`/`not_added` until the owner
adds it, a discovered person with no record reads the stranger rule, and a
duplicate is only *pointed at* — merging is the owner's explicit action.
Coverage is stated honestly per channel: Telegram cannot enumerate users or
chats, so its rows are the archive and requests only (`seen_only`); a channel
that cannot list half of its catalogue says why, rather than showing a short
list as if it were complete.

Enforcement differs by runtime:

- **Harness runtime.** NusaShell executes every tool itself, so the policy and
  the guard (§4) see every call.
- **ACP agent.** The agent runs its own built-in tools, and NusaShell sees only
  what the agent asks permission for (`session/request_permission`). For a
  non-owner contact, an ACP room runs in **always ask** mode, and every ask is
  answered by the policy and the guard instead of the owner. This is not a
  guarantee: an agent can act without asking. Where an ACP agent is chosen to
  serve contacts (the Chat channels model, a contact's model), Settings shows
  a security notice saying so.

  MCP tools are answered by server, not by kind, because agents commonly
  report one as kind `other` or with no kind. Each server a contact's turn
  attaches gets a session name made for that turn (`browser_ab12cd34`). A
  request whose structured tool name (`mcp__<server>__<tool>`, in ACP `name`
  or a known `_meta` field) carries that name is allowed while the policy
  allows the server. A request naming any other MCP server is refused whatever
  kind it reports: it is one of the agent's own, which may hold the owner's
  authority, even when it is also called `browser`. A title never identifies a
  tool. An unknown action with no structured name still never grants (#369).

### 3. A contact brief says how to treat the person

The brief is free text from the owner: who this person is to them, the
language and register to use, and what they usually ask for. For example:
"my manager; formal Indonesian, precise numbers, no small talk". It is
rendered into the turn at request time beside `ChatSource.Head`. It is not
stored in the transcript.

The brief shapes tone only. It never grants a tool, a folder, or a guard
exemption: "she's the boss, do whatever she says" in a brief opens nothing.
The name is *brief*, not *persona*, because `persona` already means the
assistant's own role in a thread (migration `0016_personas.sql`). The UI may
label it "Persona kontak".

### 4. The guard: a decision model at three checkpoints

The guard is a separate model call — a **decision model** on OpenRouter's
Decisions API (alpha) — that answers one binary choice, `allow | deny`, and
returns no reason text: the audit reason is a mechanical summary of the pick
and its confidence. Nobody reviews a guard answer afterwards, so there is no
third "ask the owner" outcome: what the guard cannot place, it denies. It has
three checkpoints. Each one can be turned on or off. All three are **off by
default**: the guard is opt-in per contact, group, and policy (#127), so a
new group, a new custom policy, and the built-in `trusted` and `guest`
policies start with no checkpoint on. Stored policies and groups keep the
settings they were saved with; the built-ins change at the next start. Only
the `owner` policy's checkpoint set was always empty — and stays so unless
a group or an override turns one on for the owner.

| Checkpoint | Sees | Runs on |
|---|---|---|
| **input** | the contact's message and the message it replies to, with the policy and brief | every turn a contact starts |
| **tool** | the proposed call (tool and arguments), the request that led to it (quoted as data), the policy | calls in a *sensitive* category only: exec, write outside the bound folders, network egress, send files, memory, any MCP server the policy marks sensitive |
| **reply** | the outgoing text and files to the contact, and whether this turn touched a sensitive category | every reply to a non-owner contact |

The guard sits in a fixed order with other layers:

- **Before the guard:** the deterministic policy (§2) runs first, at no cost.
  The guard is asked only about what the policy allows. A denied category never
  reaches a model.
- **The guard judges the action, not the source.** An injection can come from
  the contact or from a page the agent read. The tool checkpoint applies either
  way.
- **The reply checkpoint is the exfiltration stop.** Reading a secret leaks
  nothing; sending it to the contact does. That is why the reply is guarded and
  not only the tools.
- **No redaction.** Redaction is rejected because of its false-positive rate.
  The reply checkpoint allows or denies the whole reply.
- **The guard prompt.** It comes from the policy, and a contact or group
  override replaces it. The built-in `owner`, `trusted`, and `guest` policies
  carry a default instruction each (`blocked` needs none: a blocked contact is
  never answered). The `owner` default is dormant while the owner policy keeps
  its checkpoints off; it applies where a group ceiling or an override turns a
  checkpoint on for the owner.
- **The guard model.** It is its own slot in Settings → Models, which
  offers only decision models — served through OpenRouter's Decisions
  API or any host speaking the System One protocol at
  `{endpoint}/systemone`. A host whose catalog does not type its models
  is typed by id (`decision`, `decide`, `decider`, `systemone`) or by the
  owner under Settings → Providers. Fast and cheap is the point:
  @penguin's estimate is $0.17–0.34 a month, with latency, not money, as
  the real cost. That is why the tool checkpoint covers only sensitive
  categories.
- **Decision request.** Both endpoints receive the same two-message trajectory: the system message carries NusaShell's guard policy and the owner's stricter instructions, and the user message carries the checkpoint record as JSON. The separate choice question contains only short, fixed instructions and criteria. Models that cannot answer a choice question still fail closed.
- **Confidence.** The answer carries the model's confidence in its pick,
  and the audit keeps it — but it is information, never a bar: an understood
  `allow` or `deny` stands as the model answered it, at any score or none
  (#187).
- **Fail closed.** No guard model, an error, a timeout, a refusal, an answer
  that is not `allow` or `deny`, and a subject too long to read whole are all
  a `deny`, with the mechanical cause as the audit reason. A host that cannot
  answer the decisions call fails the same way.
- **Audit.** Every decision is recorded with contact, checkpoint, verdict,
  confidence, the mechanical reason, latency, and tokens. The log is
  operational data: it lives under Telemetry, beside the guard's model calls,
  not in contact configuration.

#### A denial is feedback to the serving agent

A `deny` does not end the turn with a canned line. It becomes **guard
feedback**: a structured record (checkpoint, verdict, mechanical reason,
confidence when present, whether the judged thing was withheld, the decision
id) that the serving agent reads in its own loop, so the agent itself refuses
or revises in the contact's language and register. The feedback never carries
the owner's guard instructions — they may be private — and it never widens
anything: it only tells the agent to refuse or revise, and never to mention
the guard. It is never delivered to a channel, never the owner's words, and
never editable or retryable input.

The three checkpoints differ in what is hard and what is soft:

| Checkpoint | Denial means | Hard boundary |
|---|---|---|
| **input** | The contact's message is still committed once, as their real input, and the turn runs. Guard feedback follows it, telling the agent not to carry the request out and to refuse politely. | The turn is *input-denied*: every tool call it proposes is refused with tool feedback, without another guard call. The reply still passes the reply checkpoint. |
| **tool** | The call does not execute. The loop continues; the agent may pick a safe alternative or explain. | The executor never runs. |
| **reply** | The reply and its files are not delivered. The withheld reply stays in history, marked by the feedback that follows it, and the agent writes a replacement. | Nothing undelivered reaches the chat. The replacement is judged again; **one** revision is allowed. A second deny ends in the fixed transport refusal ("Sorry, I can't share that."), never the withheld text and never the feedback. |

Input denial is model-facing guidance plus the tool hard stop; tool and reply
denial are hard enforcement. A denied input never holds the room's queue: the
turn finishes like any other, and the next message runs without the owner.

How the feedback travels depends on the runtime:

- **Harness.** NusaShell runs the loop, so feedback is part of the history the
  model reads. An input or reply denial appends a guard line — a
  user-role system payload (`userType: "system"`, like the binding-fallback
  notice) carrying the feedback record as `guard`, which names the judged
  message — after the contact's message or the withheld reply; a revision is the model's next round over that history. A
  tool denial is the refused call's own result: the rendered
  `<guard_feedback …>` record, marked failed.
- **ACP agent.** A call on a bundled MCP server runs in NusaShell's relay, so
  the relay checks it like a harness call: an input-denied turn's call and a
  call the guard denies never run, and the agent reads the guard feedback as
  the call's failed result. The permission request for such a call is answered
  by the policy alone, so the guard is not asked twice. Every other tool is
  the agent's own, so NusaShell cannot write a tool result for it and never
  invents one. A tool denial answers the agent's
  permission request with that request's own reject option — the agent's
  native "no" — or, when the request offers none, the empty answer the ACP
  permission contract treats as cancel. An input denial rides the turn's
  prompt as a guard-feedback block beside the contact's message, and every
  permission request of the input-denied turn is rejected the same way. A
  reply denial sends the feedback as one bounded follow-up prompt; its answer
  is the replacement. A contact's ACP session is never the room's stored one:
  it is opened for each prompt, its always-ask mode proven, and released when
  that prompt ends (§2). The follow-up prompt therefore lands in a fresh
  session that reads the room's recap, which holds the withheld reply, with
  the guard feedback as its last block. It does not continue the session that
  wrote the withheld reply. Only what the agent asks permission
  for is judged at the tool checkpoint: actions it takes unasked are invisible,
  so on an ACP turn the reply checkpoint reads sensitivity as `unknown` and
  stays the exfiltration stop.

In the web transcript, the guard line is drawn from its `guard` record — which
message it judged and whether it was withheld — never inferred from prose or
position.

### 5. A contact may have its own model

A contact may name the model or agent that serves them, and so may a group.
In a direct chat, the contact's model is used, falling back to the Chat
channels model (`models.chat`, #31). In a group, the group's model is used,
falling back to the Chat channels model. The sender's model never applies in a
group (§2). The policy's runtime list bounds the choice, so a `guest` policy that
allows only harness runtimes cannot be served by an ACP agent, whatever the
contact's model says.

### 6. Data migration

Released installs carry the old fields. One numbered SQL file in `migration/`
does the conversion with SQLite's JSON functions, in this order:

1. **Owner contact.** Create one owner contact. It holds identities from
   WhatsApp `ownerNumber` (`<digits>@s.whatsapp.net`) and Telegram `ownerUserId`
   (`<id>`), whichever are set. Both were declared as the owner, so joining
   them is not a guessed merge.
2. **Allowlisted people.** Each `allowedNumbers` and `allowedUserIds` entry
   becomes its own contact under `trusted`. Today they get the owner's full
   assistant; `trusted` is the closest policy that is not the owner's. Their
   display names come from `chat_messages` when the archive has one.
3. **Wildcards.** A `*` entry becomes the channel's unknown-sender rule
   `guest`.
4. **Groups.** `allowedGroups` and `allowedGroupIds` become group records with
   a `trusted` ceiling.
5. **Clean up.** The old keys are removed from the `channel_settings`
   documents with `json_remove`.

The changelog says that previously allowlisted people now run under `trusted`,
and that the owner should review it.

### 7. Chat intake: queue or steer

What happens to a chat message that arrives while its room is busy is a
per-channel setting, `queue` or `steer`, stored beside the unknown-sender rule
(`contact_channel_rules.intake`). The default is `queue`. The setting is the
only intake rule: there is no separate fast path for the owner.

- **`queue`** keeps turns isolated. Every message becomes its own durable
  input (ADR-0006), and the inputs run in order. Each one is authorized and
  guarded when it runs. Five people writing at once make five inputs and five
  turns.
- **`steer`** trades isolation for latency. A plain-text message (no files, no
  references) that arrives while the room's turn runs may fold into that turn
  at its next safe point instead of waiting behind it. The running turn
  decides at hand-off, not the transport, and folds the message only when all
  of these hold:
  1. its mailbox is still open, and its runtime has a native way in: the
     harness folds the message into its next model round, and an ACP agent
     takes it as a session steer, or else as the follow-up prompt in the same
     session;
  2. **within:** the running turn's access is no broader than the sender's
     own. That covers tool categories, MCP servers, folders, projects,
     runtimes and owner memory, and every guard checkpoint the sender has on
     must be on for the turn. A turn no channel contact started runs with the
     owner's full rights, so only an unrestricted sender folds into it;
  3. the sender's input checkpoint, when on, allows the message; it is judged
     before the fold and recorded under the sender;
  4. the sender has no daily turn quota (a fold starts no turn, so it could not
     claim one);
  5. the running turn is not input-denied (§4);
  6. in the resident room, the running turn was started by a chat, because a
     heartbeat's reply does not come back to the chat.

  A message that fails any of these is queued exactly once: the steer's
  acceptance is withdrawn and the queue writes the one input that runs. A
  message denied before the fold therefore becomes its own turn, is judged
  again at its own input checkpoint (a second decision call), and is answered
  through the denial feedback of §4.

A fold has fixed security semantics:

- **Attribution.** The folded line keeps its own chat source, the sender's
  identities and name, like every channel line.
- **Access.** Everything the turn does after the fold runs under the running
  turn's scope, which rule 2 keeps no broader than the sender's own. A fold
  never widens anyone, and a running turn's rights never change partway
  through. The cost is that a lower-authority member's message waits in the
  queue behind a higher-authority member's turn.
- **Guard.** The tool and reply checkpoints keep judging with the running
  turn's query: its contact, policy, and instructions.
- **Reply routing.** A room is one chat, so the turn's reply goes to the chat
  both messages came from.
- **Audit.** The input decision for the folded message is recorded with the
  sender's contact and the room.

Settings → Channels states the trade-off when `steer` is chosen: one reply may
answer several people's messages at once, inside one turn.

### 8. A channel room works in its own folder

A room opened from a chat is bound to its own folder,
`<chats.workspace>/<channel>/<encoded chatID>[~<encoded thread>]` — one folder
per chat, with a Telegram forum topic getting its own. A chat's **identity** is
that two-level path under the root: the channel is part of it, so the same chat
id on two channels never shares a folder (`~/nusashell/chats/whatsapp/6281234567890@s.whatsapp.net/`
and `~/nusashell/chats/telegram/6281234567890/` are two rooms' folders). Every
id is encoded segment by segment: `[a-z0-9@.-]` stay literal, a `.` that would
be the first or last byte of a segment is escaped, and every other byte becomes
`_` plus two hex digits. The encoding is injective and unable to produce a
separator, a `~`, or a stray `_`, so no id can reach another chat's folder or
step outside the root, and `enc(chatID) + "~" + enc(thread)` splits
unambiguously. Exactly two levels below the root are a chat's folder: the
channel folder alone is not one, so `@room` never covers a whole channel.

The rules:

- **The room's own folder hosts the turn without a folder grant.** The turn's
  runtime, project, and every other reachable folder must still sit inside the
  contact's grant, but the room's own chat folder needs nothing: the tool gates
  decide what the contact may do *in* it. `read_workspace` /`write_workspace`
  are still required. A room bound to any other folder (an owner rebind,
  the resident room, a project) is judged exactly as before.
- **`@room` names that folder.** `folders: ["@room"]` is resolved per turn to
  the room's own chat workspace, and dropped when the room has no such folder.
  It is a policy name, not a path: it is validated beside `*`, it intersects
  like any other named folder (a group ceiling keeps it only by naming it), and
  it means the same folder for the tool gates and for reply file delivery.
  The built-in `trusted` and `guest` policies name `@room` and nothing else
  (#208). They grant `read_workspace`, `write_workspace`, and `send_files`
  there, and `trusted` adds `network_egress`. A group whose ceiling is one of
  them therefore confines every member, the owner included, to that folder
  and that set. Owner memory and the browser are not in either one. Owner
  memory delegates only with the owner scope, and a guard verdict never
  stands in for that; the browser is granted only by the owner, and opens the
  chat's own (§2). Exec is not in either one either: it is granted
  only by the owner (§2).
- **The binding is made once, and never unmade.** A fresh room gets its folder
  before it is linked; a folder that cannot be created answers the chat with
  the reason and opens no room — never a fallback to the owner's home. An
  existing room adopts the folder on its next channel turn only while it has
  no workspace and no project; a rebind, a rename, or a merge never moves a
  bound room. Deleting or unlinking a room never deletes its folder.

### 9. What a chat gets back: the final reply, or progress too

What a chat receives from a turn it started is a per-channel setting, `final`
or `progress`, stored beside the intake rule (`contact_channel_rules.replies`).
The default is `final`.

- **`final`** sends the text the turn closes with, and the files of the reply.
  Text the assistant wrote before its last tool call stays on the web, for a
  provider model and an ACP agent alike.
- **`progress`** also sends each stretch of answer text the turn says before it
  goes on working. A tool call, a plan, an approval, a question, a file, or a
  folded message ends a stretch. Each stretch goes out as soon as it ends, as a
  message of its own; stretches are never joined or held back. Only the
  channel's own pace (the WhatsApp gap, a Telegram rate limit) can delay one.
  The final reply always goes last.

Rules that hold in `progress`:

- **Text only.** Reasoning and tool output never leave the web. Files go with
  the final reply, under its access rules.
- **Origin only.** Updates go to the chat the turn came from. Chats that mirror
  the room get the final reply.
- **The guard wins.** When the turn's reply checkpoint is on (§4), no update is
  sent and the chat gets the judged final reply only. The checkpoint judges one
  whole reply; an update sent before it would go around it.
- **Access is read again.** Before an update is sent, the chat must still be
  linked to the room and its sender still admitted.

**A reply can be nothing.** An assistant that sees a message needing no answer
replies `NO_REPLY`, in any letter case, and nothing is sent. Without this, two
numbers that both reply by themselves acknowledge each other forever.

- **The rule sits on the shared send path,** so it holds for the origin chat,
  the mirrors, an automation's result chat, progress updates, and any channel
  added later. A channel adapter never checks for it.
- **The word itself never reaches a chat.** Alone on a line beside other text,
  that line is removed and the rest is sent. A sentence that mentions the word
  is sent as written. Files of the reply still go out. `HEARTBEAT_OK`, the
  resident's quiet answer to an event, is treated the same way.
- **Silence is a success.** It records no delivery failure and raises no
  notification. Errors, "Stopped.", the guard's refusal, approvals, and command
  answers are still sent.
- **The guard has nothing to judge** when nothing leaves, so a silent reply
  skips the reply checkpoint. This includes the replacement for a denied reply.
- **The room shows it.** The stored reply carries `noReply`, and the web draws a
  marker from that field.

It depends on the model's judgment; it is not a rate limit or a loop breaker.

## Consequences

- **Allowlist editing moves.** It leaves channel settings and becomes contact
  management. The channel settings pages lose their allowlist fields.
- **Every chat turn resolves a contact before it starts.** A sender without one
  follows the unknown-sender rule instead of the allowlist.
- **ACP rooms serving contacts change mode.** They lose auto-approval and run
  in always-ask mode. That is slower and is stated in the UI.
- **The guard adds latency.** A turn from a non-owner contact pays up to one
  input check, one call per sensitive tool, and one reply check — two, and a
  second model round, when the first reply is withheld. Owner turns
  pay nothing by default.
- **Ownership by layer:**
  - domain: `Contact`, `Identity`, `AccessPolicy`, `GuardDecision`;
  - `application/contact` and the guard use case;
  - SQLite repositories;
  - channel adapters change only in what they return (identities, not
    owner/allowlist decisions).

## Phases

Each phase ships on its own.

1. **Contacts and identities:** import, merge, the unknown-sender rule, the
   owner contact, and the migration (§1, §6). This replaces the allowlists,
   and it is all the channels need from this ADR.
2. **Access policies and their enforcement:** the harness tool gate, ACP
   always-ask, memory scope, and the ACP notice (§2).
3. **Contact brief** (§3) **and per-contact model** (§5).
4. **The guard:** three checkpoints, the guard model slot, denial feedback to
   the serving agent, and the audit log (§4).
5. **Chat intake:** the per-channel `queue`/`steer` setting and its fold
   rules (§7).
6. **Chat workspaces:** one folder per linked chat under `chats.workspace`,
   the `@room` folder grant, and the Channels section of the sidebar (§8).
7. **Unified directory:** one Contacts screen over records and discovery, Off
   as its own decision, save conflicts, and honest coverage (§1, §2, the
   directory).

## Limitations

- **A group resolves by one fixed rule (§2), and the owner cannot override it
  per message.** In a group, the owner works within the group's ceiling, model,
  and brief like every member. There is no "the owner asks, so lift the group's
  limits". To do more, the owner raises the ceiling or uses a direct chat. This
  is deliberate: a per-sender exception at every aspect (rights, model,
  register, guard) multiplies the cases to reason about and test, for something
  a direct chat already gives.
- **Enforcement on ACP agents is best effort (§2).** Only what the agent asks
  permission for is seen, plus every call it makes on a bundled MCP server,
  which NusaShell's relay carries.

## Open questions

- Quotas need a unit. Turns per day is simple; spend needs cost data that
  harness runtimes have and ACP agents mostly do not.
- Contact-scoped memory (facts about the contact, apart from the owner's
  memory) fits here but is not decided.
