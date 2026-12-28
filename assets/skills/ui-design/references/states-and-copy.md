# States and copy

Read this for any view that loads, submits, or can be empty.

## Choose by what the person is looking at

| Situation | Show | Avoid |
|---|---|---|
| First load, final shape known | Placeholder with the same footprint | A spinner that collapses the layout |
| First load, shape unknown | Spinner or progress with a short label | A skeleton that guesses wrong |
| Refresh of visible data | Keep the old data, add a small busy mark | Blanking the view |
| Button action | Busy state in that button, label kept | A full-page overlay |
| Work longer than about 10 seconds | Steps or progress, a cancel, and leave to go on | An endless spinner |
| Accepted but not finished (payment, export) | "Processing", a reference, where the result will appear | "Success" |
| Several independent panels | Each panel loads and fails alone | One failure blanks the page |

Timing values are starting points; adjust them to the product:

- Wait about 300 ms before showing a busy mark, so quick answers do not flash.
  Acknowledge the press itself at once.
- Once shown, keep it about 500 ms.
- Never let a wait run forever. End it with a result or an error, and set the
  limit from the slowest layer behind it, not from a guess in the frontend.

## Three states that look alike

Empty, no match, and failed must never share one "No data" message.

- **Empty, first use:** say what will live here and offer the first action.
- **Empty, all done:** say so plainly. Do not push a new task.
- **No match:** repeat the query or filters and offer to clear them.
- **Failed:** say it could not load and offer to try again. Never show zero for
  a number that failed to load.

## Forms and actions

- Put labels above fields and keep them visible. A placeholder is an example,
  not a label.
- Validate a field after the person leaves it, not while they are still typing.
  Once a field shows an error, clear it as soon as the value is valid.
- After a failed submit, keep every value, show the errors at the fields, and
  move focus to the first one, or to a summary when there are several.
- Prefer an enabled submit that explains what is missing over a disabled one
  that explains nothing. If it must be disabled, say why beside it.
- Block a double submit while the request runs.
- **A timeout on a change is not a failure.** The server may have finished. Say
  "We could not confirm whether this was saved", check the current state, and
  only then offer to retry. A blind retry can pay or send twice.
- Drop answers that belong to an older query or a screen already left.
- Show a change before the server confirms only when it is cheap to undo. If it
  fails, put it back and say so.
- Use undo for frequent, reversible actions. Use a confirmation for rare,
  permanent ones, and name the object and the consequence in it.

## Where a message goes

- Problem with one field: at the field.
- Problem with one section: in that section, with its retry.
- Problem with the whole page or connection: a banner that stays.
- Toast: only for a finished action that needs no response. Anything the person
  must read, fix, or copy stays on the screen.

## Copy

Write strings as part of the design, before styling. Match the product's
language and level of formality.

- **Buttons** name the result: "Send invoice", not "Submit" or "OK". In a
  confirmation, repeat the verb: "Delete 3 files" / "Keep files".
- **Errors** give what happened, whether work is safe, and the next step. Put a
  code or raw detail behind "Details", with a way to copy it.
- **No blame, no jokes in a failure, no apology without a next step.**
- **One name per thing.** If the menu says "Workspace", the error may not say
  "Project".
- **Numbers and dates** follow the locale, with a unit and a time zone when it
  matters. Add the exact time to relative ones older than a day.

| Weak | Better |
|---|---|
| Error 500 | The report did not load. Your filters are kept. **Try again** |
| Invalid input | Enter a date after 1 March 2027 |
| No data | No invoices yet. Invoices you send appear here. **Create invoice** |
| Are you sure? | Delete "Q3 budget"? Its 4 sheets cannot be restored. |
| Something went wrong while saving | Not saved: you are offline. We keep your draft on this device. |

Only promise what the product does. The last example is wrong unless the draft
really is stored.

Plan for translation: leave roughly a third more room for short labels, do not
build sentences from pieces, and do not put text inside images. Indonesian, for
example, has no plural form, so "3 file" needs no ending, but its labels often
run longer than English.
