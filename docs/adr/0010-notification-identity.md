# ADR-0010: Process-local desktop notification identity

## Status

Accepted design direction — 2026-11-30, accepted by the Lead for BL-33. This is the binding SA contract for notification identity, classification, ordering, and platform replacement. It is not implemented yet. The exact internal contract is in [Desktop notifications](../notifications.md); the execution flow is in [notification-dedup](../../design/notification-dedup/seq.md).

Base: `8ff10abb822ce6957fdf39154bd55e2a84f082b7` / tree `b2240f780795d4a21ead9ac24b4c6f1e65a32086`.

## Context

`Notification` currently carries only title, body, urgency, and icon. Linux sends `replaces_id=0`; Windows sends no `Tag`/`Group`; macOS AppleScript has no replacement identifier. Every call therefore asks the OS for a new item.

The noise is limited to routine room replies in this batch. Approval, every current `Turn failed`, and urgent NusaBoss reports must remain standalone. GNOME 48.7 ignores freedesktop `expire_timeout` for history retention, so a timeout is not a cleanup strategy. The assessment does not show that dedup prevents GNOME crashes.

## Decision

### 1. Domain identity is explicit

Add a typed `Category` and opaque logical `Key` to the notification contract. Categories are `reply_ready`, `approval`, `turn_failed`, `automation`, `update`, `boss_report`, `boss_urgent`, and `test`.

Only `reply_ready` is replaceable. Its key is exactly `reply-ready:<conversation-id>`. Every other category receives a unique per-delivery key and is sent standalone. `approval`, `turn_failed`, and `boss_urgent` are the protected subset. Protection is derived from category, never from urgency or title/body text.

All successful non-external web and conversation-origin turns that currently produce “Reply ready” use the routine key. External turns, completion/automation/event origins, and status 408 remain silent.

### 2. The application orders; the adapter owns OS handles

`application/notify` classifies the source event, assigns identity, and preserves per-key order. A later routine revision supersedes an earlier routine revision that has not started delivery. At most one routine send is in flight and one successor is pending for a room. Different rooms and all standalone/protected notifications do not share a lossy queue.

`infrastructure/service/notify` owns daemon IDs, D-Bus owner observations, Windows Tag/Group, and replacement outcome. No OS handle is persisted or placed in conversation/storage records.

### 3. Linux/BSD uses returned freedesktop IDs

For `gdbus`, parse the positive `uint32` returned by `org.freedesktop.Notifications.Notify`. The sender keeps an in-memory map from routine logical key to `{daemon ID, unique D-Bus name owner}`. Before replacement it queries `org.freedesktop.DBus.GetNameOwner` for `org.freedesktop.Notifications`. A changed or unknown owner clears the map; the next send uses `replaces_id=0`.

`notify-send` may be used with `--replace-id` and `--print-id` only when the sender can also observe the daemon owner (via `gdbus`). If it cannot, replacement is reported unsupported and the send remains standalone. An unverifiable ID is never reused.

Protected Linux notifications request `expire_timeout=0`. Routine and other standalone notifications keep the existing timeout request; BL-33 adds no auto-clear. GNOME may still ignore the request.

### 4. Windows uses Tag/Group, not a numeric handle

Keep the current AppUserModelID. Set `Tag` to the 64-character lowercase hex SHA-256 of the logical key and `Group` to `nusashell-<random-process-nonce>`. The nonce is generated once per sender process and is never persisted.

The same routine key in one process therefore addresses one history item. A new NusaShell process uses a fresh Group and does not target the prior process’s toast. Protected keys are unique, so their Tags differ. No `ExpirationTime` or history removal is added. `Show()` may still display a new banner even when history is replaced; acceptance is about visible history.

### 5. macOS stays standalone

`osascript` continues to send every notification independently. The adapter ignores replacement identity, returns an unsupported-replacement receipt, and does not fail a successful send. No native helper is added.

### 6. Uncertain delivery is not retried blindly

A backend error is logged and returned. The application does not automatically repeat a send after the OS may have accepted it. A failed routine replacement clears the cached routine identity so the next routine notification starts fresh. Protected notifications never enter the replacement cache and are never coalesced, capped, muted by room, or closed by this batch.

The existing global desktop switch, shutdown mute, backend availability check, and 20-second backend timeout remain. Those explicit gates can suppress delivery; they are not dedup policy. Pending approval, failure, and incident state remain in their existing application records.

## Consequences

- Routine history becomes one current item per room on capable Linux/Windows backends.
- Replacing a routine item hides how many replies completed; the transcript remains the record.
- After process restart, one fresh routine item per room is allowed. Older OS history may remain because BL-33 does not clear it.
- A Linux daemon restart is handled by owner invalidation. The owner check and Notify call are separate operations, so the design promises no persisted stale ID and no reuse after an observed change; it cannot claim an atomic cross-process generation check.
- Windows exposes no documented notification-service generation token. The random process Group prevents stale numeric-handle semantics and bounds replacement to the current process group.
- Protected items are distinct while present, but the app cannot override user dismissal or OS retention limits.

## Alternatives not selected

- Time-window coalescing: delays alerts and loses per-room immediacy.
- Auto-clear/TTL: GNOME ignores the timeout for history; timers do not survive restart; protected items must not expire.
- Active-screen mute: requires trustworthy focus/room signals and can lose alerts.
- Per-room mute UI or new settings: explicitly outside D-44.
- Global cap: would silently discard protected or standalone events.
- Persisted daemon IDs: can target an unrelated item after daemon restart.
- Native macOS helper: requires a separate permission/lifecycle project.

## Scope and non-goals

This ADR and its companion contract are documentation only; production behavior changes when BE implements them. No HTTP/WebSocket/storage/CLI contract changes, settings leaf, UI control, or OpenAPI edit are authorized. Typed credential/quota failure separation, crash investigation, and native macOS replacement are later work. No CHANGELOG behavior claim is made until the implementation has real OS/browser evidence.
