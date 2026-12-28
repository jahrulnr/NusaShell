# AGENTS.md — infrastructure

`infrastructure/` contains the domain package plus implementations and
supporting mechanisms. The `domain/AGENTS.md` takes precedence for domain
files; `repository/AGENTS.md` and `service/AGENTS.md` add adapter rules.

Outside `domain/`, implement contracts and mechanics. Do not define new
conversation, model, tool-permission, or provider business rules in config,
delivery, prompt loading, redaction, error mapping, or worker code. If a
mechanism exposes a missing rule, add the rule to its owning domain object
or use case, then make the mechanism obey that contract.

- `config/` parses and normalizes settings; defaults are configuration,
  not domain meaning.
- `worker/` schedules interruptible jobs without knowledge of conversations.
- `prompt/` loads prompt text; prompt content must not silently redefine a
  domain invariant.
- `error/` is the one error contract (`apperror`: status for routing, public
  `Message` for the client, internal `Cause` for the log) plus
  `LogHandler`, the slog handler installed in `cmd/nusashell` that renders
  every logged error with its whole cause chain, redacted. Log an error as
  `"error", err` and the cause reaches the log; never put a cause in
  `Message`. `redact/` scrubs secrets from diagnostics.
- `system/` is the host-OS integration boundary — service manager, login
  path, crash logs, disk, PTY, re-exec — with per-OS implementations
  selected by build tag and presence probing. Verbs are intent-shaped;
  manager vocabulary stays inside the implementation.
- `delivery/` is the transport boundary: `http/` (REST, one subpackage per
  use case), `websocket/` (the conversation hub: live turns, terminal
  frames, the ordered finished-turn hook), `mcp/` (the tool servers threads
  call), `cli/` (admin commands), `transport/` (the shared problem/code
  mapping). Parse requests, invoke application methods, and render
  responses there; a 5xx is logged where it is rendered. A tool that
  writes answers a receipt — ids and what the server decided — never the
  text the caller sent.

Keep adapters directional: domain ports do not import their implementations.
Avoid extracting one-use private helpers to satisfy a length target; follow
the root method-boundary rule.
