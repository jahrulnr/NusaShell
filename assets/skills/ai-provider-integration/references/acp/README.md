# ACP: connect an application to an existing agent

Example: a workspace dashboard lets a user ask an installed agent to
summarize the project's README. The dashboard's backend is the ACP client:
it launches the configured agent, opens a session in the selected workspace,
and routes the answer to the dashboard. It doesn't send a model request or
implement the agent's tool loop. Open only the callbacks that the feature
needs.

## Pick a version and connect

This walkthrough uses **ACP v1**. Official references checked 2026-12-11:
[transport](https://agentclientprotocol.com/protocol/v1/transports) and
[initialization](https://agentclientprotocol.com/protocol/v1/initialization).
The stdio transport sends one UTF-8 JSON-RPC 2.0 message per line over the
agent's stdin/stdout. Keep logs on stderr and drain it separately. Launch the
agent with the command and argument list documented by its vendor. Keep the
read loop alive while a request is pending: the agent can send both
notifications and client requests before it responds. Serialize writes to
the pipe and correlate responses by request ID. If the process exits
before the expected terminal result, report the interruption; do not mark
the task complete.

Send the highest version your client implements and continue only with a
version both ends support. Use the documented capability markers; absence
is not support. **ACP v2 was in Preview when checked**. If the target
requires v2, use its [migration guide](https://agentclientprotocol.com/protocol/v2/migration)
and don't reuse the v1 handlers: in v2 `session/prompt` acknowledges
acceptance, foreground state and completion come via `state_update`, and
the v1 client filesystem and terminal execution callbacks are removed.
The walkthrough below does not test v2.

## One v1 turn on the wire

Each line is a separate message; `sessionId` is illustrative. In an actual
client use the value returned by the agent. First send `initialize`:

```jsonl
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{},"clientInfo":{"name":"workspace-dashboard","version":"0.1.0"}}}
```

An agent can reply this way if it needs no sign-in or optional features:

```jsonl
{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{},"authMethods":[]}}
```

If the agent requires authentication, complete its advertised method before
using a session: use `authenticate` with the selected `methodId` for a
protocol-driven method, or the documented terminal sign-in flow when
supported. Do not assume the provider API key is the agent's credential.
See [v1 authentication](https://agentclientprotocol.com/protocol/v1/authentication).

Send `session/new` with an absolute workspace and the MCP servers the app
chooses to expose (none here), then wait for the session handle:

```jsonl
{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":"/home/alice/project","mcpServers":[]}}
{"jsonrpc":"2.0","id":2,"result":{"sessionId":"example-session"}}
```

Now prompt it. This is the request, a streamed update, then the terminal
response. The update has no `id`; the terminal response matches request `3`.

```jsonl
{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"example-session","prompt":[{"type":"text","text":"Summarize README.md in one paragraph."}]}}
{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"example-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"The project provides a small task tracker."}}}}
{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}
```

See [v1 session setup](https://agentclientprotocol.com/protocol/v1/session-setup)
and [v1 prompt turns](https://agentclientprotocol.com/protocol/v1/prompt-turn).
Distinguish a JSON-RPC error from an ordinary terminal `stopReason`; honor
`refusal`, `max_tokens`, `max_turn_requests`, and `cancelled`, not just
`end_turn`. Keep text progress separate from plans and tool state. For
example, v1 tool progress starts with `tool_call` and patches the same
`toolCallId` via `tool_call_update`. The
[versioned schema](https://agentclientprotocol.com/protocol/v1/schema)
is the source for other update variants.

## Extend only what the app needs

| Feature | v1 contract |
|---|---|
| Cancel a running turn | Send `session/cancel` with `{ "sessionId": "example-session" }` and no request `id`. Reply `cancelled` to any pending permission requests. Keep reading updates and wait for the original prompt response with `stopReason: "cancelled"`; the notification itself has no response. If the process disappears first, the cancel was not confirmed. [Cancellation in prompt turns](https://agentclientprotocol.com/protocol/v1/prompt-turn#cancellation) |
| Restore a previous session | Reuse the session handle for the same agent, workspace and app context. `agentCapabilities.loadSession` enables `session/load` with history replay; `agentCapabilities.sessionCapabilities.resume` enables `session/resume` without replay. Install update handlers before loading. If neither is supported or the handle is lost, open a new session explicitly and do not claim the old context was restored. `session/close` and `session/delete` are separately advertised; delete is not a substitute for close. [Session setup](https://agentclientprotocol.com/protocol/v1/session-setup), [delete](https://agentclientprotocol.com/protocol/v1/session-delete) |
| Attachments, options, MCP | Baseline prompt content includes text and resource links. Gate inline image/audio/embedded content on `promptCapabilities`. Expose options the agent returns, use `session/set_config_option` when offered, and don't assume a model or mode selector exists. v1 stdio MCP servers are baseline; HTTP and SSE require the agent's advertised `mcpCapabilities`. [Initialization](https://agentclientprotocol.com/protocol/v1/initialization), [configuration options](https://agentclientprotocol.com/protocol/v1/session-config-options), [MCP servers](https://agentclientprotocol.com/protocol/v1/session-setup#mcp-servers) |
| Permission requests | `session/request_permission` is a request, not an update. Scope the response to the session and the app user's decision; reply to the request ID with a JSON-RPC result of `{"outcome":{"outcome":"selected","optionId":"..."}}` using an offered ID, or `{"outcome":{"outcome":"cancelled"}}` when cancelled. Do not block the protocol reader while waiting on the UI. [Tool calls and permission](https://agentclientprotocol.com/protocol/v1/tool-calls#requesting-permission) |
| Client-provided filesystem and terminals | Advertise `fs.readTextFile` or `fs.writeTextFile` only if handling the corresponding `fs/read_text_file` or `fs/write_text_file` request. Advertise `terminal` only if implementing the terminal lifecycle (`create`, `output`, `wait_for_exit`, `kill`, `release`). Apply the app's workspace and permission rules there. Not advertising these does not sandbox an agent process that has its own tools. [Filesystem](https://agentclientprotocol.com/protocol/v1/file-system), [terminals](https://agentclientprotocol.com/protocol/v1/terminals) |

## Verify the application, not just the handshake

First use a local fake agent (`fakeagents acp` from
[FakeAgents](../_shared/verification.md#local-fake-provider) is one): verify
initialization and the session handle, that partial text reaches the application before the prompt completes, and
that cancel targets the right session and settles the pending prompt. Add
fixtures for permission refusal, agent exit, or replay only if the app uses
those paths. Then smoke-test the actual agent/version the owner will run:
sign-in, offered options, session persistence and supported callbacks vary.
Don't infer vendor support from the fake or from protocol version alone.
