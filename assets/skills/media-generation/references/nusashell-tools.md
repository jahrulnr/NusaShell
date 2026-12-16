# NusaShell media tools

Use this playbook when actually rendering, synthesizing, or transcribing, not when writing a prompt for the user to run. The tools run on the models assigned in Settings → Models. Treat media requests as potentially paid; video can take minutes. ACP rooms reach the same tools through the built-in `media` MCP server where available.

## Check capabilities before sending media

Use the result from `media_models` for the requested role:

- If the role is not `ready`, tell the owner its `problem` and stop before generation. Don't work around it with a script, an API key, or another service. For a requested image or video, offer the prepared prompt if useful.
- Read `inputs` before attaching references. Send image `references` to `generate_image` only if the model accepts images. Send `first_frame`, `last_frame`, or audio/video references to `generate_video` only when supported. If a required reference is unsupported, explain that limitation instead of silently omitting it.
- Use only listed values for `aspect_ratio`, `size`, `resolution`, and `duration`; omit fields with no listed values to use the model default. Match the destination when the model allows it: e.g. 9:16 for vertical shorts, 4:5 or 1:1 for a feed, 16:9 for slides or wide video.
- Image and video `savedOptions` and `pinnedUpstream` are imposed by Settings → Models, not overridden by a tool call. For speech and transcription, saved options only fill omitted fields; explicit `voice`, `instructions`, `speed`, `language`, or `prompt` win where applicable. If a saved option blocks the brief, name it and point to the role's tab in Settings → Models.

## Send the right input

- **Image or video:** use the relevant creative playbook. To keep a series consistent, start from one approved key image when the set is large. Reuse it where supported and relevant. For a clip, pass the frame that should actually open that shot, not the same frame for every shot.
- **Speech (`speak`):** put what must be said in `text`, with names, numbers, and acronyms written as they should sound when needed. Use `instructions` for tone, pace, and accent. Split long scripts at natural boundaries if needed. If no cloud speech model is set, or the cloud call fails, speak uses the installed offline voice when one is ready. Its `voice` argument must match the installed voice.
- **Music (`generate_music`):** `prompt` (required) says what the music should sound like — genre, mood, instruments, tempo. `lyrics` (optional) is sung when given; leave it out for an instrumental track. `duration_seconds` (optional, 1 to 180) asks for a length; the model may return a shorter track. `reference_image` (optional) is a workspace image path the music should follow — send it only when `media_models` shows the model takes image input.
- **Transcription (`transcribe`):** use it to get text for captions, notes, or a script from audio or video. Set `language` when known; put names and jargon in `prompt` to help with spelling. When no cloud transcription model is set, transcription can run offline with the Whisper install in Settings → Models → Audio.

Before generating a real person's likeness, confirm their consent. Do not pass off another party's brand as the owner's, or a synthetic image as evidence of a real event.

## Inspect, iterate, and deliver

- Check the output against the brief before reporting: e.g. framing, text, likeness and artifacts for an image; motion continuity and sound for a video where inspection is available. State what you couldn't inspect instead of implying you verified it. Small images can come inline; ACP video and audio results are path-only.
- Reuse the approved result as a reference when making targeted edits. Image `count` (up to 4) can explore directions when the brief calls for options. An image model on a ChatGPT-plan provider makes one image per call. It is billed to the plan, not per image. Ask for variants one call at a time, and when it reports that the plan's usage limit is reached, tell the owner the reset time instead of retrying. For video, agree on the brief and any first frame, render once, and ask before another render. Never retry video automatically.
- Link the saved files in the reply. When the asset belongs in the project, copy it into the workspace and link the workspace path.
