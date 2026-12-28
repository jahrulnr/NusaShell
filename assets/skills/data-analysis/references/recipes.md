# Recipes

- [SQL that stays correct](#sql-that-stays-correct)
- [Reconcile two lists](#reconcile-two-lists)
- [A spreadsheet someone will maintain](#a-spreadsheet-someone-will-maintain)
- [Large files](#large-files)

## SQL that stays correct

- Read-only account or transaction, and a `LIMIT` while exploring. Check the cost
  before scanning a big production table; prefer a replica.
- Dates: `ts >= '2026-03-01' AND ts < '2026-04-01'`. `BETWEEN` with a date drops
  most of the last day. Write the bounds in the reporting time zone too, for example
  `ts >= TIMESTAMPTZ '2026-03-01 00:00+07'`, and convert before grouping by day.
  Otherwise UTC data loses the first seven hours of a WIB month and gains the next one's.
- Two one-to-many joins multiply each other. Aggregate each side in its own CTE to
  the same grain, then join.
- `COUNT(col)` skips NULL, `COUNT(*)` does not. `NOT IN` with a NULL in the list
  returns nothing; use `NOT EXISTS`.
- A condition on the right table in `WHERE` turns a `LEFT JOIN` into an inner one.
  Put it in `ON`.
- Integer division truncates in PostgreSQL, SQL Server, and SQLite. Multiply by
  `1.0`, and guard zero with `NULLIF(x, 0)`.
- Days with no rows are missing from `GROUP BY`. Join a calendar when the gap matters.

## Reconcile two lists

Bank against ledger, system A against system B, stock against count:

1. Normalize the key on copies of both sides: trim, case, date format. Keep the original
   value beside it. Pad or strip leading zeros only when one side is known to have lost
   them, and check that no two original keys become the same.
2. Check duplicates per side. When keys repeat, number the repeats on each side
   (`ROW_NUMBER()` over key and amount) and join on that number too, so each row matches at
   most once.
3. Produce four groups: matched, amount differs, only in A, only in B.
4. Prove completeness: total A − only in A + only in B + differences (B − A) = total B.
   If this does not close to zero, a row was lost or counted twice.
5. For what remains, try in order: timing (a day either side), one payment for
   several invoices, fees or tax, swapped digits (the difference is divisible by 9).
   Mark these "suggested", never "matched", so a person confirms them.

## A spreadsheet someone will maintain

- Separate raw data, assumptions, and results into sheets. Leave raw data untouched.
- Results are formulas, not pasted values. Each assumption lives in one labeled
  cell with its unit; no numbers typed inside a formula.
- One table per sheet, one header row, no merged cells or blank rows in the data.
- Add a check row that must equal zero, and show it near the result.
- Use the `office-files` skill to build and verify the file.

## Large files

Do not load a file into the conversation: profile it, then query it. SQLite is in
Python's standard library and handles millions of rows. Convert values in Python before
the import, with an explicit rule per column: insert NULL for blanks and count the values
that failed. Do not leave it to SQLite's `CAST`, which never fails: `'1.234,56'` becomes
1.234, and `'N/A'` or `''` becomes 0. DuckDB reads CSV and Parquet directly when it is installed. Test on a
sample, then run on everything: a sample hides rare bad rows.
