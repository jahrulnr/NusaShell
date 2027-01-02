# Welcome to NusaShell

NusaShell is a local workspace for AI conversations. Bring API models and ACP-compatible agents into the same place, give work a project and folders, and continue conversations from the web, WhatsApp, or Telegram.

![NusaShell — models and agents converging into one local workspace](assets/banner.webp)

## See it at work

<video src="assets/media/nusashell-tour.mp4" poster="assets/media/nusashell-tour-poster.jpg" controls muted playsinline preload="metadata" width="100%"></video>

A one-minute tour recorded in the WebUI. Every turn in it is a real run: the model reads the repository, reruns its checks, opens a browser tab, and answers from the phone. Parts are sped up to keep it short; the long waits are labeled with their real time.

## Start with a working conversation

Follow these short tutorials in order. You will install NusaShell, connect one runtime, and send your first message.

1. [Install and open NusaShell](tutorials/first-run.md)
2. [Connect an API model](tutorials/connect-a-model.md), [use an ACP agent](tutorials/use-an-agent.md), or [run a model on this computer](tutorials/local-models.md)
3. [Start a conversation and choose its runtime](tutorials/connect-a-model.md#choose-a-model)

## Then make it yours

- Keep related conversations and working folders together with [projects](tutorials/projects-and-folders.md).
- Let a lead model plan and review while a sidekick does the work, in a [fusion](tutorials/fusions.md).
- Keep an answer coming when a model is out of quota or down, with a [model combo](tutorials/combos.md).
- Run models on your own computer with [llama.cpp](tutorials/local-models.md).
- Generate media directly in a [studio room](tutorials/studio.md).
- Continue work from [WhatsApp or Telegram](tutorials/chat-channels.md).
- Let any thread find and summarise your [email](tutorials/email.md).
- Let a conversation use the [built-in browser](tutorials/browser.md).
- Let a thread [see this computer's screen and use its mouse and keyboard](tutorials/computer-use.md).
- Start recurring work with [automations](tutorials/automations.md).
- Run your own command before a message is accepted, before or after a tool runs, or when the model is about to finish, with [hooks](tutorials/hooks.md).

## How NusaShell fits together

A conversation is the shared workspace. Choose a provider and model, or an ACP agent, for each turn. NusaShell keeps the transcript and project context while the selected runtime produces the answer and uses its available tools.

## Studio rooms

A new conversation can run as **Agent** or as a **Studio** room — image, video, speech, or music. Agent is the ordinary conversation runtime. A studio room calls the selected media model directly, without an LLM step, tools, a persona, memory, or workspace-context assembly.

Inside Studio, each creation task names the model that would serve it, filtered by the models' declared types. The generation chip carries everything else the request needs: the model pick, request parameters (aspect ratio, size, count, video duration and audio), and the model's capability-checked options, which start from the model's saved options in Settings → Models. Changing the model resets the options to the new model's saved ones; parameters stay unchanged.

Generated files are written under the boss workspace in `image/`, `video/`, `music/`, or `audio/` after the room's kind — speech lands in `audio/` — when the room has no workspace of its own. The assistant answer embeds the generated media in the transcript. The [studio tutorial](tutorials/studio.md) walks through a room from the first prompt to regeneration.

The [reference guides](cli-guide.md) explain setup and the command line. If you want to understand or extend the implementation, start with [architecture](architecture.md).

## About this guide

These pages describe the released behavior in this repository. The guides are written and reviewed alongside the product; GitHub Actions checks the documentation build on pull requests and, when the guide inputs change, publishes updates to GitHub Pages as part of release publication.
