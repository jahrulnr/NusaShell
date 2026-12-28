# Word and PDF

## Word: create

With `python-docx`:

- Set page size and margins first; its default template is US Letter.
- Change the built-in styles (`Normal`, `Heading 1`, `List Bullet`, `Table Grid`)
  instead of formatting each run. For East Asian text also set the `w:eastAsia` font.
- Table widths must be set on every cell, not only the column, or Word ignores them.
  Mark the header row to repeat across pages.
- Page numbers and a contents table are fields; never type the numbers. Page numbers fill
  in on conversion, a contents table does not. Update it with a LibreOffice UNO script
  before exporting, or set `updateFields` and tell the owner that Word will ask to update
  when it opens.

## Word: edit

- Word splits one visible sentence into several runs, so a search in single runs
  misses text. Join the runs of a paragraph to find it, then change only the affected
  runs. Assigning `paragraph.text` destroys the formatting inside it.
- Text also lives in tables, headers, footers, text boxes, footnotes, and content
  controls. `document.paragraphs` returns only the body's top level.
- Someone else's contract or report: ask whether they want tracked changes. A tracked
  edit is `w:ins` and `w:del` with an author and date in `word/document.xml`; deleted
  text goes in `w:delText`. Keep the original run properties in both.
- To edit XML directly, unzip into an empty folder, change only the needed part, and
  zip it again with `[Content_Types].xml` first. Do not pretty-print: added whitespace
  can show up in the text.
- Filling a template: list every placeholder first, fill them all, and leave unknown
  values visibly marked and reported, not guessed.

`python-docx` cannot open `.docm`. Edit the XML in the package, or script LibreOffice,
and confirm with `--original` that `vbaProject.bin` is still there.

## PDF: read

- `pdftotext -layout file.pdf -` keeps columns; without it, use `pypdf`. Little or no text means a scan: OCR
  it. Render with `render.py --dpi 300`, check `tesseract --list-langs`,
  then run, for example, `tesseract page.png out -l ind+eng`.
- Check OCR'd names, amounts, and dates against the page image; `0/O`, `1/l`, and
  `5/S` are swapped often.
- Extracted tables shift columns without warning. Compare the totals with the page.
- Invoices and receipts: record the page of each value, then prove the arithmetic
  (quantity × price = line, lines + tax − discount = total). A mismatch is a misread
  until the page shows otherwise. Leave an unreadable value empty and list it.

## PDF: change

| Job | Way |
|---|---|
| Merge, split, rotate, reorder | `qpdf` or `pypdf` |
| Fill a form | List the fields first, with their allowed values; fill, then render |
| "Form" without fields | Overlay text at measured positions, then render to check alignment |
| Change the wording | Edit the source document and export again; PDF text does not reflow |
| Smaller file | Downsample images; compare before and after at 100% |
| Remove confidential text | Delete the content itself; see below |

- A black box over text is not redaction: the text can still be copied. Remove the text
  and image data, and rewrite the whole file; an incremental save keeps the old version
  inside. For high-risk text, turn the page into an image with the area painted over and
  rebuild the PDF from it. Then check with `pdftotext`, OCR of the render, and a count of
  `%%EOF` markers (a linearized file normally has two). Check metadata, bookmarks, and
  attachments too.
- A filled form that looks empty in some viewers lacks appearance streams. Generate
  them, or flatten the form.
- Any edit invalidates a digital signature. Warn before touching a signed file.
