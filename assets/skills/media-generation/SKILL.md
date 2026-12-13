---
name: media-generation
description: Use when making or editing images, video, or speech with NusaShell's media tools — generate_image, generate_video, speak, transcribe. Covers checking the assigned models with media_models before a paid call, turning a brief into a prompt, keeping a series consistent, iterating from earlier results, and checking what came back before reporting it.
metadata:
  short-description: Make images, video, and speech with the media tools
---

# Media generation

The media tools run on the models the owner assigned in Settings → Models.
Every call costs money, and a video takes minutes, so check the model and
settle the brief before generating.

In an ACP room the same tools arrive through NusaShell's built-in `media`
MCP server under these names; `media_models` is its only read-only tool. A
result names each saved path, and a small image also comes back inline —
video and audio never do.

## 1. Check the model first

Call `media_models` before the first generation in a thread, and again after
a refusal.

- If the role is not `ready`, tell the owner its `problem`, which names what
  to fix in Settings, and stop there. Do not work around a missing model with
  a script, an API key, or another service.
- `inputs` says what the model reads besides text. Pass `references` to
  `generate_image` only when it lists `image`. Pass `first_frame`,
  `last_frame`, or audio/video references to `generate_video` only when it
  lists that kind.
- `options` lists what each upstream takes. Use only the listed values for
  `aspect_ratio`, `size`, `resolution`, and `duration`. When nothing is
  listed, leave those fields out so the model uses its defaults. Do not guess
  a value.
- `savedOptions` and `pinnedUpstream` are the owner's choices. For an image
  or video they ride every request and a call cannot change them; for speech
  and speech-to-text they only fill a field the call leaves out, so passing
  `voice`, `instructions`, or `speed` (or `language` and `prompt`) wins. If a
  saved option blocks what the owner wants, say which one and that it is set
  in Settings → Models, on the role's tab.

## 2. Settle the brief

Before generating, make sure you know:

- what it is for, and where it goes: a feed post, a story or short, a
  thumbnail, a slide, a site hero, or print;
- the format that destination needs: 9:16 for stories, reels, and shorts;
  1:1 or 4:5 for a feed; 16:9 for video, slides, and thumbnails;
- the subject and the message, any exact text that must appear, and the
  style or brand to follow;
- how many to make, and what must not appear.

Infer what the request and the thread already say. Ask once, in one message,
only about a gap that would change the result. Otherwise state your
assumptions and go.

## 3. Write the prompt

- **Image:** go in this order: subject, setting, composition and framing,
  lighting, style or medium, then details. Say what to include rather than
  what to avoid. Put text that must appear in quotes, keep it short, and give
  its placement.
- **Edit from references:** say what changes and what stays the same, for
  example "keep the face, pose, and background; change the jacket to navy
  wool".
- **Video:** describe one shot. Say what moves, how the camera moves (static,
  slow push-in, pan, handheld), and the pacing, and keep the action to what
  fits the duration. For control over the look, make the still first with
  `generate_image`, then pass it as `first_frame`.
- **Speech:** `text` is exactly what is said; write numbers, acronyms, and
  names the way they should sound. `instructions` carry the tone, pace, and
  accent. Split long scripts at paragraph breaks.

## 4. Keep a series consistent

For a set of images, a storyboard, or a clip sequence:

1. Make one key image, and get the owner's approval on it when the set is
   large.
2. Pass its saved path as a reference to every later image, and as the
   `first_frame` of each clip.
3. Repeat one fixed style phrase in every prompt, word for word.

## 5. Iterate without starting over

- The result names each saved path. Reuse it as a reference instead of
  regenerating from scratch.
- Change one thing per round, so you know what fixed or broke it.
- Use `count` (up to 4) to explore directions on images. Then refine the one
  the owner picks.
- Never loop on video. Agree on the brief and the first frame, render once,
  and ask before rendering again.

## 6. Check before reporting

- Look at the attached images: is the text spelled right, are hands and
  faces whole, are the format and crop right, does it match the brief, and
  are there unwanted artifacts? Fix what is wrong before you show it.
- A video's frames may not be visible to you. Report what you asked for and
  the path, and say that you could not inspect it.
- Give the owner the saved paths. When the media belongs to the project, copy
  it into the workspace with `exec` and name where it went.

## 7. Transcribe

Use `transcribe` for captions, notes, or a script from audio or video. Put
names and jargon in `prompt` so they are spelled right. Set `language` when
you know it.

## 8. Limits

Do not make a likeness of a real, identifiable person without the owner
confirming they have consent. Do not imitate another party's logo or brand
as if it were the owner's. Do not make content meant to pass as a real
photograph of a real event. The owner's own assets, likeness, and brand are
fine to use.
