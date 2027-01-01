# ADR-0026: Local models run on one llama.cpp server NusaShell keeps

## Status

**Accepted — 2027-01-02.** In force for `application/llama`,
`infrastructure/llama`, the managed provider (`application/provider/managed.go`),
`/api/llama`, Settings → llama.cpp, and the setup wizard's local step.

## Context

Models that run on the owner's computer were reachable only through a server the
owner installed and entered as a provider. The offline speech engines
(whisper.cpp, Piper) showed that NusaShell can install such a thing itself, but
each of them is one program per job. llama.cpp serves chat, embedding, rerank,
decision, speech, and transcription models over one API that the existing
adapters already speak.

It has to work on Linux, macOS, and Windows, on laptops without a graphics card
as well as workstations, without asking for administrator rights, and beside a
llama-server the owner already runs.

## Decision

1. **One server, in router mode.** One `llama-server` process holds every
   installed model, loads one on its first call, and drops it when idle.
   It listens on loopback with a key of its own, on port 9947 or a free one.
   NusaShell supervises it: a crash restarts it with growing pauses, and a
   server left behind by a killed NusaShell is ended at the next start.

2. **An ordinary provider, kept by NusaShell.** The installed models are the
   provider `nusashell-llama`. Threads, roles, telemetry, and the local-only rule
   of ADR-0021 need nothing new. The record is written only after the server
   answered healthy, so a failed install leaves none. It stays when the server is
   off, crashed, or being updated, and goes with the last llama.cpp. Its id can
   come back, so roles keep their models. Its endpoint, key, and models cannot be
   edited, and it cannot be deleted by itself.

3. **Official builds, proven before use.** A build is taken from the project's
   releases, checked against the published checksum, unpacked beside the others,
   and started once. An update whose server does not come up goes back to the
   version before. A graphics build that finds no card falls back to the
   processor build when NusaShell chose it, and says why when the owner did.
   Building from git checks for the tools and installs none.

4. **Suggestions go by the computer, not by taste or by the moment.** What fits
   is decided from total memory, processor, and graphics card. Free memory and
   load are not read: they change, and an install on a busy computer would
   otherwise get a worse suggestion for good. The app states facts (size, memory,
   languages, licence, hard limits) and links to the model's own page; it does not
   judge what a model is good at. Without a graphics card no chat model is chosen
   beforehand.

5. **The owner decides what to install.** Any GGUF repository or file can be
   added. One that the memory cannot hold needs a second yes, nothing more.
   What a file says it is decides its tab, whatever it was found under.

6. **A chat window of at least 32,768 tokens.** A thread opens with about 14,000
   tokens of instructions and tools. More is given in steps (65,536 and 131,072)
   where the memory one token takes leaves room. The general rule that hides small
   windows from the picker does not apply to these models: the owner installed
   them.

## Consequences

- Piper and whisper.cpp stay, and stay the default for speech. Settings → Models
  shows which engine is in use.
- The list of suggested models is code. A model that is renamed or withdrawn
  shows in the `llama` workflow, which checks every one against Hugging Face.
- Models that answer a decision through a rerank prompt are not treated as
  decision models.
- Image and video generation stay with hosted models.
- Models already trained with short limits (512 tokens) are cut per text, not
  refused.
