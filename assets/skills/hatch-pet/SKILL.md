---
name: hatch-pet
description: Create, repair, review, and package an animated desktop pet for NusaShell Desktop from a concept, brand, or reference art. Use when the owner asks to "hatch a pet", "buat pet", "bikin maskot desktop", turn a character or logo into a pet, or fix a pet made here. Makes paid images with the owner's image model. Not for a single picture or a mascot that is not a desktop pet.
license: Apache-2.0 (LICENSE.txt)
metadata:
  short-description: Create an animated desktop pet
---

# Hatch pet

Make a pet that **Settings → Desktop pet** in NusaShell Desktop can wear. A pet is one sprite sheet and a `pet.json`, in the format ChatGPT desktop uses, so the same folder works there too. Every new pet is sprite version 3: four frames per animation, eight run directions, and sixteen gaze poses.

Everything the owner gives you is optional. Infer a missing name from the concept, brand, or reference file names, or choose a short friendly one. Infer a missing description the same way. Without reference images, generate the base pet from text first, then use that base as the reference for everything after it. For a bare brand, company, or product name, read [brand discovery](references/brand-discovery.md) first.

Continue or repair a run from its saved originals, prompts, and review decisions. A version 1 or 2 pet cannot be upgraded: hatch a new one in a new run directory, with the old art as an identity reference, and keep the original.

References: [animation rows](references/animation-rows.md), [package contract](references/pet-contract.md), [gaze mechanics and QA](references/gaze-qa.md), [QA rubric](references/qa-rubric.md).

## Before the first image

A clean run makes five images: the base, three animation panels, and the gaze grid. Left-facing art and repairs add more. Each is a paid call, so tell the owner the count and the model before you start.

Call `media_models` with role `image` and check all of these:

- `ready` is true.
- `inputs` includes `image`. Every job after the base sends references.
- `savedOptions.background` is `transparent`, and `savedOptions.output_format`, when present, is `png` or `webp`. A call cannot set these. If `background` is listed under `options` but not saved as `transparent`, ask the owner to set **Background** to **Transparent** on the Image tab of **Settings → Models**, and to put it back after the hatch, since it applies to every image they make. If it is not listed, this model cannot make a pet; ask the owner to choose one that offers it.

Stop until all three hold. Do not switch to another service or script, and do not remove a painted background, recolor edges, or add alpha yourself.

Then set up the shell. The scripts need Pillow, which NusaShell's own Python has:

```bash
PYTHON=/absolute/path/to/nusashell-python   # the Python path you got with this skill
SKILL_DIR=/absolute/path/to/hatch-pet   # the folder this SKILL.md is in
"$PYTHON" -c "import PIL"
```

If you got no Python path, make a virtual environment outside the workspace, install `pillow` there, and point `PYTHON` at its interpreter. Script names below are short for `"$PYTHON" "$SKILL_DIR/scripts/NAME"`. Keep the run directory outside any repository unless the owner wants the working files there.

## Generating images

`pet_jobs.py request` prints the exact `generate_image` arguments for a job: `prompt`, `references` in the order the prompt relies on, and `aspect_ratio`. Pass them unchanged, except to drop `aspect_ratio` when the model refuses it. Do not add `count`, and do not rewrite the prompt.

Use a subagent per image job when you have them, so the pictures stay out of this conversation; have it return only the saved path and a one-line note. Otherwise run the jobs yourself. Either way you own the manifest, the extraction, the repair decisions, and the packaging.

Check every returned image for a painted background as well as running the alpha check below: transparent margins can surround a painted panel. When an image comes back opaque, fails the alpha check, or shows a painted background, keep it and ask the owner before paying for another.

## Hatch and repair

Make every image, including repairs, with `generate_image`. For fresh and resumed jobs, use the arguments printed by `pet_jobs.py request`: `pet_jobs.py request --run-dir RUN --job JOB_ID` for a job in the manifest, or `--job-file FILE` for one a planner returned.

1. Run `prepare_pet_run.py --pet-notes "<concept>" --output-dir RUN` with a new run directory. Add `--pet-name`, `--description`, `--reference IMAGE` (repeatable), and `--style-preset` when you have them. Read the jobs and their dependencies in `image-jobs.json`. When resuming a current-format run, use the saved job IDs, artifacts and review decisions. Check which outputs and reviews exist before making another image request.

2. Preserve and [check the base](#preserve-and-check-each-original). Copy the approved base to its job output and `references/canonical-base.png`. Then generate three independent 1024×1024 panels, each with four action rows and four poses per row. Preserve each panel at the job’s original output path, including rejected panels needed for repair planning. Extract it with `pet_frames.py extract --run-dir RUN --image ORIGINAL --states STATE ...`, using the job's state order. Keep the accepted strips if a sibling fails.
3. Inspect the loops at pet size with `preview_pet.py --run-dir RUN`. For vertical and diagonal drags, check that the pet’s leading end points toward the corresponding screen edge or corner in the top-down view. Left and right use the side profile. Review the side run and both right-facing diagonals separately for changes to markings, props, and gait when mirrored. Write a JSON object mapping `running-left`, `up-left`, and `down-left` to `mirror` or `generate`. Pass it to `pet_jobs.py left-batch --run-dir RUN --decisions FILE`. If a job is returned, save its JSON, generate its requested left-facing strips, and extract its saved output with `pet_frames.py extract --run-dir RUN --job-file JOB`. The job supplies the source image and the ordered state names.
4. Check each failed strip against its source and correct extraction issues locally first. For a four-strip square, follow [Animation repairs](#animation-repairs). For an individual strip or a left-facing batch, use `pet_jobs.py repair --run-dir RUN --state STATE --reason "<observed defect>"` for each failed state. Extract and review each replacement. Renew mirror decisions when a source gait changes.
5. Build the standard atlas with `pet_frames.py compose --run-dir RUN --mirror-decisions FILE --standard-only --output RUN/final/standard.png`. Write `qa/look-mechanics.md` describing how this pet looks around ([gaze mechanics](references/gaze-qa.md#gaze-mechanics)). Request `look-grid` with `pet_jobs.py request --run-dir RUN --job look-grid`. Send the printed prompt and references to `generate_image` together. The 4×4 grid contains 16 static poses, read left to right and top to bottom in clockwise 22.5° steps, starting at screen-up. Preserve the returned PNG at `originals/look-grid.png`.
6. Run `gaze_grid.py --run-dir RUN`. It extracts the foreground from each original-resolution tile and registers the poses against the approved idle. Check `qa/look-grid-extraction.json` for rejected headings. When the grid fits, run [gaze QA](references/gaze-qa.md#gaze-qa) on `final/spritesheet-extended.png`. Check the 16 headings in order at pet size using the [intermediate gaze review](references/gaze-qa.md#reviewing-intermediate-gaze-poses). A confirmed wrong-facing pose, ambiguous cardinal, clipped silhouette, or broken attachment requires repair.
7. Put only failed headings and their observed defects in a JSON object, for example `{"202.5": "Muzzle turns screen-right instead of slightly screen-left."}`. Run `pet_jobs.py gaze-repairs --run-dir RUN --failed FILE`. For each returned job, save its JSON and send the arguments from `pet_jobs.py request --run-dir RUN --job-file JOB`. Preserve each original at its job’s `output_path`, copy the selected repair to `decoded/look-repairs/LABEL.png` using the job’s `direction`, then rerun `gaze_grid.py --run-dir RUN`. Recheck replacements at pet size and in sequence. Unreplaced grid poses keep their size. If a later repair replaces a neighbor used to size an earlier repair, recheck both. Re-run gaze QA on the assembled result before packaging.
8. Compose the final sheet with `pet_frames.py compose --run-dir RUN --mirror-decisions FILE --gaze-atlas RUN/final/spritesheet-extended.png --output FINAL.png --webp-output FINAL.webp`. Validate it with `validate_atlas.py FINAL.webp --require-v3`. Run `preview_pet.py --run-dir RUN --atlas FINAL.webp` and inspect all loops, all eight headings, the idle-to-jump landing, and all 16 look poses. After approval, run `package_pet.py --run-dir RUN --atlas FINAL.webp`. This publishes the exact approved WebP and its V3 manifest to NusaShell Desktop's pet library and prints the folder.

### Animation repairs

Record the square’s failed states and their observed defects in a JSON object. Run `pet_jobs.py animation-repairs --run-dir RUN --batch JOB_ID --failed FILE` to plan one repair per failed strip. Keep the passing strips. Add `--shared-background "<observed backdrop>"` only when the same background makes all four strips unusable. Confirm it on the original image. Four extraction errors alone can have different causes.

Send each returned job through `pet_jobs.py request --run-dir RUN --job-file FILE` after any required background-repair approval. The planner saves the one square retry as `qa/JOB_ID-background-retry.json`. On resume, check whether it was sent. Use the returned image if there is one, and send the saved job only if it never was. Save the replacement at its own output path. Extract and review it with the same checks, then pass its job ID and current failed states to `animation-repairs`. From then on, extract and review only the repaired strips, even if all four needed repair.

## Preserve and check each original

Save each returned file before accepting or rejecting it, on an attempt path separate from the job's output. This works for the base, panels, and single repairs.

```bash
RUN_DIR=/absolute/path/to/run
JOB_ID=<job-id>
SOURCE=/absolute/path/to/generated.png
mkdir -p "$RUN_DIR/originals/$JOB_ID"
ORIGINAL_DIR=$(mktemp -d "$RUN_DIR/originals/$JOB_ID/attempt-XXXXXX")
ORIGINAL="$ORIGINAL_DIR/$(basename "$SOURCE")"
cp "$SOURCE" "$ORIGINAL"
"$PYTHON" - "$SKILL_DIR" "$ORIGINAL" <<'PY_ALPHA'
import sys
from pathlib import Path
from PIL import Image

sys.path.insert(0, str(Path(sys.argv[1]) / "scripts"))
from extract_strip_frames import load_native_alpha_image

source = Path(sys.argv[2])
with Image.open(source) as image:
    load_native_alpha_image(image, source)
PY_ALPHA
```

For a panel or repair whose job specifies an `originals/` output, keep the returned image at that exact path even if its background fails. The repair planner reads it there. Keep the attempt copy and its recorded rejection. For the base, copy to `decoded/base.png` and `references/canonical-base.png` only after alpha and visual checks pass. Promote individual strips or headings to accepted artwork only after their own checks. Use the emitted job JSON for each repair. Record completion after that output passes its stage checks. If `generate_image` fails without returning an image, retry the same job once with its original arguments. When it is unclear whether an attempt went through, look for its image before sending it again.

## Pet-Safe Styles

Default style is `auto`: infer the pet's style from the owner's request and references, then preserve that style across every row. If the owner names a style, honor it. Supported style presets include `pixel`, `plush`, `clay`, `sticker`, `flat-vector`, `3d-toy`, `painterly`, `brand-inspired`, and `auto`.

Any style is acceptable when it remains pet-safe:

- compact whole-body silhouette readable inside a `192x208` cell
- consistent face, proportions, material, palette, and props across all rows
- real transparency with no painted background
- details large enough to read at pet size
- no text, labels, UI, or readable logos unless the owner provides approved reference art and asks for them

Non-pixel styles are first-class. Plush, clay, sticker, vector, 3D toy, painterly mascot, ink, and brand-inspired looks should be accepted when they satisfy the atlas and readability constraints.

## Transparency And Effects

Pet rows are processed into transparent `192x208` cells. Every generated pixel outside the sprite must already be fully transparent; preserve genuine translucent sprite edges. Prefer pose, expression, and silhouette changes over decorative effects.

The deterministic raster pipeline validates original encoded alpha before converting or extracting pixels. It uses the encoded alpha instead of removing pixels by background color. Do not key a color, suppress spill, recolor edges, or infer alpha from background RGB. Hidden RGB under alpha zero is not visible artwork; judge suspected colored edges after correct alpha compositing.

Fully transparent pixels are allowed outside the sprite silhouette, in unused cells, and in intentional negative-space openings that are part of the pet's design, such as loops or holes in a ribbon body. Reject any generated or repaired cell with accidental 100%-transparent holes inside a filled body, including horizontal bands, seam rows, scanline-like gaps, sliced-tile boundaries, or "see-through" interior stripes. Inspect suspect cells on a high-contrast background or alpha mask before accepting them; ordinary atlas validation is not enough when the hole is inside the silhouette.

Allowed effects must satisfy all of these conditions:

- The effect is state-relevant and helps explain the animation.
- The effect is physically attached to, touching, or overlapping the pet silhouette, not floating nearby.
- The effect is inside the same frame slot as the pet and does not create a separate sprite component.
- The effect is opaque, hard-edged enough for clean extraction, and stays within the existing pet palette.
- The effect is small enough to remain readable at `192x208` without clutter.

Avoid these by default because they usually break alpha preservation or component extraction:

- wave marks, motion arcs, speed lines, action streaks, afterimages, blur, or smears
- detached stars, loose sparkles, floating punctuation, floating icons, falling tear drops, separated smoke clouds, or loose dust
- cast shadows, contact shadows, drop shadows, oval floor shadows, floor patches, landing marks, impact bursts, glow, halo, aura, or soft transparent effects
- text, labels, frame numbers, visible grids, guide marks, speech bubbles, thought bubbles, UI panels, code snippets, checkerboard transparency, white backgrounds, black backgrounds, or scenery
- stray pixels, disconnected outline bits, speckle/noise, cropped body parts, overlapping poses, or any pose that crosses into a neighboring frame slot

State-specific guidance:

- `idle`: keep this calm and low-distraction. Use only subtle breathing, a tiny blink, a slight head or body bob, a very small material sway, or another quiet persona-preserving motion. The loop must still contain visible micro-variation; do not accept four effectively identical frames. Do not show waving, walking, running, jumping, talking, working, reviewing, emotional reactions, large gestures, item interactions, or new props.
- `waving`: show the wave through paw, hand, wing, or limb pose only. Do not draw wave marks, motion arcs, lines, sparkles, symbols, or floating effects around the gesture.
- `jumping`: show vertical motion through body position only. Do not draw shadows, dust, landing marks, impact bursts, bounce pads, or floor cues.
- `failed`: tears, attached smoke puffs, or attached stars are allowed if they obey the allowed-effects rules; do not use red X marks, floating symbols, detached smoke, detached stars, or separate tear droplets.
- `waiting`: show that the assistant needs approval, help, or an answer through an expectant asking pose. Keep it distinct from ordinary idle and review.
- `running`: show active task work, processing, thinking, scanning, typing, or focused effort. Do not show literal foot-running, jogging, sprinting, treadmill motion, raised knees, long steps, pumping arms, directional travel, speed lines, dust clouds, floor shadows, motion trails, or detached motion effects.
- `review`: show focus through lean, blink, eyes, head tilt, or paw/hand position. Do not add magnifying glasses, papers, code, UI, punctuation, symbols, or other new props unless they already exist in the base pet identity.
- `running-right` and `running-left`: show directional drag movement through body, limb, and prop movement only. `running-right` must face and travel right; `running-left` must face and travel left. Their cadence must visibly alternate across the loop rather than repeating one nearly static stride. Do not draw speed lines, dust clouds, floor shadows, motion trails, or detached motion effects.

## Progress, time, and repairs

Keep the owner informed as you prepare the pet, approve the base, review its poses and package it. Start a repair at the affected stage. Run up to three independent image jobs concurrently while ready work remains. Only the base may be prompt-only.

Aim to complete a normal pet run within 30 minutes while preserving every mandatory acceptance criterion. Treat this as a planning target and an incentive to maximize validated progress per minute, not as permission to weaken QA or package a failing pet.

At the start of the run, allocate an approximate budget:

- preparation: 2 minutes
- base image: 3 minutes
- standard rows: 10 minutes
- look directions: 8 minutes
- final QA and packaging: 5 minutes
- buffer: 2 minutes

Start deterministic checks as soon as each dependency is ready, and record actual stage plus repair time. Prefer character and prop constructions that naturally satisfy cell geometry, transparency, component connectivity, and direction semantics; identify likely conflicts such as open interior gaps, detached parts, thin connectors, asymmetric props, or ambiguous faces before row generation.

After every failed attempt:

1. Classify the failure as visual semantics, identity, source-edge geometry, component connectivity, extraction, transparency, continuity, or final visual QA.
2. State the concrete evidence and the root condition the next action will change.
3. Use a deterministic correction for deterministic failures before regenerating imagery.
4. Regenerate only when the source visual is genuinely wrong, and preserve every property that already passed.
5. Compare the new result with the previous one. A repair counts as progress only when it reduces the number or severity of failures without breaking a previously passing gate.

If the same cause recurs twice, use the saved evidence to change strategy. For example, clarify the physical cue for a gaze repair, simplify the problematic movement, or correct a deterministic extraction issue. Recheck previously accepted artwork affected by the change.

Use elapsed-time checkpoints:

- At 15 minutes, verify the run is on pace and that the remaining dependency path is bounded.
- At 25 minutes, prioritize the shortest quality-preserving path through remaining blockers and avoid optional polish.
- At 30 minutes, continue only when the remaining work is clearly converging and bounded, such as final validation, one targeted repair, or packaging.
- Keep recording elapsed time, retries, validation failures, and QA cost throughout the run, but do not pause or stop solely because elapsed time crosses 45 or 60 minutes. Continue until the pet passes, the owner cancels, or a genuine external blocker prevents further progress.

Never use the time target to skip blind direction QA, labeled semantics, continuity review, atlas validation, original-alpha validation, final visual QA, or any other acceptance criterion.

## Final review and handoff

Review the encoded 17-row WebP at pet size, including all eight run headings, the jump landing, loop timing, and the 16 gaze poses.

`package_pet.py` installs into `pets/<pet-id>/` under NusaShell Desktop's data folder and prints the path: `%APPDATA%\nusashell-desktop` on Windows, `~/Library/Application Support/nusashell-desktop` on macOS, `${XDG_CONFIG_HOME:-~/.config}/nusashell-desktop` on Linux. It refuses a folder that exists, so a repaired pet goes to a new one: pass `--destination` with another folder name beside it and leave the original there. Never write into a pet folder by hand.

Show the owner the preview, then tell them to open **Settings → Desktop pet** and press **Use** on the new pet (reopen the page if it was already open). Pets run only in NusaShell Desktop, on Windows, macOS, and Linux with X11; elsewhere, hand over the pet folder. Remind them to put the image model's **Background** option back if they changed it.

Keep the originals, job manifest, look mechanics, mirror decisions, and reviewed frames, which a later repair needs. In the run summary record the final validation, the visual review, output paths, image calls, repairs, and anything unresolved.
