# ADR-0021: A project can keep its model calls on this machine

## Status

**Accepted — 2026-12-24 — #394.** In force for every port that calls a model,
the project aggregate, and the paths that hand one thread's content to another.

## Context

Choosing a local model for a thread does not keep its content local. The same
text is also read by the title, guard, vision, transcription, embedding, rerank,
and memory jobs, whose models are set for the whole app and may be in the cloud.
Prior art either applies one switch to the whole app, or pins single calls and
fails closed (`llm-localfirst`, local-agent's `privacy.local_only`). No surveyed
project covers the background roles.

## Decision

1. **The switch belongs to the project** (`localModelsOnly`, off by default).
   Its threads, files, tickets, automations, and project memories follow it. It
   is read at each call, so a change or a move applies from the next call.
2. **Local means this machine.** A provider is local when its endpoint host is
   exactly `localhost` or a loopback address, and it is not declared as an
   aggregator (OmniRoute, 9router). Other spellings, such as `ollama.localhost`,
   are not local: name resolution or an HTTP proxy can send them elsewhere. A
   host on the private network is not local: the promise is "this machine".
   Ollama serves cloud models from the same address. A model whose tag is
   `cloud` or ends in `-cloud` is refused by name. Before a call, NusaShell also
   asks the server's `/api/show`; an answer with `remote_host` or `remote_model`
   is refused, because a cloud model can be copied to any name. A server without
   that route is not Ollama and passes. A server that cannot be asked is refused.
3. **Agents are refused.** NusaShell cannot see where an ACP agent sends content.
   This covers threads, both sides of a fusion, workers, the utility role, and
   the web search agent.
4. **One gate, at the model ports.** Every adapter that calls a model is wrapped
   at composition, so no caller can reach an unwrapped one. A call declares whose
   content it carries: its thread, one or more projects, or explicitly none. A
   call that declares nothing is refused while any project has the switch on.
   Unreadable project, thread, or provider state is a refusal. There is never a
   fallback to another model.
5. **Content stays with readers under the same rule.** Otherwise a cloud thread
   could read a local thread and send it out in its own turn. Outside a project
   with the switch on, its threads cannot be listed, read, searched, exported, or
   waited on through the conversation tools, NusaBoss included. From inside,
   messages, spawns, reports, and automation chains reach only rooms that are
   themselves in a project with the switch on. The nightly pass and the learned
   profile leave these threads out. Global memories are not written from them;
   project and thread memories are. A learned skill is read by every thread, so
   these threads are not told to write any (#512).
6. **Refusals.** A foreground call names the cause and the fix. A background job
   skips quietly, without a warning per attempt: search falls back to words, and
   a thread keeps a plain title.

## What the switch does not promise

It covers model calls. Commands, web tools with a search service, the browser,
MCP servers, and chat channels can still send data out, and the project form says
so. A search service that is itself a model or an agent is refused. Files in the
project's folders are not protected from a thread outside the project that opens
the same folder; the file meaning index is, for every folder that overlaps one.
NusaShell cannot see whether a server on this machine forwards requests, other
than Ollama and the declared aggregators. Content already sent is not recalled.

## Rejected

- **A check in each feature.** A new role would bypass it silently.
- **Falling back to a local model.** The owner would not see which model answered.
- **Counting the private network as local.** It weakens the one sentence the
  owner has to trust. It can become a separate, named choice.
