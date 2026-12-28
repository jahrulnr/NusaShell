# Excel

## Edit without losing things

`openpyxl` drops what it does not understand, without an error: some charts, images,
shapes, slicers, and pivot details. Before editing an existing workbook:

1. Run `check_office.py` on it to see which parts it has.
2. Load `.xlsm` with `keep_vba=True`.
3. After saving, run `check_office.py new.xlsx --original old.xlsx`. If a part
   disappeared, edit the sheet's XML directly, or script LibreOffice instead.
4. After a raw XML edit, the old results stay in the file, and neither the checker nor a
   LibreOffice conversion notices. Delete the cached `<v>` of every formula cell, set
   `fullCalcOnLoad="1"` on `calcPr` in `workbook.xml`, recalculate, and compare one
   changed total by hand.

- Load twice when you need both views: formulas by default, calculated values with
  `data_only=True`. **Never save a workbook opened with `data_only=True`**: every
  formula becomes a fixed value.
- Inserting or deleting rows with `openpyxl` does not update formulas, merged cells,
  or conditional formats that point below them. Prefer appending, or rewrite the
  references and check them.
- `openpyxl` stores formulas without results. Viewers that do not calculate, and any
  later script, see empty cells. Recalculate by converting through LibreOffice:
  `soffice --headless --convert-to xlsx --outdir OUT file.xlsx`, and compare that copy
  with the original before delivering it.

## Build

- Real types: dates as dates, amounts as numbers with a number format, IDs and phone
  numbers as text. `"Rp 1.500"` typed as text cannot be summed.
- Formula names and separators are stored in English with commas (`SUM(A1,B1)`), even
  when the owner's Excel shows `;` and local names. Number formats too: `#,##0`, never `#.##0`.
- Functions added after Excel 2007 need their stored prefix, or the cell shows `#NAME?`:
  `_xlfn.XLOOKUP`, `_xlfn.CONCAT`, `_xlfn._xlws.FILTER`.
- Totals and ratios are formulas. Put inputs in labeled cells and refer to them.
- Lookups: use exact match. `XLOOKUP`, `FILTER`, and other new functions fail in older
  Excel; `INDEX`/`MATCH` works everywhere.
- Outside text starting with `=` becomes a formula in `openpyxl`; set
  `cell.data_type = "s"` after assigning it. In a CSV meant for Excel, `=`, `+`, `-`, and
  `@` can all run: prefix such text with an apostrophe, but not real negative numbers.
- Make it usable: freeze the header, add a filter, set column widths (`####` means too
  narrow), align numbers right, state units in the header, set the print area with
  the header repeated and one page wide.

## Check

- No `#REF!`, `#DIV/0!`, `#N/A`, `#VALUE!`, or `#NAME?`. Fix the cause; do not wrap
  everything in `IFERROR`, which hides the next mistake.
- Recalculate one row and each total independently and compare.
- Test the first and last row of every filled range: off by one is the usual error.
- Look at a rendered page for width, wrapping, and number format.
