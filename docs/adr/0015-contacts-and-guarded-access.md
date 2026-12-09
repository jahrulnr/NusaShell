# ADR-0015: Contacts, access policies, and the guard

## Status

**Accepted — 2026-12-08.** This is a foundation. It does not change any
channel feature on its own. Phase 1 is the first to change behavior.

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
  `owner` policy. That contact replaces `ownerNumber` and `ownerUserId`.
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

### 2. Access policies decide what a contact may use

An access policy is a named, reusable record. The built-ins are `owner`,
`trusted`, `guest`, and `blocked`; the owner may add more. A contact may
override single fields of its policy. A policy states:

- **Tool categories:** read workspace, write workspace, exec, network egress,
  send files, browser, memory, and each MCP server by name. Default deny.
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
Decisions API (alpha) — that answers one choice question,
`allow | deny | escalate`, and returns no reason text: the audit reason is
a mechanical summary of the pick and its confidence. It has three
checkpoints. Each one can be turned on or off. All three are **on by
default** for non-owner contacts and off for the `owner` policy.

| Checkpoint | Sees | Runs on |
|---|---|---|
| **input** | the contact's message, with the policy and brief | every turn a contact starts |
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
  The reply checkpoint allows, denies, or escalates the whole reply.
- **The guard prompt.** It comes from the policy, and a contact may override it.
- **The guard model.** It is its own slot in Settings → Models, which
  offers only decision models — served through OpenRouter's Decisions
  API or any host speaking the System One protocol at
  `{endpoint}/systemone`. A host whose catalog does not type its models
  is typed by id (`decision`, `decide`, `decider`, `systemone`) or by the
  owner under Settings → Providers. Fast and cheap is the point:
  @penguin's estimate is $0.17–0.34 a month, with latency, not money, as
  the real cost. That is why the tool checkpoint covers only sensitive
  categories.
- **Confidence.** The answer carries the model's confidence in its pick.
  An `allow` below 0.70 — or one the model gave no confidence for —
  escalates instead; `deny` and `escalate` need no bar.
- **Fail closed.** An error, timeout, refusal, or a guard slot that does
  not name a decision model counts as `escalate`; a host that cannot
  answer the decisions call fails the same way.
- **Escalation.** `escalate` asks the owner on the owner's own chat or the web
  ("Bos asks to run `…` — allow?"), using the existing approval poll flow. A
  `deny` tells the contact the request was declined, without the reason.
- **Audit.** Every decision is recorded with contact, checkpoint, decision,
  confidence, the mechanical reason, latency, and tokens, so the owner can
  see what the guard does.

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

## Consequences

- **Allowlist editing moves.** It leaves channel settings and becomes contact
  management. The channel settings pages lose their allowlist fields.
- **Every chat turn resolves a contact before it starts.** A sender without one
  follows the unknown-sender rule instead of the allowlist.
- **ACP rooms serving contacts change mode.** They lose auto-approval and run
  in always-ask mode. That is slower and is stated in the UI.
- **The guard adds latency.** A turn from a non-owner contact pays up to one
  input check, one call per sensitive tool, and one reply check. Owner turns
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
4. **The guard:** three checkpoints, the guard model slot, escalation to the
   owner, and the audit log (§4).

## Limitations

- **A group resolves by one fixed rule (§2), and the owner cannot override it
  per message.** In a group, the owner works within the group's ceiling, model,
  and brief like every member. There is no "the owner asks, so lift the group's
  limits". To do more, the owner raises the ceiling or uses a direct chat. This
  is deliberate: a per-sender exception at every aspect (rights, model,
  register, guard) multiplies the cases to reason about and test, for something
  a direct chat already gives.
- **Enforcement on ACP agents is best effort (§2).** Only what the agent asks
  permission for is seen.

## Open questions

- Quotas need a unit. Turns per day is simple; spend needs cost data that
  harness runtimes have and ACP agents mostly do not.
- Contact-scoped memory (facts about the contact, apart from the owner's
  memory) fits here but is not decided.
