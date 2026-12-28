#!/usr/bin/env python3
"""Check a .docx, .xlsx, or .pptx for damage and leftovers. Standard library only; reads, never writes."""

import argparse
import posixpath
import re
import sys
import zipfile
from collections import Counter
from urllib.parse import unquote
from xml.etree import ElementTree

MAIN = {"docx": "word/document.xml", "xlsx": "xl/workbook.xml", "pptx": "ppt/presentation.xml"}
WORD = "{http://schemas.openxmlformats.org/wordprocessingml/2006/main}"
SHEET = "{http://schemas.openxmlformats.org/spreadsheetml/2006/main}"
DRAWING = "{http://schemas.openxmlformats.org/drawingml/2006/main}"
SLIDE = "{http://schemas.openxmlformats.org/presentationml/2006/main}"
RELATION = "{http://schemas.openxmlformats.org/package/2006/relationships}Relationship"
# Functions newer than Excel 2007 are stored as _xlfn.NAME; the bare name shows #NAME?.
UNPREFIXED = re.compile(r"(?<![\w.])(XLOOKUP|XMATCH|FILTER|UNIQUE|SORT|SORTBY|SEQUENCE|LET|LAMBDA|CONCAT|TEXTJOIN|IFS|SWITCH|MAXIFS|MINIFS)\(")
# A part larger than this is refused: it is a zip bomb or needs a different tool.
MAX_PART = 512 * 1024 * 1024
LEFTOVER = re.compile(
    r"lorem ipsum|click to (?:add|edit)[\w ]*|klik untuk (?:menambah|mengedit)[\w ]*"
    r"|\{\{[^{}]{1,60}\}\}|<<[^<>]{1,60}>>|\b(?:TODO|TBD|FIXME|XXXX+)\b"
    r"|\[(?:insert|isi|nama|name|date|tanggal|company|perusahaan)\b[^\]]{0,60}\]", re.I)


class Report:
    def __init__(self):
        self.errors, self.warnings, self.info = [], [], []


def read(package, name):
    info = package.getinfo(name)
    if info.file_size > MAX_PART:
        raise ValueError(f"{name} unpacks to {info.file_size} bytes; refused")
    return package.read(info)


def leftovers(report, place, text):
    for found in dict.fromkeys(match.group(0).strip() for match in LEFTOVER.finditer(text)):
        report.warnings.append(f"{place}: leftover text {found!r}")


def parse_package(package, report):
    """Parse every XML part and check that relationships point at parts that exist."""
    names = set(package.namelist())
    trees = {}
    for name in sorted(names):
        if not name.endswith((".xml", ".rels")):
            continue
        data = read(package, name)
        if b"<!DOCTYPE" in data[:1024]:
            report.errors.append(f"{name}: contains a DOCTYPE, which Office files never have")
            continue
        try:
            trees[name] = ElementTree.fromstring(data)
        except ElementTree.ParseError as error:
            report.errors.append(f"{name}: damaged XML ({error})")
    for name, tree in trees.items():
        if not name.endswith(".rels"):
            continue
        folder = posixpath.dirname(posixpath.dirname(name))
        for relation in tree.iter(RELATION):
            target = unquote(relation.get("Target", "")).split("#")[0]
            if relation.get("TargetMode") == "External" or not target:
                continue
            path = target.lstrip("/") if target.startswith("/") else posixpath.normpath(posixpath.join(folder, target))
            if path not in names:
                report.errors.append(f"{name}: points at missing part {path}")
    return trees


def numbered(trees, prefix):
    found = [name for name in trees if re.fullmatch(re.escape(prefix) + r"\d+\.xml", name)]
    return sorted(found, key=lambda name: int(re.search(r"(\d+)\.xml$", name)[1]))


def check_docx(trees, report):
    for name, tree in trees.items():
        if not re.fullmatch(r"word/(?:document|header\d*|footer\d*|footnotes|endnotes)\.xml", name):
            continue
        for paragraph in tree.iter(WORD + "p"):
            leftovers(report, name, "".join(node.text or "" for node in paragraph.iter(WORD + "t")))
        changes = sum(1 for tag in ("ins", "del", "moveFrom", "moveTo") for _ in tree.iter(WORD + tag))
        if changes:
            report.warnings.append(f"{name}: {changes} tracked changes are pending")
    comments = trees.get("word/comments.xml")
    count = 0 if comments is None else sum(1 for _ in comments.iter(WORD + "comment"))
    if count:
        report.warnings.append(f"{count} comments are in the file")
    body = trees["word/document.xml"]
    styles = Counter(style.get(WORD + "val", "") for style in body.iter(WORD + "pStyle"))
    paragraphs = sum(1 for _ in body.iter(WORD + "p"))
    report.info.append(f"{paragraphs} paragraphs, {sum(1 for _ in body.iter(WORD + 'tbl'))} tables, "
                       f"{sum(count for style, count in styles.items() if re.match('(?i)heading|judul', style))} headings by style")
    for size in body.iter(WORD + "pgSz"):
        width, height = (int(float(size.get(WORD + side, 0))) for side in ("w", "h"))
        report.info.append(f"page {width / 1440 * 25.4:.0f} x {height / 1440 * 25.4:.0f} mm")
        break
    empty_run = longest = 0
    for paragraph in body.iter(WORD + "p"):
        filled = any(node.tag in (WORD + "t", WORD + "drawing", WORD + "pict", WORD + "br", WORD + "sectPr", WORD + "object")
                     for node in paragraph.iter())
        empty_run = 0 if filled else empty_run + 1
        longest = max(longest, empty_run)
    if longest >= 4:
        report.warnings.append(f"{longest} empty paragraphs in a row; use a page break or spacing")


def check_xlsx(trees, report):
    workbook = trees["xl/workbook.xml"]
    relations = trees.get("xl/_rels/workbook.xml.rels")
    targets = {}
    if relations is not None:
        for relation in relations.iter(RELATION):
            target = relation.get("Target", "")
            targets[relation.get("Id")] = target.lstrip("/") if target.startswith("/") else posixpath.normpath("xl/" + target)
    shared = []
    if "xl/sharedStrings.xml" in trees:
        for item in trees["xl/sharedStrings.xml"].iter(SHEET + "si"):
            shared.append("".join(node.text or "" for node in item.iter(SHEET + "t")))
    for sheet in workbook.iter(SHEET + "sheet"):
        title = sheet.get("name", "?")
        if sheet.get("state", "visible") != "visible":
            report.warnings.append(f"sheet {title!r} is hidden")
        relation_id = next((value for key, value in sheet.attrib.items() if key.endswith("}id")), None)
        tree = trees.get(targets.get(relation_id, ""))
        if tree is None:
            continue
        formulas, uncalculated, cells = 0, [], 0
        for cell in tree.iter(SHEET + "c"):
            at = f"{title}!{cell.get('r', '?')}"
            formula, value = cell.find(SHEET + "f"), cell.find(SHEET + "v")
            text = "" if value is None else value.text or ""
            cells += bool(text) or formula is not None
            if cell.get("t") == "e":
                report.errors.append(f"{at}: {text}")
            if formula is not None:
                formulas += 1
                if "#REF!" in (formula.text or "") and cell.get("t") != "e":
                    report.errors.append(f"{at}: formula refers to #REF!")
                # A quoted string may mention a function name, so it is not searched.
                bare = UNPREFIXED.search(re.sub(r'"[^"]*"', "", formula.text or ""))
                if bare:
                    report.errors.append(f"{at}: {bare[1]} is stored without its _xlfn. prefix and will show #NAME?")
                if value is None:
                    uncalculated.append(cell.get("r", "?"))
            if cell.get("t") == "s" and text.isdigit() and int(text) < len(shared):
                leftovers(report, at, shared[int(text)])
            elif cell.get("t") == "inlineStr":
                leftovers(report, at, "".join(node.text or "" for node in cell.iter(SHEET + "t")))
        if uncalculated:
            report.warnings.append(f"sheet {title!r}: {len(uncalculated)} formulas have no calculated value "
                                   f"(first {', '.join(uncalculated[:3])}); recalculate before delivery")
        report.info.append(f"sheet {title!r}: {cells} filled cells, {formulas} formulas")
    for name in workbook.iter(SHEET + "definedName"):
        if "#REF!" in (name.text or ""):
            report.errors.append(f"defined name {name.get('name')!r} refers to #REF!")


def check_pptx(trees, report):
    size = trees["ppt/presentation.xml"].find(SLIDE + "sldSz")
    width, height = (int(size.get(side, 0)) for side in ("cx", "cy")) if size is not None else (0, 0)
    slides = numbered(trees, "ppt/slides/slide")
    report.info.append(f"{len(slides)} slides, {width / 914400:.2f} x {height / 914400:.2f} in")
    for name in slides:
        tree, place = trees[name], posixpath.basename(name)[:-4]
        if tree.get("show") == "0":
            report.warnings.append(f"{place}: hidden slide")
        titled = False
        for paragraph in tree.iter(DRAWING + "p"):
            leftovers(report, place, "".join(node.text or "" for node in paragraph.iter(DRAWING + "t")))
        for shape in tree.iter(SLIDE + "sp"):
            text = "".join(node.text or "" for node in shape.iter(DRAWING + "t")).strip()
            holder = next(shape.iter(SLIDE + "ph"), None)
            kind = "" if holder is None else holder.get("type", "body")
            titled = titled or bool(text) and kind in ("title", "ctrTitle")
            if holder is not None and not text and kind not in ("dt", "ftr", "sldNum", "pic"):
                report.warnings.append(f"{place}: empty {kind} placeholder")
        # Only top-level shapes: a child of a group is placed in the group's own coordinates.
        top = tree.find(f"{SLIDE}cSld/{SLIDE}spTree")
        for shape in [] if top is None or not width else top:
            offset, extent = next(shape.iter(DRAWING + "off"), None), next(shape.iter(DRAWING + "ext"), None)
            if shape.tag == SLIDE + "grpSpPr" or offset is None or extent is None or extent.get("cx") is None:
                continue
            x, y, w, h = int(offset.get("x")), int(offset.get("y")), int(extent.get("cx")), int(extent.get("cy"))
            slack = width // 200
            if x < -slack or y < -slack or x + w > width + slack or y + h > height + slack:
                label = next(shape.iter(SLIDE + "cNvPr"), None)
                report.warnings.append(f"{place}: {'shape' if label is None else label.get('name')!r} runs off the slide")
        if not titled:
            report.warnings.append(f"{place}: no title")


def lost_parts(package, original, report):
    """Report kinds of parts, such as charts or macros, that the original has more of."""
    def kinds(names):
        return Counter(re.sub(r"\d+(?=\.\w+$)", "", name) for name in names
                       if not name.endswith("/") and not name.startswith("customXml/")
                       and posixpath.basename(name) not in ("calcChain.xml", "sharedStrings.xml", "printerSettings.bin"))
    before, after = kinds(original.namelist()), kinds(package.namelist())
    for kind, count in sorted(before.items()):
        if after[kind] < count:
            report.warnings.append(f"original has {count} of {kind}, this file has {after[kind]}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("path")
    parser.add_argument("--original", help="the file this one was edited from; reports parts that disappeared")
    args = parser.parse_args()
    for stream in (sys.stdout, sys.stderr):
        stream.reconfigure(encoding="utf-8", errors="replace")
    report = Report()
    try:
        with zipfile.ZipFile(args.path) as package:
            kind = next((kind for kind, main_part in MAIN.items() if main_part in package.namelist()), None)
            if kind is None:
                raise ValueError("not a Word, Excel, or PowerPoint file")
            damaged = package.testzip()
            if damaged:
                raise ValueError(f"damaged archive at {damaged}")
            trees = parse_package(package, report)
            if MAIN[kind] in trees:
                {"docx": check_docx, "xlsx": check_xlsx, "pptx": check_pptx}[kind](trees, report)
            if args.original:
                with zipfile.ZipFile(args.original) as original:
                    lost_parts(package, original, report)
    except (OSError, ValueError, zipfile.BadZipFile) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2
    for line in report.info:
        print(line)
    for label, lines in (("ERROR", report.errors), ("warn", report.warnings)):
        for line in lines[:50]:
            print(f"{label}: {line}")
        if len(lines) > 50:
            print(f"{label}: and {len(lines) - 50} more")
    if not report.errors and not report.warnings:
        print("no problems found; now render it and look at the pages")
    return 1 if report.errors else 0


if __name__ == "__main__":
    sys.exit(main())
