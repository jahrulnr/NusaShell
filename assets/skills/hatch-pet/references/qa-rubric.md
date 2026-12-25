# Pet QA rubric

## Artwork and motion

- Confirm real transparency on each returned image and inspect the gaps for a painted backdrop.
- At pet size, check identity, markings, apparent size, palette, props, grounded feet, and four readable poses for each action. Inspect all eight movement directions, including approved mirrored loops.
- Watch idle → jump → idle to check the arc and the landing. Distinguish working, waiting, reviewing and failing. Reject missing or clipped artwork, copied guide marks, visible scale pops or a direction that reads incorrectly.

## Gaze

- Review every heading in the ordered loop at pet size, including 337.5° → 0°. Compare against the neutral frame on the focused direction sheet.
- Wrong or ambiguous cardinals, confirmed reversals, wrong quadrants, visible body jumps and broken attachment points require a repair. An uneven head turn or weak intermediate tilt can receive a warning when the body stays planted and the loop reads correctly.
- Use three isolated blind classifications, the labeled loop and the continuity report. Record each heading's expected and observed direction, verdict and reason in `qa/direction-semantics.json`. Inspect metric warnings visually. Have an independent reviewer or the owner confirm repairs.

## Repair and packaging

Repair an affected animation strip or gaze heading. A whole animation square may be retried once for a background defect shared by all four strips. Preserve the originals. After a repair, rebuild the affected outputs and recheck the ordered motion and final visuals.

Validate the final encoded WebP against the [package contract](pet-contract.md). Inspect that same file through `preview_pet.py --atlas` and package the approved file in a fresh destination.
