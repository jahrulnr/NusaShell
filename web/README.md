# NusaShell WebUI

Browser client for `nusashell serve`, embedded into the binary (`embed.go`)
and served from the same loopback origin as the HTTP API and the `/api/ws`
turn socket. No npm, no build step, no CDN — every dependency is vendored
under `vendor/` (see `vendor/README.md`).

## Stack

- **Preact + htm** (`vendor/preact/htm-preact.mjs`) — components as tagged
  templates, no JSX compile.
- **Tailwind v4 browser build** — utilities compile in the page; theme
  tokens live in `index.html` (`@theme`) and map to the CSS variables in
  `styles/app.css`, which also owns rendered Markdown, syntax colors, and
  third-party widget styling.
- **marked + DOMPurify + highlight.js** — Markdown rendering.
- **Emoji** — modern Chromium and Firefox draw emoji from Noto Color Emoji, bundled under `vendor/fonts/` and listed second in every font stack; browsers without COLRv1 support use the system emoji font. Each subset downloads only when a page shows a character in it, and a face claims only emoji-presentation characters plus sequence builders (ZWJ, VS16, keycap, skin tones, tags, flags), so digits, `#`, `*`, ©, ®, ™ and arrows stay in the interface font; a text symbol drawn in emoji style needs U+FE0F and then comes from the OS emoji font.
- **Pele** — Mermaid-syntax diagrams, rendered to SVG locally.
- **slim-select** — styled `<select>` replacement (`components/ui.js` `Select`).

## Caching

Every asset answers an `ETag` (a content hash of the embedded file), so a
reload costs a `304` instead of a re-download. Scripts and stylesheets stay
`no-cache`: a rebuilt binary must show up at once, and a stylesheet served
from cache next to a fresh script pairs new markup with stale rules. The
icon is the one asset with no cross-file contract, so it alone is
`public, max-age=4h` — and revalidates by its `ETag` after that.

## Popovers

`Popover` (`components/ui.js`) opens from its wrapper on wide screens and as a
bottom sheet on narrow ones. Beside its wrapper it opens on the side
`placement` asks for unless its content does not fit there and the other side
is clearly better (`lib/placement.js`), and it is capped at the room on the
side it took, measured after every render while open, so the cap follows the
content and the anchor, and a tall panel never runs off the screen.
OptionSearch opens on the top layer, so a picker inside a dialog does not widen the dialog's scroll. Measuring
only reads the panel: a render never writes its style or its scroll, so a
re-render cannot move the owner's scroll. The panel is the one scroll owner:
its parts do not scroll themselves (no `overflow-y-auto` or `max-h` on a part),
and what must stay reachable is `sticky` (the model picker's search row and
footer). A popover whose anchor can hide while open
takes its open flag from `usePopoverOpen(show)`, which closes it when the anchor
hides. Put a group of labelled controls in a two-column grid with the label above
a `dense` `Select`. `FolderBrowser` names its scroll owner: `scroll="panel"` in a
fixed-height popover, where the listing fills the panel between the header
and footer and scrolls itself, so the footer sits at the panel's bottom;
`scroll="list"` in a dialog body, where the list has a
height cap; there is no default.

Anything that closes on a click outside it must stop the header rows from
dragging the window while it is open, or NusaShell Desktop takes that click as
the start of a drag and the page never sees it. One rule in `styles/app.css`
does this for an open `<dialog>`, a top-layer popover, an open `Select` list,
and any element with `data-overlay`. An overlay you build yourself carries
`data-overlay` for as long as it is open. Test it with a real pointer: a click
sent through DevTools or Playwright skips the drag region and always works.

## No native widgets

Nothing the browser draws as chrome appears in the app, so it looks the same
everywhere and obeys the theme: no `alert`/`confirm`/`prompt`, no native
`<select>` (use `Select`; `dense` for toolbars), number, date, time, or
checkbox input (use `NumberField`, `DateTimeField`, `TimeField` from
`components/fields.js` and `Checkbox` from `components/ui.js`), no `title`
tooltip bubble (`lib/tooltip.js` takes any `title` over and draws its own, so
keep writing `title=` — a few words naming the control, never an explanation:
a long one lands as a panel over the content the reader was reading, and the
bubble leaves on its own after a few seconds, or as soon as its element
moves or is drawn away; put explanations in the
interface; Desktop draws the browser tab above the page, so a bubble is placed
outside `[data-native-browser-slot]`), and no `controls` on media (`components/player.js`).
Ask a yes-or-no question with `askConfirm()` from `lib/store.js`, which
`ConfirmHost` renders; forms carry `noValidate` so the browser never shows its
own validation bubbles. The exceptions are the file picker behind Attach, the
PDF viewer in a PDF preview, and the links a terminal opens.

## Page parts and type scale

Pages are built from the parts in `components/ui.js`; a page never writes its
own version of one:

| Part | Use |
| --- | --- |
| `PageHeader` | The page's `h1`, one line on what it holds, one primary action. A settings page is named like its sidebar entry, and the header shows in every state, loading and error included. An item's own page passes a `lead` mark. |
| `Section` | A titled part of a page (`h2`), with its own action when it has one |
| `Card`, `Row` | A bordered block, and one setting in it: text on the left, control on the right. `inline` keeps a switch beside its text on a phone |
| `Field` | A labelled control in a form, with `hint` and `error`. Pass `id` when the field also holds a button |
| `TextInput`, `TextArea` | The one text box: `invalid`, `dense`, `full`, `resize` are props |
| `Disclosure` | A closed block behind one line, for what few people change ("Advanced"). Give it a `key` when two tabs share its place |
| `NumberField` (`fields.js`) | A number with − and +, its unit in words beside it. Steps commit on their own; `min`, `max`, and `step` are props |
| `EmptyState` | A list with nothing in it, or a search with no match, and the next step |

`PageHeader` and `Section` put the action under the text below `sm`. Change a
part's look with its props, not with a second class for the same property:
of two such utilities the later one in the stylesheet wins, not the later one
in `class`.

Text has six sizes and no others: `text-2xs` 11px (badges, counts), `text-xs`
12px (hints), `text-sm` 13px (controls, rows, forms), `text-base` 14px (reading
text), `text-lg` 16px (section and dialog titles), `text-xl` 22px (page titles,
headline numbers). The values are the `--type-*` variables in `styles/app.css`;
`index.html` switches Tailwind's own sizes off, and `tests/type-scale.test.mjs`
refuses a pixel size. Rendered Markdown sizes itself in `em`.

Text colors reach 4.5:1 on every surface in both themes, and a status color
does on the 15% tint of itself (`tests/contrast.test.mjs`): `text-muted` is
secondary text, `text-faint` the least important, and both must stay readable.

A `Dialog` opens with focus on its first text field, or on the element with
`autofocus`; without a field, and on a touch screen, the dialog itself takes
focus. A confirm dialog puts `autofocus` on the safe answer.

## Layout

```
index.html            shell: tokens, vendored scripts, #app
app.js                theme + layout + boot
lib/
  store.js            one mutable state tree, batched emit(), useStore()
  api.js              fetch wrapper → ApiError(status, code, message); timeouts
  socket.js           reconnecting turn socket
  chat.js             controller: routing, rooms, every socket command and frame
  recovery.js         one flow that catches a room up after a drop, a wake, or a reopen
  views.js            a thread's draft, side pane, and dismissed questions, kept on the server
  turn.js             frames/history → transcript items; tool summaries
  markdown.js         block-incremental Markdown → sanitized DOM
  frontmatter.js      a document's YAML header: validated as a mapping before it becomes a table
  mdedit.js           markdown editing as selection transforms (toolbar, list Enter)
  draftblocks.js      code boxes and quotes in the composer draft: what to draw, and the edits at a block's edge
  board.js            board filters and labels
  freshness.js        the `resource.changed` notice registry: batches per kind
  git.js              which folders git serves (per place), the two-list split, row letters, commit gate reasons
  gitdiff.js          line-up of a file's two sides for the diff dialog
  generate.js         one-shot model requests that outlive their component: commit messages, enhanced instructions
  tickets.js          a project's ticket index; links `#N` in prose
  telemetry.js        the Telemetry page's shared filters, loaders, and pure chart/metric rules
  modelcolors.js      a chart colour for every model, computed from its name and kept in the browser
  leaderboard.js      the Leaderboard page's loaders and pure rules (basis labels, grouping, source state, refresh polling)
  diagram.js          Pele seam: preflight gate, SVG scrubber, locked options, SVG→PNG copy
  zoom.js             the preview overlay's zoom math: fit, 0.25–4 clamp, wheel anchor, pan
  providers.js        provider API styles, named once for every form
  settings.js         the settings document a page edits, and dotted reads
  settings-fields.js  the General page's settings and notification names: label, unit, bounds, tab
  settings-target.js  opens a setting the search found: page, Advanced, scroll, mark the row
  tooltip.js          the app's own tooltips, taking over `title`
  toplayer.js         the dialog or popover a select list or tooltip must sit in to stay visible
  thread-avatar.js    a room row's avatar: animal label → icon name, letter fallback
  lru.js              bounded least-recently-used key store
  paged.js            keyed collection controller: offset/cursor paging, prepend place, refreshHead
  search.js           word-match search, pinned/recency ranking, per-item text cache
  autogrow.js         the textarea auto-grow rule: as tall as its text, up to 40% of the window, measured on a mirror
  breakpoint.js       useWide, the phone-shell breakpoint (md): a component mounts one layout by it
components/
  sidebar.js          thread list (paged), new thread, settings
  chat.js             thread header/actions, ChatView, HomeView
  transcript.js       messages, thoughts, tool groups, status, failure card
  selectionbar.js     card over selected message text: reply as a quote, dictate, side chat; survives a redraw of the message
  toolcard.js         tool call row + terminal-style input/output card
  composer.js         draft, send/steer/queue/stop, pending tray, voice input; the control row is attach, the thread-settings chip, the context bar, dictate, stop, send. The stack above the draft scrolls itself past 20vh (30vh from sm), and the draft grows through `lib/autogrow.js`
  threadsettings.js   the thread-settings chip and its popover (tabs Model, Workspace, Persona, or Generation and Output for a studio room; Effort, Agent options, and Context sit under Model, and a fresh agent thread reads the agent's own option list until the thread exists), and the context bar
  pickers.js          model picker and its body, workspace browser, folder switcher
  settings.js         providers, general settings (account, password), tools, about/update
  wave.js             the logo's wave: `Water` for the first-run wizard, `LogoWave` for login, not-found, and About
  toolcatalog.js      the Tool catalog tab: tools grouped by server, search, fifty rows at a time
  settings-index.js   what the settings search finds. A new setting on a page other than General or Models gets an entry here, by the exact text its row shows
  backup.js           the Backup & restore settings page: category pick, preflight sizes, job progress, download
  telemetry.js        the Telemetry page: usage overview, requests, server log, diagnostics, cross-thread activity, system
  leaderboard.js      the Leaderboard page: your models' tiers, the LMArena table with rating sort, refresh polling
  charts.js           hand-rolled SVG stacks/sparklines for the Telemetry page
  agents.js           agents: edit, process status, sign-in (in a terminal here)
  agentsessions.js    the import of an agent's own sessions as threads
  terminal.js         xterm terminals: a thread's shell, an agent's sign-in
  board.js            project board pane: list, ticket view, timeline, new ticket
  git.js              Git tab: repository picker over the server's discovered repositories (nested ones too; a scan the server cut short or failed is named), status, stage/unstage/discard (+ all), commit message, diff dialog
  mdeditor.js         markdown editor: toolbar, Write/Preview, file intake
  browser.js          thread's browser: live view, address bar with history, console, agent pointer, marks, the desktop shell's native slot
  fields.js           NumberField, DateTimeField, TimeField
  enhance.js          the Enhance button under an instruction field: busy, error, Undo, and the changed-meanwhile notice
  player.js           video/audio player for the preview overlay
  zoom.js             the preview overlay's shared zoom view: buttons, keys, Ctrl+wheel, drag-pan
  diagramview.js      the preview overlay's diagram: fresh Pele mount, copy-as-image, source
  windowed-list.js    the shared windowed list: bounded mounted rows, own scroll box, scroll/active restore
  window-controls.js  the desktop shell's window controls: the header slot + minimize/maximize/close
  ui.js, icons.js     the page parts above, Popover, Dialog, Select, Tabs, Toggle, Checkbox; icons
  avatar-icons.js     Coolicons animal glyphs for thread-row avatars (MIT, copied paths)
```

Routes are hash-based. An address with no hash opens NusaBoss, or New thread while nothing is connected yet, NusaBoss is off, or its status does not arrive within five seconds (`openFirst` in `lib/chat.js`). The rest: `#/` (new thread), `#/boss` (NusaBoss's room, or Settings → Boss when it is off), `#/c/<id>`, `#/settings/<section>[/<arg>]`, `#/telemetry/<tab>`, `#/leaderboard/<tab>`; the Skills page uses the arg as its tab (`browse`, `changes`, `review`, or `settings`), and so does Memory (none for the list, `suggested`, `short`, or `settings`).
The server answers a browser navigation to any other path with the shell
and `404`, so the app routes it: a path-style thread link (`/c/<id>`) is
rewritten to `/#/c/<id>` and opened, and any other path shows the
not-found view (`MissingView`).

## Behavior

- **Toasts.** A toast is for what the screen does not already show: a failure,
  a warning, an Undo, or a consequence that lands elsewhere or later. A save,
  delete, commit, or switch the owner can see on the page gets none. An agent's
  `info` notice (context compaction, for one) is not shown.
- **Send, steer, queue, stop.** Enter inserts a newline on desktop and mobile.
- **Blocks in the draft.** The draft is always plain Markdown in a textarea. When it holds a fenced block or a quote, a layer behind the field draws the text with its box or bar, and the field's own text is transparent. `lib/draftblocks.js` reads the blocks with the sent message's own lexer, so the box and the bubble agree, and answers the edits at a block's edge: the closing fence, the next quote line, and Backspace that unwraps. The layer must wrap exactly like the field: never give it another font, or a margin or padding that moves text.
  Ctrl/⌘+Enter does the same thing as the composer’s primary button: send in an
  idle room, steer the exact turn when it accepts steering (`turn.steer`),
  or queue when the room is otherwise busy or already has queued inputs.
  The send menu's *Add to queue* is the only explicit queue; it has no
  keyboard shortcut. Stop cancels the room's turn. Send, Queue, and Steer carry
  the same text, selected references, and attachments. The queue is the server's durable acceptance queue
  (`POST /api/conversations/:id/inputs`, ADR-0006): it survives a restart,
  drains oldest-first, and a turn that fails or is owner-stopped holds
  what waited — the tray's banner then offers *Resume* or *Cancel* (aged
  holds wait the same way). An owner Send releases failure holds before
  its own input runs; nothing the tab queued is ever dispatched by the
  tab itself. A refused queue post keeps the draft; only an accepted one
  spends it.
- **One command.** A running `exec` row has its own **Stop**: it ends that
  command (`POST /api/conversations/:id/commands/stop`) and the turn goes on.
  It shows from `turn.tool_started` until the result, also while the work
  group is folded.
- **Background work.** The tray above the composer follows the server’s
  live `exec_session` list, even after the turn ends or the page reloads.
  Each row shows a description or command, elapsed time, and **Stop**.
  The sidekick keeps **Open** and also has **Stop** while working or waiting
  on approval. That Stop sits beside the sidekick's name, away from
  **Open**, and asks before it stops. Stop affects only that row’s process tree or sidekick turn;
  a failed session stop keeps the live row and its error. An ended session
  leaves the list. A fusion lead whose critic has a room gets a **Critic** row
  that is the same component with the critic's room: state, clock, **Stop**, and
  **Open**. NusaBoss’s heartbeat room gets a **NusaBoss** row with **Back**, from
  the `watchOf` its record carries. This is separate from the owner’s Terminal tab.
- **The tray is one line until it is opened.** A single row shows as it is. Two
  or more fold into one line that names each kind, what needs the owner first;
  only the owner’s click makes the tray taller, and **Show less** or leaving
  the room folds it again.
- **Steering receipts.** Pending steers can be recalled; a fold removes them
  from the tray. Recall and a terminal snapshot that confirms a steer was not
  consumed return its complete input to the draft, not to the queue. An
  unknown outcome is never resent automatically.
- **Reference picker.** `@` offers the loaded threads and projects, `#`
  offers board tickets once a digit follows the sigil (`#12`; `# Heading`
  is prose), and `/` groups the room's command catalog and the server's
  file, folder, skill, MCP, browser-tab, memory, and automation candidates
  into tabs — Commands, Skills, MCP, Browser tabs, Memory, Automations,
  Files — each with its count, dimmed and saying *No matches.* when empty.
  Commands shows only at the message's start; `/` asks the default kinds
  (never tickets) and `#` asks `kinds=ticket`. The picker opens on the
  first tab with matches, keeps the owner's last pick for the session, and
  Left/Right switch tabs while Up/Down walk rows. Use Tab or tap to pick;
  Enter still inserts a newline. A picked ticket inserts
  its `#N` ref, the same selection its board row drags.
- **Native commands.** `/compact`, `/clear`, and `/fork` are NusaShell's own
  actions, not turns. With one of those names on the draft's first line,
  Ctrl/⌘+Enter or the Run button executes the command
  (`POST /api/conversations/:id/commands`) instead of sending it to a model
  or agent. A refusal keeps the draft; only a 200 spends it. The "/" picker's
  Commands tab lists them beside the agent's commands, each
  row naming its source (NusaShell, or the room's agent) and, when the room
  cannot use it, the server's reason (`/api/commands?conversationId=`), which
  the arrows step over. `/clear` asks with a danger dialog first; a fork opens
  the new thread. The header's *Compact history* calls the same endpoint.
- **Drag and drop.** A thread or project row dragged from the sidebar onto the
  composer becomes the mention the "@" menu writes, with the same label and
  selection, so the turn carries it. A file or folder dragged from the side
  pane's Files tab — or a changed file from its Git tab — becomes the "/"
  selection (`./path` and its reference) —
  except in a studio room, where `lib/studio-intake.js` decides: the file
  kinds the medium takes attach as references, the rest are refused, and
  named selections still become mentions. A board ticket — its list row or
  the ref chip in the ticket view — drags as `ticket`, the selection the
  "#" picker writes, and a browser tab in
  the strip as `browser_tab`, landing the same selections their menus write.
  In the transcript a message's file, image, or video that a stored `file:`
  URI points into the workspace drags as `file`, as does a studio room's
  kept reference tile — while a pending upload, which has no workspace
  path, offers neither drag nor action. The studio intake still decides
  what the drop does there; the action path asks it the same question.
  Every reference row also answers **R** and carries *Reference in message*
  in its menu — a "more" popover where the row had none — through
  `components/reference-source.js` and `lib/reference-target.js`, which
  queues the candidate into the draft and closes the phone-width pane first.
  The global pages (Skills, MCP, Memory, Automations) offer that action
  without the drag. Skills, MCP servers, Memory, and Automations rows
  reference by the action and the R key only — they do not drag, because
  the composer is not on screen there; the action goes to the last open
  thread, or a new-thread draft when none was opened. A
  thread dragged onto another project moves into it, and onto *Threads* leaves
  its project: the same write as *Move to project…*, which stays for the
  keyboard and touch. While that write is in flight the row shows *Saving…*,
  because a room's metadata write is a job behind the room's turn. The payload
  is `lib/dnd.js`, with one MIME type per kind (`application/x-nusashell-drag+<kind>`):
  a `dragover` may read only `dataTransfer.types`, and the data is hidden until the drop.
  An edit that breaks a reference's label keeps that selection as lost, and
  gives it back when the label reads whole in the text again — a retyped
  letter, an undo, a cut and paste — so text that still names the thing never
  reaches the agent without the thing. A chip's close button takes its label
  out of the message with it, in one undo step.
  Dragging a row out of a multi-row selection in the Files pane carries the
  rest of the selection with it (`also`), in list order, and a drop of more
  than 20 items inserts nothing and says to drop their folder instead. A
  dragged selection also lands in the message edit sheet — outside a studio
  room — at the field's caret, and where the text carries no selections at
  all, a ticket's description editor or its comment box, it is written as
  text that names the thing by itself (`lib/references.js` `referenceText`:
  a page as a Markdown link, a file by its full path). A folder dropped from
  the operating system is refused with one line while the files beside it
  still attach, on the composer, the Files pane, and the edit sheet alike.
- **Drafts follow the thread.** A room's unsent draft — text, references,
  quotes, and files that finished uploading — its open side pane, and the
  browser's last page are saved to the server 0.7 s after a change and on
  leaving the page (`lib/views.js`), and restored when the room first opens
  in a page: after a reload, or on another device. A draft typed before the
  kept one arrived is never replaced, and a pane is not reopened on a
  narrow screen, where it would cover the transcript. The closed questions
  the owner dismissed are kept the same way.
- **Enhance.** The button under an instruction field (persona, project, guard, contact and group persona, automation prompt) sends the draft to the utility model and puts the rewrite in the field. Nothing is saved until the form's own Save. *Undo* brings back the exact earlier text. An edit made while the request runs wins: the rewrite waits behind *Use it*. The request outlives the component (`lib/generate.js`), and errors show under the field.
- **Failures.** `turn.failed` (except a user stop) shows a card with
  *Retry* (`turn.resume`, keeps history) and *Dismiss*. A send whose user
  line never persisted returns its text to the draft. When that send was
  a thread's first, the server drops the thread, so the view goes back to
  the home composer with the text, the model choice in the thread-settings chip, and the project, and
  the error as a toast.
- **Page errors.** A page that throws while rendering shows its error with
  *Retry* inside `PageBoundary` (`components/ui.js`); the sidebar, settings
  navigation, and dialogs stay usable, and another route renders again.
- **Reconnects.** Live turns re-watch from their last `seq`; a send still
  waiting for `turn.opened` has unknown delivery, so its text returns to the
  draft with a warning; such commands are never replayed automatically. A
  Stop without an acknowledgement can be pressed again after reconnecting.
  An unconfirmed retry keeps its earlier error unless a replayed terminal
  frame confirms the retry ran. Every terminal frame re-reads history over
  HTTP.
- **Questions.** Every question the agent asked that the owner has not
  answered waits in the dock above the composer (`QuestionDock` in
  `components/elicitation.js`), so a long turn cannot scroll it out of sight. A
  pending one answers there; a closed one (expired, withdrawn, unattended,
  cancelled) stays until *Dismiss*. A multi-select question draws checkboxes and
  *Next* while more questions wait. Answered and declined questions are a record
  in the transcript only, and a dismissed closed one moves there too.
- **Rendering.** Assistant prose is GFM Markdown plus GitHub-style footnotes
  (`[^id]`), sanitized by DOMPurify against a tag allowlist: inline HTML
  such as `<kbd>`, `<del>`, `<dl>`, `<details>` renders, while images are
  never fetched, scripts/styles/forms are dropped, and only the renderer's
  own class names survive. Links are limited to http(s)/mailto/same-origin
  paths. Closed
  ```` ```mermaid ```` fences render through Pele after the preflight gate
  in `lib/diagram.js`; anything it rejects shows as source. User text gets
  the owner-typed profile (`lib/usermark.js`): same sanitizer and allowlist,
  but single newlines break, a typed `[^id]:` or ```` ```mermaid ```` stays
  literal, and reference selections ride the parse as private-use sentinels
  that become `.useref` chips after sanitize (or strip out where the label
  landed inside markup). Raw text stays the source of truth — copy, edit,
  and send never read the rendered DOM. An `@label` naming a thread the client
  knows is a chip that opens it: a mention the owner selected opens by its id,
  so it survives a label the list no longer holds, and typed or agent prose
  opens by label. Code spans, existing links, and unknown labels stay text
  (`lib/mentions.js`). A prompt taller than 11rem folds behind a fade and a
  *Show more* bar (`PromptText` in `components/transcript.js`); the fold is
  measured on the rendered text, so it follows the wrap at any width, and an
  opened prompt stays open when its row is recycled.
- **Media.** What a tool showed the model (a `read_media` file, a browser
  screenshot) shows in its card and as thumbnails under a folded run of
  tools; message attachments use the same component (`components/media.js`).
  Anything clicked opens the preview overlay, never a new tab; when the file
  names a message reference, the footer offers *Reference in message*, which
  queues it for the composer and closes. The overlay
  zooms pictures and diagrams through one control (`components/zoom.js`):
  Zoom in/out/reset buttons, `+` `-` `0`, Ctrl+wheel centred on the pointer,
  drag to pan above fit. A rendered diagram opens there too — a fresh
  full-size mount with the source still reachable, and Copy as image (PNG
  to the clipboard, a `diagram.png` download when the browser refuses). A
  diagram that fails the preflight gate shows its source with no zoom and
  no copy action, inline and in the overlay.
- **Tool I/O** renders as escaped text, collapsed into "Used N tools"
  groups between prose. Each call expands to a terminal-style card
  (`components/toolcard.js`): shell commands show as highlighted bash
  "Command in <workspace>", other tools as pretty JSON; long input shows its
  head and long output its tail behind a fade, each expandable in place.
  An open group is a bounded scroll box: it draws its newest 40 steps, and
  *Show earlier steps* pages in 40 more, so a run of hundreds of calls never
  grows the transcript by every step (`Activity` in `components/transcript.js`).
  The result's trailing status line — `(exit N, 4.4s)`, `(no output, exit 0, …)`,
  `(signal: killed, …)`, `(timed out …)`, `(interrupted by user|agent …)`,
  `(nusashell restarted …)`, `(canceled …)` — becomes the card footer and the
  row's own word (`exit 1`, `killed`, `timed out`, `stopped`), with the wall
  time on the row.
- **Expanding is the reader's gesture.** Opening or closing a disclosure (Thinking, a tool call, a work group, a long prompt's *Show more*) releases the transcript's follow, and an open work group's box stops following its newest step, so what the reader opened stays where it was. *Follow latest* (or *Jump to latest*), or scrolling back to the bottom, resumes follow.
- **History paging.** A thread opens on its newest 60 messages; older pages
  load automatically as the reader nears the top (skeleton placeholder,
  inline retry on failure) while the line being read stays in place.
  Pages keep coming while the top is still near, because a page of tool calls
  folds into one row and adds almost no height; after `FILL_PAGES` in a row it
  waits for the reader to move up again, and the button is only the fallback.
  `Transcript` holds the line through every height change above it, so its
  scroller turns the browser's own anchoring off. It checks on each resize and
  on each scroll event: while the reader scrolls, a held row drawn at its real
  height has moved the line before its resize is reported.
- **Browser panel.** The tab strip always lists the server's tabs, even
  one, and keeps the active tab in view; closing the last ends the
  session. A tab shows its site's icon from the server (`tab.icon`), never
  from the site, and a globe without one. Back and Forward are enabled by `page.canGoBack` and
  `page.canGoForward`. While `page.error` is set the panel body is the
  "This site can't be reached" view (`lib/browsererror.js` words the
  reason) with Reload, on both engines, and the address bar holds
  `page.error.url`.
  One toolbar row holds Back, Forward, Reload/Stop, the address bar,
  Annotate, and the ⋯ Browser options menu — all of them in a
  draft too, whose browser is already named by the id its first send
  carries. The address bar takes an address whenever another viewer or
  the agent does not hold the browser: the driving viewer sends it over
  the live socket, and anyone else — the socket still connecting
  included — opens it with the status POST and takes over. It also
  carries a site chip on the left — a lock for https, "Not secure" for
  http or an untrusted certificate, read only from `page.url` and the
  status's `certificate` — whose site-information popover offers
  "Trust and reload" for a certificate, and a login chip on the right,
  shown only while the thread can type: "Save login?" opens the save
  popover (Not now / Save login) while an offer is pending, and the key
  opens the page's saved logins with a Fill each. The ⋯ menu holds the
  Profile and Device radio groups, Zoom, Find in page, Show console, and
  End session. **Find in page** (Ctrl/Cmd+F in the panel, or the shell's
  `nusashell:browser-find` event for a key pressed in its own tab) is a row
  under the toolbar (`components/browser-find.js`); the server searches and
  marks the page. Live-view points map by `page.width` and `page.height`,
  which a zoom changes, not by the device's size.
  An HTTP sign-in prompt is a sign-in card over the page
  area — `role="dialog"`, Esc cancels, Enter submits, a show/hide
  password toggle, "Use saved login · {username}" for a matching saved
  login — and an untrusted certificate is a "Your connection is not
  private" card with Dismiss and Trust and reload; both are
  panel-scoped overlays, not the app Dialog. The address bar suggests
  pages the session's profile visited (recent on focus; each typed word
  can match the title or URL; arrows and Enter pick, Esc closes), and so
  does the start form. Without a picked suggestion, the server opens
  domains, IPs, `localhost`, and explicit HTTP(S) addresses directly, or
  sends plain text to Google. Use `http://my-container` for a single-label
  Docker hostname. **Console** opens a drawer under the live view with the page's
  log, polled every 2 s and starting over with each page, and a prompt
  that runs JavaScript in the page (Enter runs, Shift+Enter adds a
  line, ↑/↓ recall). When the agent clicks, hovers, or scrolls, a
  labeled cursor glides to the spot and fades after 3.5 s of stillness.
  When the status reports `native` — a desktop bridge lease answers —
  the panel body is instead one `[data-native-browser-slot]` element
  carrying the thread and active-tab ids that NusaShell Desktop draws
  its tab over; while an overlay covers the slot, Desktop hides the tab
  and paints a still of the page as the slot's background, so nothing
  here may style that element's background. The live-view socket, canvas,
  and input controls stay off, while the address bar (a status POST), the
  tab strip, and the toolbar keep working. The same status outside the desktop shell
  (`inDesktopShell()`) shows "This browser runs in NusaShell Desktop." in
  place of the slot.
- **Window controls.** Inside NusaShell Desktop the window has no native
  frame; each page header's right edge is the drag region, with Minimize,
  Maximize (a toggle — it restores a maximized window), and Close in a
  card (`components/window-controls.js`). The slot renders on every
  header and stays empty in a browser; it fills only where the shell's
  preload exposed `window.nusashellDesktop.windowControl`
  (`lib/desktopshell.js`), so a browser never sees the buttons.
- **Side panels.** On desktop the threads sidebar and the thread's side
  pane (Browser/Files/Git/Board/Terminal; Board only in a project, Git
  only when a folder of the place is a repository) drag from a divider on the panel's edge
  next to the chat; the handle also takes arrow keys (Shift for bigger
  steps, Home/End for the bounds), and the width is remembered. Its centre
  line alone marks hover, drag, and keyboard focus; it draws no outline. The
  chat keeps at least the space its CSS reserves. When the pane is too narrow
  for its tabs' words, the tabs keep only their icons: the pane's own width
  decides, not the window's. If the icons still do not fit, the tab strip
  scrolls, and the close button stays outside it. The browser panel's device
  options track the session's preset from the live-state socket: Responsive
  sizes the tab to the pane and follows it as the pane resizes, while the
  fixed presets and Custom keep their viewport. On narrow screens the
  sidebar is a drawer (under `md`) and the side pane an overlay (under
  `lg`), and no divider shows.
- **Links.** External HTTP(S) anchors show the external arrow and the
  app tooltip with the destination. On Desktop, an unmodified primary
  activation (including from the keyboard) opens the link in the tab
  already holding its address, or its own new tab of the thread's
  Browser pane — every different link, in click
  order, each showing its loading state from the first frame; the pane
  switches to it, including links from the terminal. Terminal links show
  the arrow in their hover tooltip, not in the terminal’s text. Core in
  a normal browser keeps its usual link behavior. Modified clicks,
  downloads, `mailto:`, and internal links are not sent to the Browser
  pane.
  A linked folder in the local workspace opens the Files tab at that
  folder; a regular file still previews, including its `:line` position.
  A link inside a previewed document carries `from`, so the server
  resolves it from that document's folder rather than the place's.
  An unresolved folder shows an error without opening a preview. Remote
  SSH places still have no Files tab.
- **Files.** The side pane's Files tab (`components/filespane.js`, state and
  actions in `lib/files.js`) is a file manager over `/api/fs/*`. The server
  filters, sorts, and pages (500 rows, `WindowedList`), so the pane never
  filters what it holds. After an action the pane reads again as many rows as
  it had loaded and swaps them once; scrolling never reads an earlier page
  again. The clipboard and the upload queue belong to the page, not to the
  pane: they survive closing it and changing rooms. The list root holds the
  keyboard focus and marks one active row; the keys act on the selection, or on
  the active row when nothing is selected. Opening the menu never changes the
  selection. A drag from a row is a reference for the composer and a move for a
  folder row, and only a drag that started in the pane can move. Deleting asks
  once and goes to the trash; when the server answers `trash_unavailable` a
  second question asks for a permanent delete, and nothing ever falls back to
  one by itself. A taken name asks *Keep both* or *Replace*. The editor
  (`components/texteditor.js`) opens only for files opened from this tab, saves
  with the digest it read, and keeps the line endings of the lines that did not
  change.
- **Git.** The side pane's Git tab is the source control of the thread's
  folders, drawn from `GET /api/git`: it lists the folders git serves (the
  primary folder first, a folder switcher when there are several) and is
  absent when none is a repository. A reading shows the branch chip — Pull
  and Push carry the ↓/↑ counts when the branch is behind or ahead — and two
  collapsible sections, **Staged Changes** (hidden while empty; `−` unstages,
  or **Unstage all**) and **Changes** (`+` stages, `↶` discards or deletes,
  or **Stage all** — refused while a conflict is unresolved). A row reads
  name first, then its muted folder, and ends in git's letter toned by what
  it says; a deleted path's name is struck. Every mutation answers the
  reading taken after it, so the pane never guesses a move. A row opens a
  before/after diff that says which two versions it compares (HEAD→index for
  a staged row, index→working tree otherwise, HEAD→working tree for a
  conflict). A side the revision does not hold (a new file's before, a
  deleted file's after) is not drawn: the side that exists takes the full
  width. From md up, two text sides always get half the width each, however
  long their lines are: each side scrolls in its own box and the two scroll
  together both ways, so a row's sides stay level. The dialog opens at the
  first change. **Wrap** wraps long lines instead of scrolling them sideways;
  the sides then share one box as one grid, so a wrapped line on one side
  never pushes the other out of line. A changed row's tint spans its side's
  full width. Below md each side is its own box and scrolls alone. Images
  (SVG included), audio, video, and PDFs load from the selected revision into
  their own panels; each media side is bounded to 25 MiB. Discarding asks
  first and names the file; discarding an untracked file deletes it, and the
  question says so. Untracked files are listed one by one, and a section mounts
  its rows 200 at a time. The message box is one rounded field with **Generate** as
  an icon inside it, and it grows with its text like the composer draft
  (`lib/autogrow.js`, up to 40% of the window) — it asks the
  utility model for a message from the staged diff and only fills the box
  (its `409` names Settings → Models when none is assigned), and a
  connection that drops while the model writes is asked again (`rejoin` in
  `lib/api.js`), which joins the running call; Ctrl/⌘+Enter
  commits through the same gate as the button. **Commit** is disabled
  without a message, without staged changes, or while a conflict is
  unresolved, and a disabled Commit names the reason on hover; Pull is
  `--ff-only`, so a diverged branch is refused instead of merged, and git's
  own words land in a dismissable strip above the lists.
- **Preferences** (theme, last model) are the only thing in localStorage.
- **Delete all.** Settings → General → Data holds a "Delete all threads"
  action guarded by typing `DELETE`: `DELETE /api/conversations` removes
  every room (busy turns are preempted, not skipped) and purges uploads,
  page marks, and saved views; only after the server confirms
  does the client drop its rooms, drafts, and lists and return home — a
  failed purge keeps them all (`lib/chat.js:deleteAllRooms`).
- **Telemetry.** The Telemetry page shows what NusaShell records locally
  and none of it leaves the machine. **Overview** aggregates the
  `model_calls` ledger (`GET /api/telemetry/usage`): requests, tokens,
  cache hit rate, estimated cost, error rate and latency with deltas
  against the previous period, stacked charts by model and token kind,
  and top models/threads. **Requests** lists every recorded call
  (`GET /api/telemetry/calls`) with usage, cost, TTFT, duration and
  speed, expandable to the full row. The thread filter a **Requests →**
  link sets narrows this tab only, never Overview. Speed is
  output over `modelMs` (input for an embedding or a rerank, which write
  nothing): the whole request for a provider row, the turn
  without its tool runs and owner waits for an agent row (printed
  `~x tok/s`); an unmeasured row shows `—`. A cost that includes an
  estimate starts with `~`, and the page says that an estimate at public
  API prices is not a bill. A media, embedding, rerank, or search call
  shows the images, characters, seconds, or searches it counted, and `—`
  for tokens its provider did not report; the expanded row names where
  the price came from. **Server log** reads the retained
  slog records (`GET /api/telemetry/server-log`) — the in-memory ring
  of the last 5,000 lines since process start, with a follow mode.
  **Diagnostics** reads the rotating diagnostic log
  (`GET /api/telemetry/diagnostics`, bodies never kept). **Cross-thread**
  lists what one thread asked of another
  (`GET /api/conversation-control/activity`, metadata only).
  **System** snapshots process and storage (`GET /api/telemetry/system`).
  Retention: model calls are kept 90 days and then pruned daily; the
  server log lasts only until the process restarts; the diagnostic log
  rotates by file. Filters (range, model, purpose, runtime, status,
  thread) are shared across the usage tabs for the session.
- **Leaderboard.** The Leaderboard page shows the cached LMArena
  snapshot (`GET /api/leaderboard`) — read-only, the tier itself is the
  server's verdict and the client never computes one. **My models**
  lists each configured model's effort rows flat in the server's order,
  highest rating first — provider mark, model name with "by {provider}",
  and on the right the LMArena rating with its interval, votes, and tier
  badge; rows without a rating sit under a collapsed **No LMArena
  rating · N** header that loads on first expand, and ambiguous matches
  expand to the server's candidates. The page pages
  and filters on the server (`tab`, `q`, `mapped`, `tier`, `offset`,
  `limit`) and windows its rows at one layout. Tier is a chip row under
  the title; a picked tier is one list (`mapped=all`) without the
  unrated section. **LMArena** searches the
  whole table on the server and can sort it by rating (`sort=rating`)
  before paging, with server-flagged ambiguous rows badged rather than
  hidden. A first fetch that fails warns beside the first-run CTA; a
  failed refresh keeps the old rows under one warning naming the error
  and the snapshot's date, and a refresh in flight polls the snapshot
  until the server's flag clears. `POST /api/leaderboard/refresh` only
  starts the fetch; results arrive through the next read.

## Lists

A collection that can grow uses one shape, proven at 5,000 items by
`tests/growth.mjs` (fixture factory, mounted-row counter, spy) and the
reference demo `tests/growth-demo.test.mjs`:

- **Paging** — `createPagedCollection` (`lib/paged.js`) owns the keyed
  collection: `loadFirst`/`loadNext` page through the contract's
  `offset`/`cursor` paging and `place: 'prepend'` puts new pages at the
  front. `refreshHead()` refetches the first page and merges by `keyOf`.
  An offset list on the append side joins it with `mergeHead`: the page's
  last row must be held and every held row above it must be on the page.
  A page that does not prove this makes the controller read the held
  range again, and so does a `loadNext` page that repeats a held row. The
  paging offset is the number of held rows, so it follows an insert and a
  row dropped by `updateItem`. The sidebar's thread list uses the same
  `mergeHead` and also checks the server's total. On a cursor or prepend
  list the page replaces the head range, and a page that shares no key
  with the held rows resets the list. Controller state restores from a
  bounded LRU (`lib/lru.js`, 50 keys).
- **Windowing** — `WindowedList` (`components/windowed-list.js`) owns
  its scroll element: a focusable root with `role="list"` that mounts
  only the rows around the viewport plus overscan and pads the rest
  with spacers, so the DOM stays bounded and the scroll extent stays
  correct. `height` is required — a px length like `'600px'` for a
  fixed box, or `'100%'` for a flex child with a definite height and
  `min-h-0`. The list scrolls inside itself; never drop it into a pane
  that also scrolls as a scroll trap. ↑/↓/Enter and click drive the
  active row (`activeKey` controlled, or the uncontrolled key that
  `restoreKey` brings back with the scroll position);
  `isSelectable` keeps group headers out of it, and the component
  knows nothing about paging — `onEndReached`/`onStartReached` only
  report the window's edges. The `keyOf` given to `WindowedList` and
  `createPagedCollection` must be a module-level function or memoized —
  an inline arrow defeats the memo on every render, the same trap as
  `text` in `searchItems`.
- **A list inside a pane that already scrolls** uses `WindowedRows`
  (`components/windowed-rows.js`): the sidebar's Threads section, above
  Channels, is one, and shows its newest few rows until *Load more*. It
  takes the pane's ref as `scroller`, mounts the rows around the visible part
  of that pane, and keeps the focused row, its neighbours, and a dragged row
  mounted wherever the pane scrolls. The caller holds `heights`, a Map, so a
  list that unmounts for a search comes back at the same row.
- A Settings page whose list is the page marks its root `data-fill`
  (`styles/app.css`): the page takes the screen's height and the list
  inside is the one thing that scrolls. Memory does this, and Skills on a
  wide screen; on a phone the Skills catalog shows a bounded slice in the
  page with Previous and Next instead.
- After a change that can move rows anywhere, call the collection's
  `reload()`: it re-reads the loaded pages and swaps them in at once, so
  the owner keeps their place. `loadFirst` is for a new filter.
- **Search** — `searchItems` (`lib/search.js`) matches every word of
  the query and ranks pinned and recent hits first. Its per-item text
  cache is keyed on the identity of the `text` function, so `text`
  must be a module-level function or memoized — an inline arrow
  defeats the cache and rescans every item on each search. A model
  picker's search also matches the model's raw id, and every surface
  that filters models uses `searchMatches` (`lib/search.js`).
- **Scale** — the yardstick is 5,000 items (web/AGENTS.md → *Data
  growth*): the server's paging, a bounded DOM, search, memoized
  derived data, and state that survives navigation. A change that
  renders or fetches a collection proves it at that size.

## Development

```sh
make build && NUSASHELL_WEB_DIR=web ./bin/nusashell serve --port 18080
```

`NUSASHELL_WEB_DIR` serves the UI from disk instead of the embedded copy, so
edits show on reload. `make test-web` syntax-checks the sources.
`make lint-web` (Biome unused imports/vars + Knip module graph) uses
devDependencies under `web/node_modules` only — still no runtime npm or
build step; `vendor/` remains what the browser loads.

`go run ./scripts/seed-growth -data-dir <dir> -n 5000` fills an empty data
dir with deterministic rows — provider models, skills, memories, tickets
with comments and activity, threads, and leaderboard rows — through the
same repository seams the server uses, with no API path and no raw SQL.
Guards run before any write: `-data-dir` is required and must not equal,
sit inside, or contain the owner's configured storage dir (exit 2); the
storage lease must be free, so a running serve makes it exit 1; and an
existing non-empty dir is refused so a seed stays deterministic. Point it
at a scratch dir on a durable filesystem —
`/var/tmp/nusashell-growth-<name>` is the
pattern the growth evidence uses — then serve it with
`CONFIG_PATH=<dir>/config.json` and count the collections through the
list APIs.

## Tests

`make test-web` (part of `make check-web` / `make check`) syntax-checks
every source and runs `tests/*.test.mjs` with Node's built-in runner.
`tests/register.mjs` lets the modules load under Node (their `/vendor/...`
imports are paths under `web/`), and `tests/env.mjs` stands in for the
browser: `location` with `hashchange`, `localStorage`, a scriptable
`fetch` (`mockApi`), and a `WebSocket` the test opens and feeds frames by
hand. `chat.test.mjs` drives the real controller that way;
`turn.test.mjs`, `references.test.mjs`, and `api.test.mjs` cover the pure
modules. `tests/dom.mjs` is the DOM shim: it parses the renderer's markup (tags,
attributes, and entities; comments are dropped) and has the `createRange`,
`createTreeWalker`, `dataset`, and `replaceWith` the passes use, so a test can
assert what Markdown rendering and its passes produce in Node
(`mentions.test.mjs`, `usermark.test.mjs`). What needs a DOM — components and
`follow.js` — is checked in the browser, and so are geometry, CSS, and the click
paths, which the shim cannot draw.

A test that waits for a render uses `sleep` (`tests/sleep.mjs`, also exported by
`env.mjs`), never a timer of its own: it waits for event-loop turns as well as
time, so a busy machine does not fail it. A test about a time limit moves a mock
clock by hand (`toast.test.mjs`).

Each spawned test-file process is bounded so a runaway test fails instead of
OOM-killing the host: `WEB_TEST_HEAP_MB` (default 1024) caps the V8 heap
through `NODE_OPTIONS`, which reaches every child `--test` spawns — worst case
`WEB_TEST_CONCURRENCY` × heap is 4 GiB at the defaults — and
`WEB_TEST_TIMEOUT_MS` (default 60000) fails a hung test. Override with
`make test-web WEB_TEST_HEAP_MB=... WEB_TEST_TIMEOUT_MS=...` (and
`WEB_TEST_CONCURRENCY=...` for the file count). These are soft limits on the
V8 heap, not a process RSS limit.
