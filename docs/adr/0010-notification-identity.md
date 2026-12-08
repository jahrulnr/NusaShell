# ADR-0010: Process-local desktop notification identity

## Status

Accepted design direction — 2026-11-30, accepted by the Lead for BL-33; revised 2026-12-08 for routine cross-source rollup, and 2026-12-09 for the `notify-send` capability probe. This ADR records the binding decision for notification identity, classification, ordering, rollup, and platform replacement. The current implementation contract and execution flow are in [Desktop notifications](../notifications.md).

Original base: `8ff10abb822ce6957fdf39154bd55e2a84f082b7` / tree `b2240f780795d4a21ead9ac24b4c6f1e65a32086`.

## Context

The first notification identity design made only same-room `reply_ready` items replaceable. That prevented repeated replies in one room from piling up, but still produced one persistent GNOME history card per room. Routine NusaBoss reports, automation completions/failures, and update notices also received unique keys, so a burst of routine work filled notification history and pushed important alerts out of view.

GNOME 48.7 keeps separate history cards even when notifications share an application or freedesktop category-like metadata. There is no reliable portable freedesktop contract that proves visual per-group collapsing in GNOME. Application-level replacement is therefore the reliable Linux mechanism when the daemon owner can be observed. GNOME also ignores freedesktop `expire_timeout` for history retention, so a timeout is not a cleanup strategy.

`approval`, every current `turn_failed`, and `boss_urgent` must remain standalone and immediately visible. They must not be rolled up, replaced away, capped, expired automatically, or hidden inside a group in a way that loses count or visibility.

## Decision

### 1. Domain identity is explicit

The notification contract carries a typed `Category` and opaque logical `Key`. Categories are `reply_ready`, `approval`, `turn_failed`, `automation`, `update`, `boss_report`, `boss_urgent`, `contact_request`, and `test`.

The routine replaceable categories and their exact keys are:

- `reply_ready` → `reply-ready`
- `boss_report` → `boss-report`
- `automation` → `automation`
- `update` → `update`

`approval`, `turn_failed`, and `boss_urgent` are the protected subset. They receive unique per-delivery keys and are never replaceable. `contact_request` and `test` are non-protected standalone categories, receive unique keys, and are never coalesced by notification policy; the channel admission path owns any contact-request throttling. Protection and replaceability are derived from category, never from urgency or title/body text.

All successful non-external turns whose origin is not completion/automation/event/continue use the single reply rollup key when they currently produce “Reply ready”. External turns and status 408 remain silent.

### 2. The application owns rollup state and ordering

`application/notify` classifies the source event, assigns identity, records routine rollup state, and preserves per-key order. Rollup state is process-local memory only. It is never an OS handle and is not the source of truth for the underlying work.

An admitted routine event is recorded before its delivery can be superseded. This means a revision that never reaches the OS because a newer revision replaced it still contributes to the visible aggregate:

- replies: total reply count since process start, per-room counts, and the latest few room identities in recency order;
- routine boss reports: total report count since process start and the latest report text;
- automation runs: total completed/failed run count since process start, failed count, and the latest few outcomes;
- updates: no count is needed because the newest version supersedes older versions.

The visible aggregate is immediate replacement, not a delayed digest. There is no batching timer. Counts are cumulative for the current NusaShell process; they are evidence that multiple events happened, not an unread badge. Events suppressed by the explicit gates (disabled setting, shutdown mute, unavailable backend) are not admitted or counted.

At most one routine send is in flight and at most one successor is pending per routine category key. Different routine categories run independently. Every protected or standalone delivery bypasses the lossy routine lanes.

### 3. The adapter owns OS handles

`infrastructure/service/notify` owns daemon IDs, D-Bus owner observations, Windows Tag/Group, and replacement outcome. No OS handle is persisted or placed in conversation/storage records.

For `gdbus`, parse the positive `uint32` returned by `org.freedesktop.Notifications.Notify`. The sender keeps an in-memory map from routine logical key to `{daemon ID, unique D-Bus name owner}`. Before replacement it queries `org.freedesktop.DBus.GetNameOwner` for `org.freedesktop.Notifications`. A changed or unknown owner clears the map; the next send uses `replaces_id=0`.

`notify-send` may be used with `--replace-id` and `--print-id` only when the installed binary advertises both and the sender can also observe the daemon owner (via `gdbus`). If it cannot, replacement is reported unsupported and the send remains standalone. An unverifiable ID is never reused. The adapter asks the binary (`notify-send --help`) instead of parsing a version, because libnotify 0.8 added both flags together and 0.7.x rejects either one — which would fail every send and trip the availability breaker. A capable `notify-send` is preferred; otherwise `gdbus` takes over when present, and a host with only the old binary keeps basic sends working without identity. The Linux acceptance evidence for this decision was gathered on the `gdbus` backend.

Protected Linux notifications request `expire_timeout=0`. Routine and other standalone notifications keep the existing timeout request; this design adds no auto-clear. GNOME may still ignore the request.

### 4. Windows uses Tag/Group, not a numeric handle

Keep the current AppUserModelID. Set `Tag` to the 64-character lowercase hex SHA-256 of the logical key and `Group` to `nusashell-<random-process-nonce>`. The nonce is generated once per sender process and is never persisted.

The same routine key in one process therefore addresses one history item. A new NusaShell process uses a fresh Group and does not target the prior process’s toast. Protected keys are unique, so their Tags differ. No `ExpirationTime` or history removal is added. `Show()` may still display a new banner even when history is replaced; acceptance is about visible history.

### 5. macOS stays standalone

`osascript` continues to send every notification independently. The adapter ignores replacement identity, returns an unsupported-replacement receipt, and does not fail a successful send. No native helper is added.

The application still uses the same logical rollup keys on macOS, but because the platform adapter cannot replace them, the visible OS history may continue to accumulate there. This is an explicit platform limitation, not a hidden correctness claim.

### 6. Uncertain delivery is not retried blindly

A backend error is logged and returned. The application does not automatically repeat a send after the OS may have accepted it. A failed routine replacement clears the cached routine identity so the next routine notification starts fresh. Protected notifications never enter the replacement cache and are never coalesced, capped, muted by room, or closed automatically.

The existing global desktop switch, shutdown mute, backend availability check, and 20-second backend timeout remain. Those explicit gates can suppress delivery; they are not dedup policy. Pending approval, failure, automation run, update, and incident state remain in their existing application records.

## Consequences

- On capable Linux/Windows backends, routine history is bounded to one logical current item per routine category for the process generation: one reply rollup, one routine NusaBoss report item, one automation rollup, and one update item.
- A replaced item still communicates multiplicity because the application renders aggregate counts and recent examples. The transcript, NusaBoss thread, automation run records, and update state remain the durable records.
- Rollup counts are process-generation event counts. They are not unread counts and do not imply that the owner has or has not seen earlier replies.
- After process restart, one fresh routine item per category is allowed. Older OS history may remain because this design does not clear it; no stale OS ID or group is reused.
- A Linux daemon restart is handled by owner invalidation. The owner check and Notify call are separate operations, so the design promises no persisted stale ID and no reuse after an observed change; it cannot claim an atomic cross-process generation check.
- Windows exposes no documented notification-service generation token. The random process Group prevents stale numeric-handle semantics and bounds replacement to the current process group.
- macOS does not receive the visual noise reduction until a native replacement-capable helper exists.
- Protected items are distinct while present, but the app cannot override user dismissal or OS retention limits.

## Alternatives not selected

- Time-window or delayed digest coalescing: delays routine alerts and adds a timer without protecting the owner better than immediate replacement.
- Native freedesktop grouping: not reliable as a visible per-group collapse mechanism on GNOME; the spec does not provide the acceptance behavior required on Linux.
- Per-room reply keys: still leaves one persistent card per room, which is the noise this revision removes.
- Per-automation keys: bounds repeats of one automation but not a tight burst across several automations; the bounded automation rollup covers both.
- Auto-clear/TTL: GNOME ignores the timeout for history; timers do not survive restart; protected items must not expire.
- Active-screen mute: requires trustworthy focus/room signals and can lose alerts.
- Per-room mute UI or new settings: outside this design.
- Global cap: would silently discard protected or standalone events.
- Persisted daemon IDs: can target an unrelated item after daemon restart.
- Native macOS helper: requires a separate permission/lifecycle project.

## Scope and non-goals

No HTTP/WebSocket/storage/CLI contract changes, settings leaf, UI control, migration, or OpenAPI edit are authorized. Typed credential/quota failure separation, crash investigation, and native macOS replacement are later work. No CHANGELOG behavior claim is made until the implementation has real OS evidence.
