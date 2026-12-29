---
name: data-analysis
description: Use when answering a question from data — a CSV, Excel sheet, log export, or SQL database — "analisa data ini", "why did sales drop", totals, trends, comparisons, reconciling two lists, cleaning a messy table, KPIs, or a chart. Checks the data and the numbers before stating a conclusion.
metadata:
  short-description: Turn a table into checked numbers
---

# Data analysis

A wrong number looks exactly like a right one. Know the data, compute with code,
check the result a second way, then answer in one sentence.

## 1. Pin the question

Write down, from the request or a stated default:

- **The decision** the number serves, and who reads it.
- **The metric, exactly:** its unit, what is counted, and what is excluded
  (canceled orders, refunds, tests, tax).
- **The period and time zone**, and the comparison: last month, last year, target.
- **The grain:** what one row is. An order, an order line, or a customer? Most
  wrong totals come from missing this.

Ask only when two readings would give different decisions. Otherwise choose one,
label it, and continue.

## 2. Profile before computing

Leave the source file unchanged. For a CSV or TSV, run the bundled profiler; it
needs only Python's standard library:

```bash
<python> <skill-dir>/scripts/profile_table.py data.csv
<python> <skill-dir>/scripts/profile_table.py orders.csv --key order_id
```

`<python>` is the Python path you got with this skill, or `python3` when you got none.
It also has `openpyxl`. `<skill-dir>` is this skill's folder, not the workspace. Quote
both paths.

It reports encoding, delimiter, row widths, empty cells, duplicate rows and keys,
and columns with mixed types, leading zeros, or ambiguous numbers and dates. For
Excel, list every sheet, hidden ones too, find the real header row, and look for
merged cells, subtotal rows inside the data, and numbers stored as text. For SQL,
read the schema and count rows per table first.

Then settle these; each silently changes the answer:

- **`1.234` is 1234 in Indonesian format and 1.234 in English.** Decide per column
  from its other values, never per cell. The same goes for `03/04/2026`. If every value
  fits both readings, do not guess: a wrong choice is off by 1000. Check the source system
  or a known total, or ask. If one column mixes formats, split it by source file first.
- **IDs are text.** Phone, NIK, postal, and account numbers lose leading zeros, and
  digits beyond 15, when read as numbers.
- **Empty, 0, `-`, and `N/A` differ.** An average over blanks read as zero is wrong.
- **Duplicates:** exact copies, or legitimate repeats at a finer grain?
- **The last period is often incomplete.** Do not compare half a month with a full one.

Record each cleaning step with the number of rows it touched. Never drop rows
silently.

## 3. Compute

- Use code or SQL, never mental arithmetic, and keep the script so the result can
  be repeated.
- **Joins:** check that the key is unique on the side you expect, and count rows
  before and after. A join that adds rows inflates every sum; one that loses rows
  hides data. Report what did not match on both sides.
- **Averages:** do not average averages or percentages; recompute from the parts.
  Report the median beside the mean when values are skewed, as money and time are.
- **Percentages:** state the base. "Up 5 points" and "up 5%" are different claims.
- **Growth from a small base:** give the absolute numbers too.
- For a total that moved, split it (volume × price × mix, or by segment) and show
  which part explains how much.

For SQL patterns, reconciliation, and spreadsheets the owner will maintain, read
`references/recipes.md`.

## 4. Check

At least one check must be independent of your query:

- The total matches a figure the owner already trusts, or the source system.
- The same metric computed from the raw table, before any join.

Then also:

- Three rows recomputed by hand from the raw data.
- The parts add up to the whole. This alone proves little: it also holds when a join
  doubled every row.
- Order of magnitude: is it plausible per day, per customer?

If no independent check is possible, say so in the answer.

A surprising result is a data problem until shown otherwise. Look for a duplicate,
a unit change, or a missing day before writing a story about it.

## 5. Answer

```text
Answer: one sentence with the number, unit, period, and comparison
Why: two or three findings that support it, each with its number
Limits: missing data, assumptions, rows excluded and why
Files: the result table and the script
```

- Correlation is not cause. Write "moved together with" unless something in the
  data isolates the effect.
- Round for the reader, keep full precision in the file, and use the owner's
  number format.
- When the owner may be watching, open a CSV or TSV result with `browser_open_file`;
  it shows as a table they can sort and search.

**Chart** only when a shape matters more than the values. Trend over time: line.
Compare categories: horizontal bars, sorted. Parts of a whole: stacked bar;
avoid a pie beyond three slices. Relation: scatter. Start bars at zero, label
directly instead of using a legend where possible, never use two y-axes, and put
the finding in the title: "Refunds doubled in March", not "Refunds by month".
Render it and look at it before sending.
