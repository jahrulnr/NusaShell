---
name: media-generation
description: Write and refine prompts for images, photo edits, video, and music. Use for creative briefs, reference-driven edits, storyboards, and copy-ready prompts, or to generate images, video, and speech or transcribe audio with NusaShell's media tools. Not for LLM system prompts.
metadata:
  short-description: Write media prompts and run NusaShell media tools
---

# Media generation

## Start with the requested deliverable

A generated file already plays inline in the reply. When you keep reworking a local
page, image, or storyboard with the owner watching, open it with `browser_open_file`
and keep it open.

- **Prompt, prompt revision, or storyboard:** return the requested text. Do not call `media_models` or render anything.
- **Image, photo edit, video, speech, or transcription using NusaShell:** read [NusaShell media tools](references/nusashell-tools.md) and check `media_models` before the first media request in the thread and after a refusal. Read the relevant creative playbook too if you need to write a prompt.
- **Music:** use the music playbook to write a prompt. NusaShell generates music with the `generate_music` tool when the Music model is set; `speak` is not a substitute. If the user asks for an actual asset and no authorized, compatible tool is available, explain the limitation and offer the prompt. Do not switch services silently.

## Pick the creative playbook

Read the primary reference; add a second only if it solves a different part of the brief (e.g. photo editing for the operation and commercial visuals for product fidelity).

| When the request is about | Read |
|---|---|
| Portraits, fashion, headshots, character photos, pose sheets, or photoreal scenes | [Photography](references/photography.md) |
| Product listings, packshots, brand campaigns, ads, social creative, or website heroes | [Commercial visuals](references/commercial-visuals.md) |
| Retouching, restoration, object removal, compositing, background swaps, or canvas extension | [Photo editing](references/photo-editing.md) |
| Illustration, concept art, icon families, infographics, diagrams, or slide visuals | [Illustration and information design](references/illustration-and-diagrams.md) |
| Text-to-video, animating a still, clip sequences, or storyboards | [Video](references/video.md) |
| Songs, instrumentals, jingles, loops, or scores | [Music](references/music.md) |

## From brief to prompt

1. **Lock the essentials.** Capture the destination, subject or message, format, number of variants, hard constraints, and what is free to vary. Inspect supplied references when possible and assign each a role (e.g. photo 1 is the base, photo 2 controls the jacket only). Don't invent references or claim to have inspected missing inputs. Ask one focused question only if a missing decision or input blocks a meaningful result; otherwise proceed with a brief assumption if it matters.
2. **Describe the result.** Specify composition and visible details for a new image; target, change, and preservation for an edit; action over time for video; arrangement and sound for music. Prefer concrete, positive directions over stacked adjectives or generic exclusions. Quote exact copy, dialogue, or lyrics and preserve their language. Match the user's language unless another is requested or required by the target.
3. **Separate prompt from controls.** Use portable natural language when the target is unknown. For a named target, use only the fields and reference types supported by that model and surface (app or API). Put supported aspect ratio, duration, masks, lyrics, or exclusions in their own controls where applicable. Don't invent flags or promise exact results from a prompt.
4. **Iterate from what worked.** For a correction, keep the approved input and repeat the constraints that must not change; fix the smallest useful thing. For deliberate alternatives or a full redesign, vary meaningful dimensions and name what changed. Across a series, keep approved subject and style anchors consistent.

For prompt-only work, put the copy-ready prompt first; list inputs, settings, or editor steps separately only if useful. When exact text, diagram connections, duration, or unchanged pixels matter, identify what needs checking or finishing in an editor rather than promising the generator will get it right.
