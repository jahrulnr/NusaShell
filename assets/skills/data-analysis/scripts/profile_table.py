#!/usr/bin/env python3
"""Profile a CSV or TSV before analysis. Standard library only; never edits the file."""

import argparse
import csv
import json
import re
import sys
from collections import Counter
from itertools import islice

BLANK_WORDS = {"-", "--", "n/a", "na", "null", "none", "nan", "#n/a", "kosong"}
PLAIN = re.compile(r"[+-]?\d+(?:[.,]\d+)?")
DOT_GROUPS = re.compile(r"[+-]?\d{1,3}(?:\.\d{3})+(?:,\d+)?")
COMMA_GROUPS = re.compile(r"[+-]?\d{1,3}(?:,\d{3})+(?:\.\d+)?")
ISO_DATE = re.compile(r"\d{4}-\d{1,2}-\d{1,2}(?:[T ].*)?")
SLASH_DATE = re.compile(r"(\d{1,2})[/.-](\d{1,2})[/.-](\d{4}|\d{2})(?:\s.*)?")
# Distinct values held per column; past it the count is reported as a minimum.
DISTINCT_CAP = 100_000


def classify(value):
    """Return (kind, hint) for one nonempty cell."""
    text = re.sub(r"^(?:rp\.?|idr|usd|[$€£])\s*|\s*%$", "", value.strip(), flags=re.I)
    if ISO_DATE.fullmatch(text):
        return "date", None
    match = SLASH_DATE.fullmatch(text)
    if match:
        first, second = int(match[1]), int(match[2])
        if first > 12 >= second:
            return "date", "day-first"
        if second > 12 >= first:
            return "date", "month-first"
        if first <= 12 and second <= 12:
            return "date", "ambiguous-date"
    if DOT_GROUPS.fullmatch(text) or COMMA_GROUPS.fullmatch(text):
        dots, commas = text.count("."), text.count(",")
        if dots + commas == 1:
            return "number", "ambiguous-number"
        dot_thousands = dots > 1 or (dots and commas and text.index(".") < text.index(","))
        return "number", "dot-thousands" if dot_thousands else "comma-thousands"
    if PLAIN.fullmatch(text):
        digits = re.sub(r"\D", "", text)
        if re.fullmatch(r"0\d+", text):
            return "number", "leading-zero"
        if len(digits) > 15:
            return "number", "over-15-digits"
        if "," in text:
            return "number", "decimal-comma"
        if "." in text:
            return "number", "decimal-point"
        return "number", None
    return "text", None


def detect(path, encoding, delimiter):
    with open(path, "rb") as handle:
        head = handle.read(65536)
    if encoding is None:
        if head.startswith((b"\xff\xfe", b"\xfe\xff")):
            encoding = "utf-16"
        else:
            encoding = "utf-8-sig"
            try:
                with open(path, encoding=encoding, newline="") as handle:
                    while handle.read(1 << 20):
                        pass
            except UnicodeDecodeError:
                encoding = "cp1252"
    if delimiter is None:
        sample = head.decode(encoding, errors="replace")
        try:
            delimiter = csv.Sniffer().sniff(sample, delimiters=",;\t|").delimiter
        except csv.Error:
            first = sample.splitlines()[0] if sample else ""
            delimiter = max(",;\t|", key=first.count)
    return encoding, delimiter


def profile(path, encoding, delimiter, keys, skip):
    encoding, delimiter = detect(path, encoding, delimiter)
    csv.field_size_limit(min(sys.maxsize, 2**31 - 1))
    # cp1252 leaves five bytes undefined; replace them rather than stop.
    with open(path, encoding=encoding, errors="replace", newline="") as handle:
        reader = csv.reader(handle, delimiter=delimiter)
        for _ in islice(reader, skip):
            pass
        header = next(reader, None)
        if not header:
            raise ValueError("no header row found")
        names = [name.strip() for name in header]
        missing = [key for key in keys if key not in names]
        if missing:
            raise ValueError(f"key column not found: {', '.join(missing)}; columns: {', '.join(names)}")
        key_at = [names.index(key) for key in keys]
        columns = [
            {"empty": 0, "blank_words": Counter(), "kinds": Counter(), "hints": Counter(),
             "distinct": set(), "capped": False, "samples": [], "spaces": 0}
            for _ in names
        ]
        rows, blank_lines, widths = 0, 0, Counter()
        seen_rows, seen_keys, duplicate_rows, duplicate_keys, empty_keys = set(), set(), 0, 0, 0
        bad_widths = []
        for row in reader:
            if not any(cell.strip() for cell in row):
                blank_lines += 1
                continue
            rows += 1
            widths[len(row)] += 1
            if len(row) != len(names) and len(bad_widths) < 5:
                bad_widths.append(reader.line_num)
            digest = hash(tuple(row))
            duplicate_rows += digest in seen_rows
            seen_rows.add(digest)
            if key_at:
                key = tuple(row[at].strip() if at < len(row) else "" for at in key_at)
                if not all(key):
                    empty_keys += 1
                else:
                    duplicate_keys += key in seen_keys
                    seen_keys.add(key)
            for at, column in enumerate(columns):
                raw = row[at] if at < len(row) else ""
                value = raw.strip()
                column["spaces"] += raw != value
                if not value:
                    column["empty"] += 1
                    continue
                if value.lower() in BLANK_WORDS:
                    column["blank_words"][value] += 1
                    continue
                kind, hint = classify(value)
                column["kinds"][kind] += 1
                if hint:
                    column["hints"][hint] += 1
                if len(column["distinct"]) < DISTINCT_CAP:
                    column["distinct"].add(value)
                elif value not in column["distinct"]:
                    column["capped"] = True
                if len(column["samples"]) < 3 and value not in column["samples"]:
                    column["samples"].append(value[:40])

    warnings = []
    if any(not name for name in names):
        warnings.append("header has an empty column name; is this the real header row? (--skip N)")
    repeated = [name for name, count in Counter(names).items() if name and count > 1]
    if repeated:
        warnings.append(f"repeated column names: {', '.join(repeated)}")
    if bad_widths:
        wrong = rows - widths[len(names)]
        warnings.append(f"{wrong} rows do not have {len(names)} cells, first near lines {bad_widths}")
    if duplicate_rows:
        warnings.append(f"{duplicate_rows} rows repeat an earlier row exactly")
    if duplicate_keys:
        warnings.append(f"{duplicate_keys} rows repeat an earlier key ({', '.join(keys)})")
    if empty_keys:
        warnings.append(f"{empty_keys} rows have an empty key ({', '.join(keys)})")

    report = []
    for name, column in zip(names, columns):
        kinds, hints = column["kinds"], column["hints"]
        notes = []
        if len(kinds) > 1:
            notes.append("mixed types: " + ", ".join(f"{kind} {count}" for kind, count in kinds.most_common()))
        if column["blank_words"]:
            notes.append("blank words: " + ", ".join(f"{word!r} {count}" for word, count in column["blank_words"].most_common(4)))
        if column["spaces"]:
            notes.append(f"{column['spaces']} cells have outer spaces")
        if hints["leading-zero"]:
            notes.append("leading zeros: keep as text")
        if hints["over-15-digits"]:
            notes.append("over 15 digits: keep as text")
        dot = hints["dot-thousands"] + hints["decimal-comma"]
        comma = hints["comma-thousands"] + hints["decimal-point"]
        if dot and comma:
            notes.append(f"two number formats: 1.234,5 style {dot}, 1,234.5 style {comma}")
        if hints["ambiguous-number"]:
            evidence = "other cells suggest 1.234,5 style" if dot > comma else "other cells suggest 1,234.5 style" if comma > dot else "no other cell decides it"
            notes.append(f"{hints['ambiguous-number']} numbers like 1.234 or 1,234 are ambiguous; {evidence}")
        if hints["day-first"] and hints["month-first"]:
            notes.append(f"two date orders: day first {hints['day-first']}, month first {hints['month-first']}")
        elif hints["ambiguous-date"]:
            evidence = "other cells are day first" if hints["day-first"] else "other cells are month first" if hints["month-first"] else "no other cell decides the order"
            notes.append(f"{hints['ambiguous-date']} dates like 03/04 are ambiguous; {evidence}")
        report.append({
            "name": name,
            "type": kinds.most_common(1)[0][0] if kinds else "empty",
            "empty": column["empty"],
            "distinct": f">={DISTINCT_CAP}" if column["capped"] else len(column["distinct"]),
            "samples": column["samples"],
            "notes": notes,
        })
    return {
        "encoding": encoding, "delimiter": delimiter, "rows": rows, "columns": len(names),
        "blank_lines": blank_lines, "warnings": warnings, "fields": report,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("path")
    parser.add_argument("--key", action="append", default=[], metavar="COLUMN",
                        help="column that should identify a row; repeat for a composite key")
    parser.add_argument("--skip", type=int, default=0, help="lines above the header row")
    parser.add_argument("--encoding", help="override detection")
    parser.add_argument("--delimiter", help="override detection")
    parser.add_argument("--json", action="store_true", help="machine-readable output")
    args = parser.parse_args()
    for stream in (sys.stdout, sys.stderr):
        stream.reconfigure(encoding="utf-8", errors="replace")
    try:
        result = profile(args.path, args.encoding, args.delimiter, args.key, args.skip)
    except (OSError, ValueError, LookupError, csv.Error) as error:
        print(f"error: {error}", file=sys.stderr)
        return 1
    if args.json:
        print(json.dumps(result, ensure_ascii=False, indent=2))
        return 0
    print(f"{result['rows']} rows, {result['columns']} columns, "
          f"encoding {result['encoding']}, delimiter {result['delimiter']!r}, blank lines {result['blank_lines']}")
    for warning in result["warnings"]:
        print(f"! {warning}")
    for field in result["fields"]:
        print(f"\n{field['name'] or '(no name)'}: {field['type']}, empty {field['empty']}, "
              f"distinct {field['distinct']}, e.g. {' | '.join(field['samples'])}")
        for note in field["notes"]:
            print(f"  ! {note}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
