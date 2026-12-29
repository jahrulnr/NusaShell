---
name: ui-design
description: Use when designing, restyling, or auditing a screen, form, dashboard, page, or flow in any toolkit. Covers what comes first, layout across sizes, loading, empty and error states, accessibility, and interface copy, also for "make this look better", "why is this confusing", or "rapikan tampilannya". Not for logos, illustrations, or image prompts.
metadata:
  short-description: Design and audit screens people can use
  source: "Written for NusaShell. Accessibility thresholds from WCAG 2.2, https://www.w3.org/TR/WCAG22/ (W3C Document License), restated in our own words"
---

# UI design

A screen is finished when a person can do its job with real data, on a small
window, with a slow or failing backend, and without a mouse. A good-looking
screenshot of the happy path proves none of that.

`coding-workflow` covers how to change the code; `playrole` covers who delivers
what in a team. This skill covers the design decisions and how to check them.

## Pick the mode

- **Design** a new screen or flow: do sections 1 to 6 in order.
- **Restyle** ("make it look better"): audit first. Most ugly screens have an
  order problem, not a color problem. Keep behavior, routes, and field names.
- **Audit**: read `references/audit.md` and report. Change nothing unless asked.

For a one-control fix, apply only the section that fits. Do not redesign the
page around it.

## 1. Write the brief before drawing

Answer these in at most six lines, from the request, the code, and the running
product:

1. Who opens this screen, and what just happened before it?
2. What one thing must they be able to do or know?
3. How often: once, daily, or all day? Rare tasks need guidance; constant tasks
   need density, stable positions, and shortcuts.
4. What is the worst real data: zero, one, ten thousand, the longest name, a
   missing value, a negative amount?
5. What does a mistake cost, and can it be undone?
6. What does the project already have: tokens, components, a similar screen?

If line 2 is unknown and two answers would give different screens, ask one
question. Mark every other gap as an assumption and continue.

Reuse the existing system. Add a new color, size, radius, or component only
when you can name what the present ones cannot express.

## 2. Rank the content, then place it

- List everything on the screen, then rank it by the brief. Rank 1 gets the
  strongest contrast in size, weight, or space. If two things compete, the
  ranking is not done.
- One primary action per view or dialog. Others are visibly quieter. A
  destructive action never looks like the primary one or sits where the finger
  lands after the previous step.
- Put an action beside the thing it changes, and an error beside its cause.
- Group with space first, then a line, then a background. Use a card only when
  the item is a separate object that can be opened, moved, or compared. Do not
  put cards inside cards.
- Every number needs a unit, a period, and something to compare with; otherwise
  remove it. "1,284" is decoration; "1,284 orders this week, 12% fewer than
  last" is information.
- Move rare settings behind a clearly named control. Do not hide anything the
  main task needs, and never make hover the only way to find it.

## 3. Avoid the generated look

These choices show that nobody decided. Use one only when the brief gives a
reason you can state:

- a purple or blue gradient hero, glowing blobs, or glass panels
- three equal cards, each with an icon, a heading, and one vague sentence
- emoji as icons, or an icon beside every label
- everything centered, everything rounded, everything in a shadowed card
- a row of statistics or testimonials with invented values
- small gray text on gray, or thin type at body size

Take the direction from the subject instead: its real material, vocabulary, and
data. Commit to one memorable choice (type, color, or composition) and keep the
rest quiet. For a work tool, that choice may simply be excellent density.

Never invent facts, customers, or metrics to fill a layout. Write a visible
placeholder and list it in the handoff.

## 4. Make the layout survive

Read `references/layout-and-access.md` before writing layout code. Defaults:

- Adapt to the space the component has, not to a device name.
- Decide what scrolls. One owner per direction for each region.
- On a narrow screen, reorder by rank and cut. Do not just stack every desktop
  panel into one long column.
- Test the short window too: a phone with its keyboard open leaves about half
  the height, and the focused field and its next action must stay reachable.
- Resizing must not lose a draft, a selection, focus, or scroll position.

## 5. Design every state

Read `references/states-and-copy.md` for any view that loads, submits, or can be
empty. The minimum for each data-backed part:

| State | Must answer |
|---|---|
| Loading | Is it working? |
| Empty | Is this normal, and what do I do first? |
| No match | Which filter do I loosen? |
| Partial | Which part is missing, and is the rest usable? |
| Error | What failed, is my work safe, what now? |
| Stale or offline | How old is this, and what still works? |
| No access | Who can give it to me? |
| Success | What changed, and where is it? |

Design the change between states as well: what holds its place, what moves, and
where focus goes. Many bugs live there and no still screenshot shows them.

## 6. Prove it

1. Render it with the worst data from the brief, not with tidy samples.
2. View it at the smallest and a typical size the product supports, plus one
   short window. With no project matrix, start at 360×800, 800×360, and 1440×900.
3. Force every state from section 5. Throttle or delay the response and watch
   the change; do not capture only after it settles.
4. Finish the main task with the keyboard alone.
5. On the web, run `scripts/ui-probe.js` in the page at each size and look at
   every finding. It finds suspects; it does not certify the screen.
6. Look at the captures and name the first thing the eye lands on. If it is not
   rank 1, return to section 2.

Say what you did not check. A resized desktop window is not a real phone
keyboard, and a passing probe is not a screen reader test.

When the owner may be watching, review the screen in the thread's browser tab
(`browser_open_file` for a local mockup) and keep it open while you change it; the
tab refreshes when the file changes.

## Hand off

Report in this order: the decision and why, what changed, the states and sizes
actually seen, then open assumptions and placeholder content. For a spec that
someone else will build, give final copy for every string and one line per state.
