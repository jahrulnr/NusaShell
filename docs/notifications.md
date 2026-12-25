# Desktop notification identity, rollup, and delivery

Status: current implementation contract — revised 2026-12-12.
Decision: [ADR-0010](adr/0010-notification-identity.md). This document is the behavior contract for the production implementation.

## 1. Ownership and execution flow

| Rule | Owner layer/component |
|---|---|
| Category vocabulary, validity, and protected/replaceable classification | `infrastructure/domain/enum` (`NotificationCategory`) |
| Source-event classification and logical keys (the key's shape) | `application/notify` |
| Key presence on the port contract (unknown category, empty identity) | `infrastructure/domain/service` (`Notification.Validate`) |
| Routine rollup state, ordering, and latest visible state | `application/notify` |
| OS handle/Tag/Group lifecycle and replacement result | `infrastructure/service/notify` |
| Existing global enable, shutdown mute, availability, timeout | `application/notify` and existing sender |
| Approval/failure/automation/update/incident source of truth | Existing application records; no notification store |
| Public settings/API/UI/storage | Unchanged |

### 1.1 Execution flow

1. A source entry point (`TurnFinished`, `TurnEvent`, `Report`, `AutomationRan`, `UpdateAvailable`, or `Test`) provides typed source facts: source kind, origin, external flag, typed error or run status, and a source ID when one exists.
2. `application/notify` classifies the event as suppressed, routine, protected, or standalone. Title, body, urgency, and icon never decide identity.
3. Admission applies the explicit gates (global disable, shutdown mute, unavailable backend). An accepted routine event is recorded in process-local rollup state before it can be superseded, so a visually coalesced event still contributes to the count. An event rejected by those gates is not counted.
4. Presentation builds the latest visible state. Room lookup only fills presentation; a lookup failure or empty title falls back to `Untitled thread` without changing identity.
5. `infrastructure/service/notify` attaches process-local platform identity — a freedesktop ID, Windows Tag/Group, or macOS standalone delivery — and performs the platform notification. Protected and standalone categories bypass replacement state.
6. The backend returns a receipt or error. Once an OS call starts, its effect is uncertain until return; errors are logged or returned without an automatic resend.

## 2. Domain contract

The exact Go-facing shape is:

```go
// infrastructure/domain/enum
type NotificationCategory string

const (
    NotificationReplyReady     NotificationCategory = "reply_ready"
    NotificationApproval       NotificationCategory = "approval"
    NotificationTurnFailed     NotificationCategory = "turn_failed"
    NotificationAutomation     NotificationCategory = "automation"
    NotificationUpdate         NotificationCategory = "update"
    NotificationBossReport     NotificationCategory = "boss_report"
    NotificationBossUrgent     NotificationCategory = "boss_urgent"
    NotificationContactRequest NotificationCategory = "contact_request"
    NotificationTest           NotificationCategory = "test"
)

func (c NotificationCategory) Replaceable() bool
func (c NotificationCategory) Protected() bool

// infrastructure/domain/service
type Notification struct {
    Title    string
    Body     string
    Urgency  Urgency
    Icon     string
    Category enum.NotificationCategory
    Key      string
}

type ReplacementOutcome string

const (
    ReplacementFresh       ReplacementOutcome = "fresh"
    ReplacementReplaced    ReplacementOutcome = "replaced"
    ReplacementUnsupported ReplacementOutcome = "unsupported"
    ReplacementUnknown     ReplacementOutcome = "unknown"
)

type NotificationReceipt struct {
    OSID        uint32
    Replacement ReplacementOutcome
}

type Notifier interface {
    Name() string
    Available() bool
    Reason() string
    Notify(ctx context.Context, n Notification) (NotificationReceipt, error)
}
```

`OSID` is a freedesktop numeric ID only. It is zero on Windows/macOS and on unsupported Unix replacement. A zero ID is never passed back to a backend.

Validation fails with the internal sentinel `ErrInvalidNotification` before any OS call when the category is unknown or the key is empty/whitespace. The key's shape is the producer's: `application/notify` builds every key (see §2.1) and asserts that table itself, so the port keeps no second copy to disagree with. There is no new public HTTP error code. Title/body/urgency/icon never determine category or identity.

### 2.1 Policy derived from category

| Category | Replaceable | Protected | Key |
|---|---:|---:|---|
| `reply_ready` | yes | no | `reply-ready` |
| `approval` | no | yes | unique per delivery |
| `turn_failed` | no | yes | unique per delivery |
| `automation` | yes | no | `automation` |
| `update` | yes | no | `update` |
| `boss_report` | yes | no | `boss-report` |
| `boss_urgent` | no | yes | unique per delivery |
| `contact_request` | no | no | unique per delivery |
| `test` | no | no | unique per delivery |

“Protected” forbids application coalescing, replacement, cap, room mute, expiry, and close. It does not promise that a user or OS cannot dismiss an item. All current non-408 `Turn failed` notifications remain protected until typed failure categories exist.

### 2.2 Unique standalone keys

`application/notify` creates one random 128-bit hex process epoch and one monotonic sequence. The sequence is allocated synchronously under a lock when a notification is accepted. Standalone keys are:

- `approval:<approval-request-id>:<epoch>:<seq>`
- `turn-failed:<conversation-id>:<epoch>:<seq>`
- `boss-urgent:<epoch>:<seq>`
- `contact-request:<epoch>:<seq>`
- `test:<epoch>:<seq>`

Keys contain no title, body, error text, credential, or provider secret. They are not persisted. The epoch plus sequence guarantees uniqueness even when the source API has no event/run ID.

### 2.3 Owner switches — role rooms and per-category events

> A turn the owner did not ask for, in a room that is not owner-facing, stays silent.

Two config leaves implement the rule; both are read live on every decision, like `notifications.desktop`.

**`notifications.sidekick`** (`"on"`/`"off"`, default `"off"`). An owner-facing room is one whose `ConversationInfo` carries no `SidekickOf`, `WorkerOf`, or `WatchOf` — read through the `Rooms.Info` port, never inferred from a title or origin. A finished turn notifies only when the owner asked for it (`web` or `channel` origin) or the room is owner-facing; every other origin — `conversation`, `board` — in a sidekick, ephemeral worker, or boss watch room produces no `reply_ready` and no `turn_failed` toast while the switch is off. A failing sidekick is silent too: the lead learns the outcome from the handoff result, not a notification. `"on"` restores the previous behaviour — those turns notify like any other room's. A room lookup that fails treats the room as owner-facing, so a storage hiccup cannot swallow a real notification.

**`notifications.events.<category>`** (`"on"`/`"off"` per category, absent = on). The closed set is `reply_ready`, `approval`, `turn_failed`, `automation`, `update`, `boss_report`, `boss_urgent`, `contact_request`, `test`; `GET /api/notifications` lists them as `categories: [{id, on}]` and Settings renders one row per entry. A category set to `"off"` is refused at admission beside the global gates — nothing is queued, no rollup counts it, and protected categories lose their protection only in the sense that they never arrive. What silence means per category:

| Category | Off means |
|---|---|
| `reply_ready` | finished turns raise no "reply ready" toast |
| `approval` | permission requests never toast; the room still waits for the answer |
| `turn_failed` | failed turns stay silent |
| `automation` | automation run outcomes raise no toast |
| `update` | new-release notices stay silent |
| `boss_report` / `boss_urgent` | NusaBoss routine reports and urgent incidents stay silent |
| `contact_request` | guarded-channel contact requests stay silent |
| `test` | reserved for the `test` category's own deliveries; the Settings test button always sends its sample — it is the probe that proves the pipe |

## 3. Source classification

| Current entry point | Condition | Category and presentation |
|---|---|---|
| `TurnFinished` | success, not external, origin not completion/automation/event/continue, and not a silent role-room turn (§2.3) | `reply_ready`; normal urgency; one process-local reply rollup |
| `TurnFinished` | non-408 error, not external, origin not completion/automation/event/continue, and not a silent role-room turn (§2.3) | `turn_failed`; title `Turn failed`; normal urgency; protected |
| `TurnEvent` | approval | `approval`; title `Approval needed`; critical; request ID in key; protected |
| `Report` | `urgent=false` | `boss_report`; title `NusaBoss`; normal; routine report rollup |
| `Report` | `urgent=true` | `boss_urgent`; title `NusaBoss`; critical; protected |
| `AutomationRan` | completed or failed | `automation`; normal urgency; bounded automation rollup |
| `UpdateAvailable` | newly seen release | `update`; low urgency; latest version replaces older update state |
| `ContactRequest` | guarded channel admission asks for owner contact approval | `contact_request`; normal urgency; standalone; admission throttling lives outside notification policy |
| `Test` | settings test route | `test`; existing sample title/body; standalone |

External turns, completion/automation/event/continue origins, status 408, unknown turn-event kinds, interrupted automation status, global disable, shutdown mute, and unavailable backend still produce no send. No trigger is added or removed.

## 4. Routine rollup presentation

Rollup state is cumulative for the current NusaShell process. It is an event count, not an unread count. The durable record remains the room transcript, NusaBoss thread, automation run record, or update state.

### 4.1 Replies

- A single admitted reply renders as before: title `Reply ready`, body the room title.
- Multiple admitted replies render with title `<n> replies ready`.
- The body lists the newest distinct rooms, up to three, in recency order. A room with multiple replies carries `×<count>`.
- If more rooms are present, the list ends with `+<n> more rooms`.
- The final line is `<n> replies across <n> room(s) since startup`, making clear that the number is a process-generation event count.

### 4.2 Routine NusaBoss reports

- A single admitted report renders as before: title `NusaBoss`, body the report.
- Multiple admitted reports keep title `NusaBoss` and render `<n> routine reports since startup` plus the latest report text.
- Urgent reports are a different protected category and never enter this rollup.

### 4.3 Automation runs

- A single admitted run preserves the existing `Automation finished` or `Automation failed` presentation.
- Multiple admitted runs render title `Automation runs`.
- The body starts with `<n> automation runs since startup` and includes the failed count when nonzero.
- It lists the latest three outcomes, newest first, and a `+<n> earlier runs` line when more exist.

### 4.4 Updates

Update notifications do not need a count: a newer release supersedes the older one. They share the logical `update` key so the latest release replaces the prior visible update on backends that support replacement.

## 5. Ordering, concurrency, and freshness

1. Classify and allocate sequence before starting presentation or backend work.
2. Record an admitted routine event in rollup state before its revision can be superseded.
3. At most one routine send per category key is in flight and at most one successor is pending. A newer successor replaces the pending successor. The last accepted routine revision is the final one eligible for delivery.
4. Different routine category keys run independently. Every protected/standalone delivery has a unique key and is never collapsed into another delivery.
5. Room title lookup uses the existing fallback to `Untitled thread`. It does not change identity.
6. The 20-second timeout starts when the backend call starts, not while a routine successor waits.
7. If an older routine is already in the OS call, the newer routine follows it and replaces the resulting item. If the newer call fails, the older item may remain; no automatic retry occurs.
8. The adapter also serializes operations for the same routine key so direct callers cannot race its identity map.

A stale routine revision is skipped only before the backend call. Once a call starts, its effect is uncertain until the backend returns; the contract never claims rollback.

## 6. OS adapter contract

### 6.1 Linux/BSD — gdbus

- Query the notification daemon’s unique owner before a replacement:

  `gdbus call --session --dest org.freedesktop.DBus --object-path /org/freedesktop/DBus --method org.freedesktop.DBus.GetNameOwner org.freedesktop.Notifications`

- First routine send: `replaces_id=0`.
- Replacement: use the cached positive ID only when the observed owner equals the owner saved with that ID.
- Changed/unknown owner, any prior send error, or unparsable result: clear the routine cache and use `replaces_id=0` next time.
- Parse gdbus stdout as a successful Notify result containing one positive `uint32`. Do not parse combined stdout/stderr. Zero, missing, or malformed ID is a delivery error.
- If the server returns a different positive ID, record it as `fresh`; if it returns the same ID after a replacement request, record `replaced`.
- Protected and non-replaceable categories never read or write the replacement cache. Protected categories request `expire_timeout=0`. Other categories retain the current timeout request.

The owner probe and Notify are separate calls. An owner change after the probe is an unavoidable race without a shared D-Bus library/session; any observed change or error invalidates the cache. No ID survives process restart.

### 6.2 Linux/BSD — notify-send

- Use `--replace-id <positive-id>` and `--print-id` only when the installed binary advertises both; parse stdout as one positive decimal ID.
- Probe the binary itself (`notify-send --help`) rather than a version: libnotify 0.8 added both flags together, and 0.7.x (Ubuntu 22.04, Debian 12) rejects either one, which would fail every send and trip the availability breaker. An answer that cannot be read counts as unsupported.
- Backend selection: a capable `notify-send` wins; otherwise `gdbus` when it exists; otherwise the old `notify-send` without the flags, so basic notifications keep working and every send reports `unsupported` replacement.
- Enable replacement only if the sender can obtain the same D-Bus owner observation with `gdbus`. Otherwise send standalone and report `unsupported`; do not reuse IDs.
- Protected categories use `--expire-time=0`; other categories keep current behavior.
- If both binaries exist and `notify-send` is capable, backend selection stays `notify-send`; `gdbus` is then the identity probe, not a second notification path.

When owner observation is unavailable, routine notifications are still sent but cannot be coalesced visually by this adapter. That degraded behavior is explicit; unverifiable IDs are never reused.

### 6.3 Windows

- AppUserModelID remains `<app>.Desktop`.
- `Tag = lowercaseHex(SHA256(Key))`, exactly 64 characters.
- `Group = "nusashell-" + lowercaseHex(random 128-bit process nonce)`, at most 64 characters.
- Set Tag and Group on the WinRT `ToastNotification` before `Show()`.
- Same routine key and process Group address one history item. Unique protected keys produce distinct Tags.
- A new process generates a new Group. Old history is not removed.
- Do not set `ExpirationTime`; do not call `ToastNotificationHistory.Remove/Clear`.
- Return `OSID=0` and `ReplacementUnknown`, because WinRT Show does not report whether history was replaced. A new banner is not proof of a second history item.

### 6.4 macOS

- While NusaShell Desktop holds the native browser lease, send through it
  first: Core calls the bridge tool `native_desktop_notify` with the title
  and body (cut to 256 and 4096 characters), and Desktop shows an Electron
  notification that carries the NusaShell name and icon; a click opens the
  Desktop window. The backend reports itself as `desktop+osascript`.
- With no live lease, or when the Desktop call fails, continue the current
  `osascript display notification` arguments.
- Ignore Key for replacement on both paths and return `OSID=0`, `ReplacementUnsupported`, nil after a successful send.
- Do not add identifier/TTL behavior or a helper.

Because macOS replacement is unsupported, application-level rollup keys do not stop OS history accumulation there. This platform difference is intentional and must be reported honestly in acceptance evidence.

### 6.5 Replace/close lifecycle

This design adds no application Close operation and invokes no OS close/history-removal API. Freedesktop has `CloseNotification(id)` and WinRT has history removal, but using either would introduce an auto-clear policy that remains rejected. macOS has no AppleScript close primitive.

If a later batch adds closing, it must be an explicit optional adapter capability, accept only an opaque handle issued by the same backend/process generation, refuse protected categories, and define partial-failure behavior before implementation.

## 7. Failure behavior

| Failure | Contract |
|---|---|
| Invalid category/key | Return `ErrInvalidNotification`; no OS call |
| Disabled/muted/unavailable | No send and no rollup admission; existing explicit gate remains |
| Title lookup failure | Use `Untitled thread`; identity unchanged |
| Backend timeout/error | Return wrapped error; log existing warning; no automatic resend |
| Routine replacement error | Clear cached identity; next routine send is fresh |
| Malformed/zero Linux ID | Delivery error; cache not updated; no automatic resend |
| OS returns a new ID for a replacement request | Accept as fresh and update cache |
| Protected send error | Return/log error; never reroute through routine key or dedup cache |
| Process restart | All rollup state, maps, epochs, and nonces are recreated; no stale ID/Group is loaded |
| Linux daemon owner change | Clear map before the next replacement |
| Windows process restart | Fresh Group; prior history is left alone |
| macOS replacement request | Unsupported, not an error |

The source records for pending approvals, failed turns, automation runs, updates, and urgent incidents remain authoritative. Notification Center is not the only copy of those states.

## 8. Public contract and scope

`GET /api/notifications` gains `sidekick` and `categories[]` beside the existing fields; `POST /api/notifications/test`, WebSocket events, CLI, and storage formats do not change. `notifications.desktop`, `notifications.sidekick`, and `notifications.events.<category>` are the writable leaves; every other notification behaviour is unchanged.

The production implementation lives in `application/notify`, `infrastructure/domain/enum`, `infrastructure/domain/service`, and `infrastructure/service/notify`; this document is its behavior contract.

## 9. Acceptance trace

| Acceptance | Governing contract | Required evidence |
|---|---|---|
| Three room replies do not leave three history cards | §§2, 4.1, 5, 6 | Real GNOME history screenshot/recording plus backend replacement evidence |
| Repeated routine boss reports replace one logical item | §§2, 4.2, 5, 6 | Real GNOME history evidence or backend receipt/test evidence |
| Automation bursts are bounded | §§2, 4.3, 5 | Automated rollup evidence and, when triggered manually, OS-visible evidence |
| Protected items remain independent | §§2.1, 3, 5 | Approval/failure/urgent boss items do not coalesce |
| Restart freshness/no stale ID | §§5, 7 | Fresh process Group or cleared Linux map; no old ID reused |
| Linux grouping honesty | ADR-0010 §§1–3 | State whether replacement was verified or unsupported on the test host |
| macOS limitation | §6.4 | Standalone sends and unsupported receipt when macOS is tested |
