# Desktop notification identity and delivery

Status: Implemented BL-33 contract — 2026-11-30.
Decision: [ADR-0010](adr/0010-notification-identity.md). This document is the current implementation contract and execution flow.

## 1. Ownership and execution flow

| Rule | Owner layer/component |
|---|---|
| Category/key validity; protected classification | `infrastructure/domain/service` notification value types |
| Source-event classification and unique delivery keys | `application/notify` |
| Per-key ordering and stale routine revision suppression | `application/notify` |
| OS handle/Tag/Group lifecycle and replacement result | `infrastructure/service/notify` |
| Existing global enable, shutdown mute, availability, timeout | `application/notify` and existing sender |
| Approval/failure/incident source of truth | Existing application records; no new notification store |
| Public settings/API/UI/storage | Unchanged |

### 1.1 Execution flow

1. A source entry point (`TurnFinished`, `TurnEvent`, `Report`, `AutomationRan`, `UpdateAvailable`, or `Test`) provides typed source facts: source kind, origin, external flag, typed error or run status, and a source ID when one exists.
2. `application/notify` classifies the event as suppressed, routine, protected, or standalone. Title, body, urgency, and icon never decide identity.
3. Admission applies the explicit gates (global disable, shutdown mute, unavailable backend). An accepted delivery receives its process sequence and, for `reply_ready`, its routine revision before title lookup or backend work. Category and key validation fails before any OS call.
4. Room lookup only fills presentation. A lookup failure or empty title falls back to `Untitled thread` without changing identity.
5. `infrastructure/service/notify` attaches process-local platform identity — a freedesktop ID, Windows Tag/Group, or macOS standalone delivery — and performs the platform notification. Protected and standalone categories bypass replacement state.
6. The backend returns a receipt or error. Once an OS call starts, its effect is uncertain until return; errors are logged or returned without an automatic resend.

## 2. Domain contract

The exact Go-facing shape is:

```go
type NotificationCategory string

const (
    CategoryReplyReady    NotificationCategory = "reply_ready"
    CategoryApproval      NotificationCategory = "approval"
    CategoryTurnFailed    NotificationCategory = "turn_failed"
    CategoryAutomation    NotificationCategory = "automation"
    CategoryUpdate        NotificationCategory = "update"
    CategoryBossReport    NotificationCategory = "boss_report"
    CategoryBossUrgent    NotificationCategory = "boss_urgent"
    CategoryTest          NotificationCategory = "test"
)

type Notification struct {
    Title    string
    Body     string
    Urgency  Urgency
    Icon     string
    Category NotificationCategory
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

Validation fails with the internal sentinel `ErrInvalidNotification` before any OS call when the category is unknown, the key is empty/whitespace, or a routine key is not exactly `reply-ready:<nonempty-conversation-id>`. There is no new public HTTP error code. Title/body/urgency/icon never determine category or identity.

### 2.1 Policy derived from category

| Category | Replaceable | Protected | Key |
|---|---:|---:|---|
| `reply_ready` | Linux/Windows only | no | `reply-ready:<conversation-id>` |
| `approval` | no | yes | unique per delivery |
| `turn_failed` | no | yes | unique per delivery |
| `automation` | no | no | unique per delivery |
| `update` | no | no | unique per delivery |
| `boss_report` | no | no | unique per delivery |
| `boss_urgent` | no | yes | unique per delivery |
| `test` | no | no | unique per delivery |

“Protected” forbids application coalescing, replacement, cap, room mute, expiry, and close. It does not promise that a user or OS cannot dismiss an item. All current non-408 `Turn failed` notifications remain protected until typed failure categories exist.

### 2.2 Unique standalone keys

`application/notify` creates one random 128-bit hex process epoch and one monotonic sequence. The sequence is allocated synchronously under a lock when a notification is accepted. Standalone keys are:

- `approval:<approval-request-id>:<epoch>:<seq>`
- `turn-failed:<conversation-id>:<epoch>:<seq>`
- `automation:<epoch>:<seq>`
- `update:<version>:<epoch>:<seq>`
- `boss-report:<epoch>:<seq>`
- `boss-urgent:<epoch>:<seq>`
- `test:<epoch>:<seq>`

Keys contain no title, body, error text, credential, or provider secret. They are not persisted. The epoch plus sequence guarantees uniqueness even when the source API has no event/run ID.

## 3. Source classification

| Current entry point | Condition | Category and presentation |
|---|---|---|
| `TurnFinished` | success, not external, origin not completion/automation/event | `reply_ready`; title `Reply ready`; normal urgency; room title body |
| `TurnFinished` | non-408 error, not external, origin not completion/automation/event | `turn_failed`; title `Turn failed`; existing normal urgency and body; protected |
| `TurnEvent` | approval | `approval`; title `Approval needed`; critical; request ID in key; protected |
| `Report` | `urgent=false` | `boss_report`; title `NusaBoss`; normal |
| `Report` | `urgent=true` | `boss_urgent`; title `NusaBoss`; critical; protected |
| `AutomationRan` | completed or failed | `automation`; existing title/body/normal urgency |
| `UpdateAvailable` | newly seen release | `update`; existing low urgency/icon/body |
| `Test` | settings test route | `test`; existing title/body |

External turns, completion/automation/event origins, status 408, unknown turn-event kinds, interrupted automation status, global disable, shutdown mute, and unavailable backend still produce no send. No trigger is added or removed.

## 4. Ordering, concurrency, and freshness

1. Classify and allocate sequence before starting title lookup or backend work.
2. For `reply_ready`, admission updates the room’s latest revision. A queued but not started routine revision may be superseded; an in-flight send is not cancelled.
3. At most one routine send per key is in flight and at most one successor is pending. A newer successor replaces the pending successor. The last accepted routine revision is the final one eligible for delivery.
4. Different routine keys run independently. Every standalone/protected delivery has a unique key and is never collapsed into another delivery.
5. Room title lookup uses the existing fallback to `Untitled thread`. It does not change identity.
6. The 20-second timeout starts when the backend call starts, not while a routine successor waits.
7. If an older routine is already in the OS call, the newer routine follows it and replaces the resulting item. If the newer call fails, the older item may remain; no automatic retry occurs.
8. The adapter also serializes operations for the same routine key so direct callers cannot race its identity map.

A stale routine revision is skipped only before the backend call. Once a call starts, its effect is uncertain until the backend returns; the contract never claims rollback.

## 5. OS adapter contract

### 5.1 Linux/BSD — gdbus

- Query the notification daemon’s unique owner before a replacement:

  `gdbus call --session --dest org.freedesktop.DBus --object-path /org/freedesktop/DBus --method org.freedesktop.DBus.GetNameOwner org.freedesktop.Notifications`

- First routine send: `replaces_id=0`.
- Replacement: use the cached positive ID only when the observed owner equals the owner saved with that ID.
- Changed/unknown owner, any prior send error, or unparsable result: clear the routine cache and use `replaces_id=0` next time.
- Parse gdbus stdout as a successful Notify result containing one positive `uint32`. Do not parse combined stdout/stderr. Zero, missing, or malformed ID is a delivery error.
- If the server returns a different positive ID, record it as `fresh`; if it returns the same ID after a replacement request, record `replaced`.
- Protected categories never read or write the replacement cache and request `expire_timeout=0`. Other categories retain the current timeout request.

The owner probe and Notify are separate calls. An owner change after the probe is an unavoidable race without a shared D-Bus library/session; any observed change or error invalidates the cache. No ID survives process restart.

### 5.2 Linux/BSD — notify-send

- Use `--replace-id <positive-id>` and `--print-id`; parse stdout as one positive decimal ID.
- Enable replacement only if the sender can obtain the same D-Bus owner observation with `gdbus`. Otherwise send standalone and report `unsupported`; do not reuse IDs.
- Protected categories use `--expire-time=0`; other categories keep current behavior.
- If both binaries exist, backend selection may stay `notify-send`; `gdbus` is then the identity probe, not a second notification path.

### 5.3 Windows

- AppUserModelID remains `<app>.Desktop`.
- `Tag = lowercaseHex(SHA256(Key))`, exactly 64 characters.
- `Group = "nusashell-" + lowercaseHex(random 128-bit process nonce)`, at most 64 characters.
- Set Tag and Group on the WinRT `ToastNotification` before `Show()`.
- Same routine key and process Group address one history item. Unique protected keys produce distinct Tags.
- A new process generates a new Group. Old history is not removed.
- Do not set `ExpirationTime`; do not call `ToastNotificationHistory.Remove/Clear`.
- Return `OSID=0` and `ReplacementUnknown`, because WinRT Show does not report whether history was replaced. A new banner is not proof of a second history item.

### 5.4 macOS

- Continue the current `osascript display notification` arguments.
- Ignore Key for replacement and return `OSID=0`, `ReplacementUnsupported`, nil after a successful send.
- Do not add identifier/TTL behavior or a helper.

### 5.5 Replace/close lifecycle

BL-33 adds no application Close operation and invokes no OS close/history-removal API. Freedesktop has `CloseNotification(id)` and WinRT has history removal, but using either would introduce an auto-clear policy rejected by D-44/D-45. macOS has no AppleScript close primitive.

If a later batch adds closing, it must be an explicit optional adapter capability, accept only an opaque handle issued by the same backend/process generation, refuse protected categories, and define partial-failure behavior before implementation. That future contract is not part of BL-33.

## 6. Failure behavior

| Failure | Contract |
|---|---|
| Invalid category/key | Return `ErrInvalidNotification`; no OS call |
| Disabled/muted/unavailable | No send; existing explicit gate remains |
| Title lookup failure | Use `Untitled thread`; identity unchanged |
| Backend timeout/error | Return wrapped error; log existing warning; no automatic resend |
| Routine replacement error | Clear cached identity; next routine send is fresh |
| Malformed/zero Linux ID | Delivery error; cache not updated; no automatic resend |
| OS returns a new ID for a replacement request | Accept as fresh and update cache |
| Protected send error | Return/log error; never reroute through routine key or dedup cache |
| Process restart | All maps/nonces are recreated; no stale ID/Group is loaded |
| Linux daemon owner change | Clear map before the next replacement |
| Windows process restart | Fresh Group; prior history is left alone |
| macOS replacement request | Unsupported, not an error |

The source records for pending approvals, failed turns, and urgent incidents remain authoritative. Notification Center is not the only copy of those states.

## 7. Public contract and scope

`GET /api/notifications`, `POST /api/notifications/test`, settings projection, WebSocket events, CLI, and storage formats do not change. `notifications.desktop` remains the only setting. No OpenAPI edit is required for this internal service-contract change.

BL-33 did not touch migration, CLI migrate, storage lease, conversation, boss, or web files. The production implementation lives in `application/notify`, `infrastructure/domain/service`, and `infrastructure/service/notify`; this document is its behavior contract.

## 8. Acceptance trace

| Acceptance | Governing contract | Required evidence |
|---|---|---|
| Same-room routine replacement | §§2, 4, 5 | One visible history item after two real routine sends |
| Different rooms distinct | §4 | Two visible history items for two rooms |
| Protected distinct | §§2.1, 3, 5 | Approval, failed turn, and urgent boss items do not coalesce |
| Restart freshness/no stale ID | §§4, 6 | Fresh process Group or cleared Linux map; no old ID reused |
| macOS unchanged | §5.4 | Two standalone sends, successful unsupported receipt |
| No regression/current paths | §3 | Existing notify tests plus real approval/auth/quota/urgent paths |
| No crash claim | ADR context/consequences | Report explicitly limits claim to accumulation/relevance |
