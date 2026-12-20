# Create images, video, speech, and music in a studio room

A studio room calls a media model directly: you describe what you want, and the answer is the generated image, video, or audio — no LLM step in between, no tools, memory, or persona. The room's kind is chosen when the thread starts and stays fixed.

## Start a studio room

On the new-thread screen, pick **Studio** in the control above the thread — **Agent** is the ordinary conversation runtime — then pick the creation task: **Image**, **Video**, **Speech**, or **Music**. Each task card names the model that would serve it right now, so the choice never promises a generation no configured model can run. The question over the composer changes with the task: *What should we draw?*, *What should we film?*, *What should it say?*, or *What should it sound like?*

A task whose card reads **No model** has no usable model yet. You can still choose it — the screen says what is missing and links to **Settings → Models**, where configuring one makes the task live — but the composer cannot send. The task and model choice survives switching back and forth between Agent and Studio, and so does the draft.

![A new studio thread: the Agent/Studio control, the four task cards naming their models, and the composer with its generation chip](../assets/webui/studio-image-home.png)

The persona chips show in Agent mode only; a studio room has no persona to apply. Once the first message is sent, the room keeps its kind — an image room stays an image room.

## Pick a model

The task card names the model the task would use — the room's own pick once one is set, else the configured role or the first catalog model that fits. To change it, open the generation chip in the composer and use the panel's **Model** section: it lists only models that serve the room's kind — image models in an image room, and so on — including media models that are not listed for chat. If the list is empty, add one first: see [connect a model](connect-a-model.md) and **Settings → Models**, where a model's type decides which rooms it appears in. Switching the model updates the task card, the accepted references, and the panel's controls at once. To generate one file from a terminal or script without a studio room, use `nusashell create` — see the [CLI guide](../cli-guide.md#media-and-utility-calls-describe-embedding-rerank-create).

## Set the generation

The **generation chip** in the composer names the model and summarizes what the next request carries; select it to open the panel. The summary reads *Default* until something is set.

![The generation panel for an image model: request parameters above, capability-checked model options below](../assets/webui/studio-generation.png)

The panel has two parts:

- **Parameters** are the request's own fields. Image: aspect ratio, size (such as `1024x1024` or `2K`), and count up to four. Video: aspect ratio, resolution, duration in seconds, and whether to generate audio. Speech and Music have no parameters.
- **Model options** are the values the model reports it takes — quality, background, output format, a voice for speech, and the like — checked against the model's capabilities, with an optional endpoint pin on providers that route between upstreams. They start from the model's saved options in **Settings → Models**, but editing them here changes only this room; nothing is written back to the catalog.

Changing the model resets the model options to the new model's saved ones — one model's options mean nothing on another. Parameters stay as you set them. Everything in the panel rides with every send, so regenerating uses the same values.

## Attach references

What the paperclip accepts depends on the kind and the model:

- **Image:** reference images, and only when the selected model takes image input.
- **Video:** a first frame, a last frame, or an audio track. The first image becomes the first frame, the second the last frame.
- **Speech:** no attachments — the input is the text itself.
- **Music:** one reference image, and only when the selected model takes image input.

## Choose the output folder

Generated files land in the room's working folder. A room without one uses `<NusaBoss workspace>/image`, `video`, `music`, or `audio` after its kind — speech lands in `audio`. The **Output** tab of the generation chip's panel picks another folder; the chip's tooltip names the default while none is chosen.

## Read the result

The answer embeds the generated media at message size: images inline, video and audio playable in place. While a video generates, its progress arrives as notices in the thread. **Regenerate** on the latest answer runs the same prompt again through the edit path, with the parameters and options the room carries then — so adjust the generation panel first if you want a different outcome.

## On a phone

The generation settings live in the thread-settings chip on the composer's control row. Its label shows the model and a short summary of the generation settings. Open the chip and its **Generation** tab holds the model, the parameters, and the options. The **Output** tab sets the output directory for a studio room, in the same chip.

## Offline speech licences

NusaShell can install offline speech on demand: whisper.cpp for transcription and piper for text-to-speech. The app downloads each component from upstream at install time; nothing is bundled in the repository or in release artifacts. The licence record for every catalog component lives in [Media](../media.md#offline-speech-licences).

## Related guides

- [Connect a model](connect-a-model.md)
- [Work in a persona](personas.md)
- [Organize work with projects](projects-and-folders.md)
