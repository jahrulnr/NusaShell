# Gaze

Read this before writing `qa/look-mechanics.md`, and again when the grid is extracted. `PYTHON`, `SKILL_DIR`, and `RUN_DIR` are the ones set in SKILL.md.

## Gaze mechanics

Write `qa/look-mechanics.md` from the approved pet. Describe which landmarks lead the gaze, which stay planted, and how any prop moves or stays attached. Use viewer coordinates throughout. For example, up is 000°, right is 090°, down is 180° and left is 270°. Neutral has its own cell. Inspect the entire cycle, including the transition back to 000°.

## Reviewing intermediate gaze poses

Compare the previous, current, and next gaze poses at pet size, including the turn from 337.5° back to 0°. If the gaze progresses in the intended direction and the body stays planted, record a warning for a weak tilt or uneven head turn. A head can hold its angle for one step and turn farther on the next.

Fail a visible body jump. Name the heading and the landmark that jumps, such as a planted paw changing position, the stance suddenly narrowing, or the torso shifting in position or scale. A turning head can hide a paw or reveal more of one flank. When a body jump is the only reason for a repair, check the named transition against the ground contacts and torso at pet size. If only the head turn is uneven, record a warning. Repair the pose responsible for a confirmed jump. A visible reversal, wrong quadrant, ambiguous cardinal, clipping, or broken attachment still requires repair.

## Direction acceptance policy

Apply the [intermediate gaze review](#reviewing-intermediate-gaze-poses) to the ordered loop, including repair rechecks. Include those criteria in the instructions for any labeled or final visual reviewer.

Judge the completed 16-pose loop as an animation family. Cardinals must match their single axis exactly. Intermediate directions should preserve the intended axes, but isolated blind-review uncertainty is evidence for labeled loop review rather than an automatic regeneration trigger.

For a hard failure, repair the affected heading in the grid.

- a cardinal anchor is wrong or ambiguous: `000` up, `090` screen-right, `180` down, or `270` screen-left
- a blind cardinal classification contradicts or cannot confirm `000` up, `090` screen-right, `180` down, or `270` screen-left
- labeled normal-size review confirms that an intermediate pose points into the wrong principal quadrant, reverses the loop, or loses a required axis badly enough to read as a different direction
- the ordered loop visibly reverses, backtracks, crosses into the wrong principal quadrant, or contains a conspicuous snap, identity change, scale pop, registration jump, or broken prop attachment
- the source or atlas has a deterministic structural failure, or visual review confirms clipping, an accidental transparent interior hole, a seam band, replacement eyes, or a materially broken sprite
- whole-sprite rotation, deformation, or eye mechanics visibly break the pet's identity or make the motion feel incoherent

Review warnings do not require regeneration by themselves:

- an intermediate pose is similar to a neighbor, a diagonal cue is subtle, or the pet uses less body movement than the ideal mechanics plan
- blind reviewers disagree, return `ambiguous`, or produce an opposite-sign majority for an intermediate direction, provided labeled normal-size review confirms the intended direction and the ordered loop remains coherent
- continuity metrics report a diff, center, area, or alpha-hole candidate without a visible snap, pop, seam, or broken silhouette in the QA sheet or animation loop

Before accepting the gaze atlas, create a focused direction QA sheet showing the neutral/rest frame next to all 16 look cells, labeled by degree and expected direction, at pet size. Run the adjacent continuity measurement separately and treat its findings as motion-review evidence, not automatic direction failures.

Perform an explicit semantic review for every direction and record `pass`, `warning`, or `fail`, plus separate visible evidence for its horizontal and vertical axes. A warning may accept blind-review uncertainty for an intermediate pose when labeled normal-size review confirms the intended axes and the ordered loop remains coherent. It may not waive a wrong or ambiguous cardinal, a labeled wrong-quadrant pose, or a visible reversal. For a failed heading, generate a pose repair and rerun registration before reviewing it at pet size.

## Gaze QA

Use the registered 11-row intermediate for these checks. It contains all 16 gaze poses laid out in reading order.

```bash
GAZE_ATLAS="$RUN_DIR/final/spritesheet-extended.png"
"$PYTHON" "$SKILL_DIR/scripts/make_contact_sheet.py" \
  "$GAZE_ATLAS" --sprite-version 3 --output "$RUN_DIR/qa/contact-sheet-extended.png"
```

Create the focused direction QA sheet:

```bash
"$PYTHON" "$SKILL_DIR/scripts/make_direction_qa_sheet.py" \
  "$GAZE_ATLAS" \
  --output "$RUN_DIR/qa/look-directions.png"
```

Create the blind horizontal-and-vertical axis challenge and keep its answer key away from every reviewer:

```bash
"$PYTHON" "$SKILL_DIR/scripts/make_direction_blind_qa_sheet.py" \
  "$GAZE_ATLAS" \
  --output "$RUN_DIR/qa/direction-blind-pairs.png" \
  --answer-key "$RUN_DIR/qa/direction-blind-answer-key.json"
```

Get three isolated reviews that see only `qa/direction-blind-pairs.png`: three fresh subagents without this conversation's context, or, without subagents, three separate `nusashell describe --image "$RUN_DIR/qa/direction-blind-pairs.png" --prompt "..."` calls (each is a paid call to the owner's vision model, and needs **Send files to a model that can read them** switched on in **Settings → Models**). With neither, ask the owner to classify the pairs, save that as `qa/direction-blind-verdicts.json`, and skip the majority step. Never classify them yourself: you know the answers. Each row states whether to classify the horizontal or vertical axis. Every reviewer must classify A and B as `screen-left`, `screen-right`, `up`, `down`, or `ambiguous` as appropriate, without seeing degree labels, expected directions, the labeled direction sheet, the answer key, or another reviewer's verdicts. Have each one return a JSON object with one entry per pair, using the IDs `horizontal-1` through `horizontal-7` and `vertical-1` through `vertical-7`. This example shows the format for one pair. Each supplies its own judgments for all 14.

```json
{
  "pairs": [
    {
      "pair": "horizontal-1",
      "A": "screen-left",
      "B": "screen-right",
      "reason": "A’s muzzle points left and B’s points right."
    }
  ]
}
```

Save each verdict separately, then combine them by strict per-cell majority:

```bash
"$PYTHON" "$SKILL_DIR/scripts/combine_direction_blind_verdicts.py" \
  --verdicts "$RUN_DIR/qa/direction-blind-verdicts-1.json" \
  --verdicts "$RUN_DIR/qa/direction-blind-verdicts-2.json" \
  --verdicts "$RUN_DIR/qa/direction-blind-verdicts-3.json" \
  --json-out "$RUN_DIR/qa/direction-blind-verdicts.json"
```

Apply the hidden answer key only to the consensus verdict:

```bash
"$PYTHON" "$SKILL_DIR/scripts/validate_direction_blind_verdicts.py" \
  --answer-key "$RUN_DIR/qa/direction-blind-answer-key.json" \
  --verdicts "$RUN_DIR/qa/direction-blind-verdicts.json" \
  --json-out "$RUN_DIR/qa/direction-blind-validation.json"
```

The hidden answer key contains seven horizontal pairs and seven vertical pairs. The cardinal pairs (`000` vs `180` and `090` vs `270`) are hard gates: a mismatch or ambiguous majority keeps validation at `ok: false`. All intermediate pairs are review gates: mismatches, same-direction votes, and ambiguous majorities are preserved as warnings while validation remains `ok: true`. The blind pass is mandatory, but intermediate warnings are resolved by labeled normal-size loop review instead of repeated regeneration by default.

## Blind review severity resolution

After receiving a blind or final visual QA `pass`/`fail` result:

1. If it passes, continue immediately.
2. If it fails, inspect the reviewer's reasons, repair note, labeled direction sheet, `qa/direction-semantics.json`, and `qa/look-continuity.json` before regenerating anything.
3. Classify the failure as `major` or `minor`:
   - `major`: wrong or ambiguous cardinal; labeled normal-size review confirms a wrong principal quadrant or visible reversal; conspicuous snap, scale pop, identity change, broken attachment, clipping, interior seam/hole, or deterministic validation failure.
   - `minor`: exact pupil or nose placement differs from the numerical ideal; a near-vertical horizontal cue is subtle; isolated reviewers disagree or return `ambiguous`; an intermediate blind majority conflicts but the labeled ordered loop still reads correctly; continuity metrics warn without a visible defect.
4. Major failures require repair. Minor failures may be overridden and the run continues.
5. Record every override in `qa/blind-review-resolution.json` with `decision: "accept"`, `severity: "minor"`, the failed checks, the labeled/continuity evidence that makes them acceptable, and `reviewed_by: "agent"` or `"owner"`. Never override a major failure.

An override is a deliberate visual judgment, not a way to silence missing evidence. The blind sheet, consensus verdicts, validation output, labeled semantics, continuity report, and resolution file all remain in the final QA artifacts.

Measure adjacent direction continuity:

```bash
"$PYTHON" "$SKILL_DIR/scripts/measure_direction_continuity.py" \
  "$GAZE_ATLAS" \
  --json-out "$RUN_DIR/qa/look-continuity.json"
```

Visually QA `qa/contact-sheet-extended.png`, `qa/look-directions.png`, and `qa/look-continuity.json` before accepting. Inspect the 16 normal-size look cells as an ordered loop, not only as isolated stills. For every direction label, compare the expected direction to the visible gaze/body direction and record `pass`, `warning`, or `fail` in `qa/direction-semantics.json`. Reject only the hard failures in the direction acceptance policy. Record subtler semantic or metric concerns as warnings and accept them when the loop remains cohesive, readable, identity-preserving, and visually pleasing at normal pet size.

If a blind or final visual review returns `fail`, apply the blind review severity resolution before queuing a repair. Continue packaging when the failure is minor and `qa/blind-review-resolution.json` records the accepted override.
