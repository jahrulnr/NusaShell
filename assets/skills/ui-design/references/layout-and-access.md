# Layout and accessibility

Read this before writing layout code. Numbers marked WCAG are level AA in
WCAG 2.2; the others are defaults you may change with a reason.

## Structure by surface

| Surface | Starting point | Usual failure |
|---|---|---|
| Article, settings, long form | The page scrolls | A fixed bar covers the last field |
| Chat, editor, console | One flexible scrolling pane between fixed bars | The pane cannot shrink; the keyboard hides the input |
| List and detail | Two panes when wide, one at a time when narrow | Back loses the list position or the selection |
| Dashboard | Ranked sections; panels wrap | Equal tiles, so nothing leads |
| Data table | See below | Text shrunk until it fits |
| Dialog | Body scrolls, title and actions stay | Actions unreachable in a short window |
| Terminal | Sizes in cells; redraw on resize | Negative widths; meaning carried by color only |

**Tables on narrow screens.** Choose by task. To compare rows, keep the table,
pin the first column, and scroll sideways inside its own container. To find and
open one record, show each row as a compact block with the two or three fields
that identify it. Never drop a column silently.

## Failures to prevent on the web

- **Flex and grid children do not shrink below their content.** Give the child
  that must shrink `min-width: 0`, or `min-height: 0` for a scrolling pane. For
  a grid track, use `minmax(0, 1fr)`.
- **Do not hide overflow on the root** to silence a sideways scrollbar. Find the
  element that is too wide.
- **Long tokens** (URLs, ids, file names): use `overflow-wrap: anywhere` in text.
  Truncate only when the full value is reachable by keyboard and touch too.
- **`100vh` can be taller than the visible area on phones.** Use `100dvh` for a
  full-height shell with a `100vh` fallback, and `100svh` for a first screen
  that must not jump.
- **`dvh` does not account for the on-screen keyboard by default.** Where the
  input must stay visible, set `interactive-widget=resizes-content` in the
  viewport tag. Safari on iOS has it only from 27.3, so check the versions you
  support and test on a device. Use the `visualViewport` API only for a gap you
  have actually seen.
- **Safe areas:** `env(safe-area-inset-*)` stays zero in ordinary pages until
  the viewport tag has `viewport-fit=cover`. Add the inset once, on the element
  at the edge.
- **iOS zooms the page** when a focused field has text under 16 CSS px. Set the
  field to 16 px. Never disable zoom.
- **Sticky bars** cover focused items and anchor targets. Set `scroll-padding`.
- **Reserve space** for images, embeds, ads, and late panels with a size or
  `aspect-ratio`. Insert new items without moving what is being read.
- Put hover effects behind `@media (hover: hover)`.
- Size a component by its container when it is used in several places. Page
  breakpoints belong to the page.

## Native and desktop toolkits

The same decisions apply with the toolkit's own parts. Let its layout system,
keyboard avoidance, insets, and text scaling work before adding your own; doing
both adds the space twice. Follow the platform's back, close, and shortcut
behavior. Points, dp, and CSS px are not interchangeable.

## Reading and touching

| Check | Minimum |
|---|---|
| Body text contrast | 4.5:1 (WCAG 1.4.3) |
| Large text, 24 px, or 18.66 px bold | 3:1 (WCAG 1.4.3) |
| Control outline, icon, focus mark | 3:1 against its neighbor (WCAG 1.4.11) |
| Pointer target | 24×24 CSS px, or enough spacing around it (WCAG 2.5.8) |
| Primary touch target | 44 px or more, by default |
| Text enlarged to 200% | Nothing lost (WCAG 1.4.4) |
| Width of 320 CSS px | No two-way scrolling, except tables, maps, and similar (WCAG 1.4.10) |
| Line length for reading | About 45 to 80 characters, by default |

Check contrast on the real background: over images, in dark mode, and on
hover, selected, and error rows. Disabled controls are exempt from the rule but
people still need to read them. Pair color with a word, shape, or position.

## Keyboard and assistive technology

- Start with the native element. A clickable `div` needs a role, focus, Enter,
  Space, and a disabled state; a `button` has them.
- Every control has a name that includes its visible label. An icon-only button
  needs one in text, and a tooltip does not replace it.
- Focus is always visible, follows the reading order, and is not covered by a
  sticky bar.
- A dialog takes focus when it opens, keeps Tab inside, closes with Escape
  unless that would lose work, and returns focus to what opened it. On the web,
  `<dialog>` with `showModal()` gives most of this; still test the return.
- After a delete, move focus to the next item or the list heading. Do not let it
  fall back to the top of the page.
- Announce results that appear away from focus. The live region must already be
  in the page before its text changes. Announce the outcome, not each tick of
  progress or each streamed word.
- Drag, swipe, and long press need another way that uses single presses.
- Honor reduced motion. Motion explains where something went; without it the
  screen must still make sense.
- Allow pasting into password and code fields.

Custom widgets (combobox, tree, grid, tabs) have expected keys. Follow the ARIA
Authoring Practices Guide, https://www.w3.org/WAI/ARIA/apg/, or use a tested
component that the project already has.
