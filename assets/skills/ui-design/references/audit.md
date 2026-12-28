# Audit

An audit is a short list of real problems in order of harm, not a tour of
principles. Work on the rendered product. If you have only code or a picture,
say so and mark what you could not see.

## Order of work

Stop polishing when you find a problem at a higher level; it usually changes
everything below it.

1. **Purpose.** Look for five seconds, then state what the screen is for and
   what to do next. Compare with the brief. If there is no brief, write the one
   the screen implies and label it as inferred.
2. **Task.** Complete the main task with realistic data. Count the steps,
   decisions, and things to remember from an earlier screen.
3. **Failure.** Block or delay the request, send an empty list, let the session
   expire, press the button twice, go back in the middle, reload with a draft.
4. **Reach.** Smallest size, short window, 200% text, keyboard only.
5. **Consistency.** Same thing, same name, same place, same component as its
   sibling screens.
6. **Finish.** Alignment, spacing rhythm, type scale, color.

## Run the probe (web)

`scripts/ui-probe.js` returns JSON. Evaluate the file in the page with whatever
browser tool you have, at every size you test, and again with a dialog or menu
open. If the page's security policy blocks it in the console, use the tool's
own evaluate function.

- `wide`: the page scrolls sideways, and the likely elements.
- `clipped`: text cut off by its box.
- `small`: targets under 24×24 CSS px with another target too close.
- `covered`: controls whose center is under something else.
- `unnamed`: controls without an accessible name.
- `contrast`: text under the minimum on a plain background.
- `unknownContrast`: count of texts on an image or gradient. Check by eye.
- `iosZoom`: text fields under 16 px.

Look at each finding before you report it. An ellipsis may be deliberate, and a
control under an open menu is meant to be covered. The probe cannot see inside
closed shadow roots or other frames, hover and focus styles, or meaning.

## Severity

| Level | Meaning |
|---|---|
| Blocker | Some people cannot finish the task, or work or money is lost |
| Major | They finish with errors, a workaround, or help |
| Minor | Slower or unclear, but they recover alone |
| Polish | Appearance only |

Rate by harm and by how many people meet it, not by how easy it is to fix.

## Report

Start with the verdict in two sentences: can people do the job, and what to fix
first. Then give at most ten findings, worst first, each in this form:

    [Major] Checkout, 360×800, keyboard open
    Seen: "Pay" is under the keyboard; the page does not scroll to it.
    Harm: people think the form is stuck and leave with a full cart.
    Fix: let the form scroll and keep "Pay" after the last field.
    Check: focus the last field on a phone; "Pay" is reachable.

- One cause, one finding. List the other places it appears in the same entry.
- Separate what you saw from what you infer. Do not invent user research, and
  do not quote a principle as if it were evidence.
- Suggest the smallest fix that removes the cause. Offer a redesign only when
  the first two levels fail, and then say what stays.
- Keep taste apart, under "Optional". Leave it out when there are blockers.
- Name what works and must not be lost in the fix, in one line.
- End with what was not checked.

After fixes, repeat the exact check from each finding. "Changed" is not "fixed".
