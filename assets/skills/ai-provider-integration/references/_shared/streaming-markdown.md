# Streaming Markdown rendering

Agentic output is Markdown that arrives in chunks: prose, fenced code,
tables, diagrams, and tool transcripts interleave and grow token by token.
Rendering it correctly while it streams is hard for every frontend — and for
an LLM writing that frontend. Treat it as a **required capability** of any
chat or agent UI built on an LLM integration, not as polish.

Last verified: 2026-11-21 against marked 18.2.1, DOMPurify 3.4.18, Pele 1.13.0
while building the NusaLLM WebUI.

## Requirement

A conversational or agentic UI that renders model output MUST:

1. Render **GitHub-flavored Markdown** with GitHub parity on the conformance
   corpus below: ATX and setext headings, emphasis/strong/strike, ordered,
   nested and task lists, links (inline, reference, autolink), fenced and
   indented code with language highlighting, tables with alignment,
   blockquotes (nested), horizontal rules, footnotes (`[^id]`), and the
   inline HTML GitHub allows (`<kbd>`, `<del>`, `<sup>`, `<dl>`,
   `<details>`, …).
2. Render **per chunk** without corrupting earlier output: the final DOM
   after streaming must equal a one-shot render of the complete source.
3. Stay **safe**: model text is untrusted (see the cross-provider rules in
   `SKILL.md`). Sanitize every render.

## Conformance corpus

Use the "Full Markdown" cheat sheet as the acceptance fixture:
<https://gist.github.com/allysonsilva/85fff14a22bbdf55485be947566cc09e>
(`Full-Markdown.md`, ~630 lines; vendor a copy into the project's test
fixtures — do not fetch it at test time).

Pass criteria, checked in a real browser:

- every `# Section` of the corpus renders as its own heading (16 in the
  2026-11 revision) — a lower count means a code fence swallowed content;
- every example fence renders as one code block containing exactly its own
  lines, and the rendered example under it is formatted, not literal;
- tables, task-list checkboxes, nested blockquotes, footnote references and
  their definitions, and the inline-HTML `<dl>` all render;
- images and embeds render as an inert placeholder (never fetched) unless the
  product explicitly allows remote media.

## Per-chunk rendering rules

- **Keep the raw source canonical.** Append chunks to a string and render a
  projection of it. Never parse a chunk on its own and concatenate HTML — a
  chunk can split a delimiter, link, fence, or table row.
- **Re-render only what changed.** Lex the source into top-level blocks and
  reuse DOM for blocks whose raw text is unchanged; only the trailing block
  normally changes. Key reuse by raw text plus any document-wide state the
  block depends on (reference-link definitions, footnote definitions), since a
  later chunk can change how an earlier block resolves.
- **Unclosed fences are normal while streaming.** Show them as plain code
  (badge it, e.g. `mermaid · streaming`); run highlighting or diagram layout
  only once the fence closes. Never append synthetic closing delimiters to the
  stored source.
- **Diagrams and other async renders** commit only to the current target:
  invalidate on every source change and drop stale results (see
  `responsive-ui`'s agentic-chat reference for the revision/mount-token
  pattern). Preflight-reject diagram sources carrying HTML, click handlers,
  external URLs, or config directives; sanitize the produced SVG.
- **Batch updates** per animation frame (with a timer fallback so hidden tabs
  still progress), and keep the reader's scroll anchor: follow the live end
  only while the reader is there.

## Known parser pitfalls

| Pitfall | Symptom | Fix |
|---|---|---|
| Closing fence followed by a tab (```` ```\t ````) — valid CommonMark, rejected by marked 18 | One code block swallows the rest of the document | Before lexing, strip trailing blanks on bare fence lines: `/^( {0,3}(?:`{3,}\|~{3,}))[ \t]+$/gm → '$1'` |
| Footnotes are not core GFM in most JS parsers | `[^1]` shows literally | Lift `[^id]:` definitions (skipping fenced code), add an inline extension for references, render definitions as a trailing block |
| Raw HTML escaped wholesale | `<kbd>`, `<del>`, `<dl>` show as text | Pass raw HTML through the sanitizer with a tag/attribute allowlist instead of escaping it |
| Raw HTML allowed with `class`/`style` | Model output can overlay or restyle the app (e.g. `class="fixed inset-0"`) | Strip `style`, `on*`, `id`; keep only the renderer's own class names |
| Images in Markdown | Remote fetch leaks the viewer's IP and can track | Render `[image: alt]` placeholders unless remote media is a product feature |
| Bare `#fragment` links | Collide with hash routing | Drop or rewrite them; allow only http(s), mailto, same-origin paths |

## Visual rhythm

Rendered blocks need vertical breathing room in every context, including
inside list items: give code blocks and diagrams their own block margin
(≈0.6–0.9em) rather than relying on `<pre>` margins, so a fence directly
after a list line or paragraph is not flush against it.

## Verification

- **Corpus test:** render the corpus one-shot and check the pass criteria
  above in a browser.
- **Chunk replay test:** feed the same corpus in random chunk sizes (1 char,
  small, line-sized, large) and assert the final DOM equals the one-shot DOM.
- **Late-definition test:** stream a reference link or footnote reference
  before its definition; the earlier block must update when it arrives.
- **Sanitizer test:** render `<img onerror>`, `javascript:` links,
  `<script>`, `<iframe>`, `<form>`, and `<div class="fixed inset-0"
  style=… onclick=…>`; assert nothing executes, nothing is fetched, and no
  foreign class/style survives.
- **Scroll test:** with a long transcript, stream at the bottom (follows),
  then scroll up mid-stream (does not jump).
