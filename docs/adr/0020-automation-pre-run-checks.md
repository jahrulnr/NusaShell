# ADR-0020: Automation pre-run checks reuse the watcher checks

## Status

**Accepted — 2026-12-24 — #393.** In force for `application/automation` and
the automation aggregate. ADR-0011 stays in force for NusaBoss watchers and is
not changed.

## Context

A repeating automation that polls pays for a model run on every firing, even
when nothing happened. The post-run gate (`gate.when: changed`) silences the
reply; it does not save the call. Watchers already look at a host or a URL
without a model, under the direction recorded in ADR-0011: a check is declared
by code and never executes shell supplied by the owner or a model.

## Decision

1. A `cron` automation may carry one check: `tcp` or `url`, with the condition
   `change`, `match`, or `fail`. Target rules, condition rules, limits, and the
   probe are the watcher's own, shared and not copied. `once` and `webhook`
   automations refuse a check: the first has nothing to poll, the second is
   already started by an event.
2. The check runs when a firing is due, before any thread or model work.
   - The condition holds: the run starts, and the check's output joins its
     message, fenced as outside data.
   - It does not hold: the firing is spent. No run row, thread, model call,
     chat message, or chain.
   - The check cannot tell (timeout, DNS, TLS): the firing is spent, the
     automation shows the reason, and the owner is alerted once, when it turns
     from working to broken. An unreadable check never starts the model.
3. `change` differs from a watcher in one point: with no baseline the run
   starts, because the automation has not handled the current state yet. The
   baseline moves only when the run it started completes. A failed, stopped, or
   interrupted run leaves the change pending, and the next firing starts again.
4. **Run now** and a start from another automation's chain skip the check: both
   say "run it".
5. Check state belongs to one exact definition and lives outside the
   automation's row. It never changes `updatedAt` or the edit version, and
   backups carry the definition only.

## Rejected

- **A script before the run**, as in Hermes Agent. It covers disk, logs, and
  mail, but executes code with nobody present, against the direction in
  ADR-0011. A script the operating system schedules can already start a webhook
  automation. Adding this needs a new decision by the owner.
- **A run row per skipped firing.** History keeps 100 runs; a five-minute check
  would push out every real run within hours.

## Consequences

- Only the first 16 KiB of an answer are compared or matched, and redirects are
  not followed. A page that prints a time or a random id changes on every check.
- `match` and `fail` start a run on every firing for as long as they hold.
- The probe runs on the server with its network access, as a watcher's does.
