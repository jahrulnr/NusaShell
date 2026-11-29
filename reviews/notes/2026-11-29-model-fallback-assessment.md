# BL-35 — Fallback to a configured model when a room binding is gone

Assessment only (no code). Facts below were checked against the tree on
29 Nov 2026. Board: `## BL-35 — fallback ke model default`.

## Today's behaviour (verified)

| Event | Code | Result |
|-------|------|--------|
| Provider deleted | `application/provider/delete.go:7-15` | Room refs left dangling on purpose |
| Next send, dangling provider | `application/job/turn.go:707-710` | `404` from `Providers.Load` |
| Model missing from that provider's catalog | `turn.go:711-714` | `404` model |
| Agent deleted | `application/job/agent.go:29-33` | `400 "conversation agent unavailable"` |
| "Agent disabled" | — | **No such state** (no `Enabled` on agent aggregate, `config/agents.go`, or Agents UI) |

Config roles that already exist (`infrastructure/config/models.go:10-46`):

- `models.threads` — what a WebUI-started thread begins on (agent **or** provider+model).
- `models.chat` — what a chat-channel thread begins on.
- Both may be empty (`Assigned()` false). Comments describe a **different** chain only for Chat when Preferred is empty: first agent, then first usable provider (`application/channel/catalog.go:22-49`). That chain is for **new** chat rooms, not for healing a dangling binding.
- NusaBoss `Route` is already `models.threads` (`cmd/nusashell/serve.go:484-491`).
- Channel Preferred is already `models.chat` (`serve.go:227-229`).

There is no config leaf named "default". Do not invent one.

## Recommendations

### 1. What "model default" means

**Use the origin-keyed role that already exists — one step, no new role.**

| Turn / room origin | Role consulted |
|--------------------|----------------|
| WebUI (and other interactive owner sends that bind like a new thread) | `models.threads` |
| Chat channel (WhatsApp / Telegram human thread) | `models.chat` |

The role must be `Assigned()` **and** resolve to a live agent or live provider+model. If the role is empty, keep today's error.

**Do not** reuse Chat's "first agent, then first provider" chain as BL-35 fallback. That is a creation default for empty Preferred, not a recovery path, and it is silent chaining.

### 2. When it applies (scope)

| Missing binding | Fallback? |
|-----------------|-----------|
| Provider gone (`404`) | **Yes**, if the role is Assigned, same runtime kind, and resolves |
| Model gone from catalog (`404`) | **Yes**, same — replace with the role's full binding (provider+model), not "another model on the same provider" |
| Agent gone (`400`) | **No** |
| Role is the other kind (room was harness, role is agent, or reverse) | **No** — fail with the original error; tell the owner the configured role is a different kind so they rebind |

**Why agent → provider (or the reverse) is out of scope for auto-fallback:** it changes tools, permission policy, workspace binding, and whether the room is ACP or harness. That is not an equivalent substitute. Owner rebinds deliberately (picker / PATCH).

**Separate proposal (not BL-35):** an explicit "agent disabled" or "paused" state does not exist today. If the product wants soft-disable without delete, that is a new feature with UI + aggregate + config — do not smuggle it into fallback.

### 3. Per-turn vs permanent rebind

**Per-turn.** Keep the stored `agentId` / `providerId` / `modelId` as the owner's last intent.

- Each send: if the stored binding resolves, use it. If it dangles **and** the role qualifies (§2), run this turn on the role's binding without writing the room row.
- Picker consequence: show the stored binding as **missing** (id still visible, marked unavailable) and show that **this session/turn** is running on the role. Choosing a live entry in the picker is what permanently rebinds.
- Permanent rebind-on-fallback would erase the dangling pointer and look like the owner chose the role — wrong for recovery, and it hides that something was deleted.

### 4. Must not be silent

Every fallback turn must:

1. Leave a visible transcript notice (system / event-shaped line) naming **what was missing** and **what ran instead** (role leaf + agent or provider/model ids).
2. Keep the picker honest: stored binding marked missing until the owner picks again.

Wire implication (report only — **do not change `openapi.yaml` in this pass**): conversation projection likely needs a binding-health signal (e.g. stored ids + `bindingStatus: ok|missing_provider|missing_model|missing_agent`) so the picker does not invent state. Transcript notice may reuse an existing system/event message shape; if not, that is a small contract add after PA accepts this assessment.

### 5. Default also gone — one step only

Attempt order:

1. Resolve stored binding.
2. If dangling for a reason in §2 **and** origin allows fallback (§6) **and** role Assigned **and** same kind **and** role resolves live → use role once.
3. Otherwise → **original error** (provider/model `404`, or agent `400`). Detail may name that the role was empty or also missing; do not walk a further chain.

No second hop. No first-agent/first-provider. No utility/vision/other roles.

### 6. Non-interactive paths

Same resolver, gated by origin:

| Path | Fallback? | Why |
|------|-----------|-----|
| Interactive WebUI send | Yes | Owner is (or was) at the glass; notice + picker |
| Chat-channel human message | Yes, with room notice | Semi-watched; notice lives in the room even if the chat bubble does not spell it |
| Automation run | **Hard fail** | Result is often delivered unread; a quiet model swap is worse than a failed run |
| NusaBoss heartbeat / event turn | **Hard fail** | Reports land in linked chats / room without an owner watching the picker |

Automation already carries its own `agentId` / `providerId` / `modelId` (`application/automation/automation.go`); dangling there should fail the run, not invent `models.threads`. NusaBoss Ensure already seeds from `models.threads`; a later dangling bind on the resident room must not silently re-route event traffic.

## Wire (accepted decisions, contracted 29 Nov)

1. **`bindingStatus`** always on list + detail + `conversation_list`:
   `ok` | `missing_provider` | `missing_model` | `missing_agent`.
2. **`bindingFallback` preview** optional when same-kind role would cover an
   interactive send **and** origin is unambiguous (no channel links → may
   preview `threads`; any link → omit). Wrong preview is worse than none.
   Not a promise for automation/NusaBoss.
3. **Notice:** persisted `userType: "system"` + `bindingFallback`
   `{reason, role, from, to}` once per fallback turn; no new WS frame.
4. **Picker:** no new route — read `bindingStatus` / preview; rebind via
   ordinary pick. Words left to UI/UX.

## Contract / design follow-ups (after PA accept)

1. ~~SA: projection field for binding health + document fallback notice~~ done in `docs/api/{contract.md,openapi.yaml}`.
2. UI/UX: picker missing-binding + "this turn used …" states (empty/error/success matrix).
3. BE: one resolve helper used by send; origin gate; per-turn only; project `bindingStatus`; persist notice; tests for provider delete, model drop, agent delete (no fallback), role empty, role wrong kind, automation hard-fail, boss hard-fail.

## Out of scope

- Implementing the helper or wire in this assessment.
- Inventing `models.default`.
- Auto-rebinding rooms at provider delete time (today's intentional dangle stays; recovery is at send).
- "Agent disabled" as a product state.

## Recommendation one-liner

Per-turn fallback to `models.threads` or `models.chat` by origin, same runtime kind only, one step, loud in transcript and picker; never for agent-loss, automation, or NusaBoss system turns.
