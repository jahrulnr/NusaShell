#!/usr/bin/env python3
"""Render an Office or PDF file to a PDF and PNG pages, so it can be looked at.

Word and PowerPoint go through office2pdf, which NusaShell provides, and fall
back to LibreOffice. Excel prefers LibreOffice, because office2pdf neither
calculates formulas nor draws charts. Needs pypdfium2 and Pillow, which
NusaShell's own Python carries.
"""

import argparse
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

NEW_FORMATS = {".docx", ".pptx", ".xlsx"}


def note(text: str) -> None:
    print(f"render: {text}", file=sys.stderr)


def find_office2pdf() -> str | None:
    runtimes = os.environ.get("NUSASHELL_RUNTIME_DIR")
    if runtimes:
        launcher = Path(runtimes, "bin", "office2pdf.exe" if os.name == "nt" else "office2pdf")
        if launcher.is_file():
            return str(launcher)
    return shutil.which("office2pdf")


def find_libreoffice() -> str | None:
    for name in ("soffice", "libreoffice"):
        if found := shutil.which(name):
            return found
    places = [Path("/Applications/LibreOffice.app/Contents/MacOS/soffice")]
    for variable in ("ProgramFiles", "ProgramFiles(x86)"):
        if base := os.environ.get(variable):
            places.append(Path(base, "LibreOffice", "program", "soffice.com"))
    return next((str(place) for place in places if place.is_file()), None)


def convert(source: Path, target: Path) -> str | None:
    """Writes target and returns the converter's name, or None when none worked."""
    suffix = source.suffix.lower()
    order = ["LibreOffice", "office2pdf"] if suffix == ".xlsx" else ["office2pdf", "LibreOffice"]
    if suffix not in NEW_FORMATS:
        order = ["LibreOffice"]
    for name in order:
        program = find_office2pdf() if name == "office2pdf" else find_libreoffice()
        if not program:
            continue
        # A plain name in a fresh folder: an owner's file name may read as an
        # option, and LibreOffice names its output after the input.
        with tempfile.TemporaryDirectory(prefix="render-", ignore_cleanup_errors=True) as folder:
            work = Path(folder)
            copy = work / f"input{suffix}"
            shutil.copyfile(source, copy)
            made = work / "input.pdf"
            if name == "office2pdf":
                command = [program, str(copy), "-o", str(made)]
            else:
                # Its own profile, because a LibreOffice window that is already
                # open would take the request and convert nothing.
                command = [program, f"-env:UserInstallation={(work / 'profile').as_uri()}", "--headless",
                           "--convert-to", "pdf", "--outdir", str(work), str(copy)]
            try:
                result = subprocess.run(command, stdin=subprocess.DEVNULL, capture_output=True, text=True,
                                        errors="replace", timeout=300)
            except (OSError, subprocess.TimeoutExpired) as error:
                note(f"{name} failed: {error}")
                continue
            if result.returncode == 0 and made.is_file():
                shutil.copyfile(made, target)
                return name
            note(f"{name} failed: {(result.stderr or result.stdout).strip()[-800:]}")
    return None


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("file", type=Path)
    parser.add_argument("outdir", type=Path)
    parser.add_argument("--dpi", type=int, default=80, help="80 to check a layout, 150 for small text, 300 for OCR")
    parser.add_argument("--pages", help="for example 1-3,7; every page when left out")
    args = parser.parse_args()
    if args.dpi < 1:
        parser.error("--dpi must be positive")

    try:
        import pypdfium2
    except ImportError:
        note("pypdfium2 is missing; run this with the python path the skill tool returned")
        return 2
    if not args.file.is_file():
        note(f"no such file: {args.file}")
        return 1

    pdf = args.file
    if pdf.suffix.lower() != ".pdf":
        args.outdir.mkdir(parents=True, exist_ok=True)
        pdf = args.outdir / f"{args.file.stem}.pdf"
        used = convert(args.file, pdf)
        if not used:
            note(f"nothing on this machine could convert {args.file.name}; the appearance is not checked")
            return 1
        print(pdf)
        note(f"converted with {used}")
        if used == "office2pdf" and args.file.suffix.lower() == ".xlsx":
            note("formulas without a stored value are blank here and charts are empty boxes; "
                 "that is this converter, not the file")

    try:
        document = pypdfium2.PdfDocument(pdf)
    except (OSError, pypdfium2.PdfiumError) as error:
        note(f"cannot open {pdf}: {error}")
        return 1
    total = len(document)
    numbers = range(1, total + 1)
    if args.pages:
        numbers = []
        for part in args.pages.split(","):
            first, _, last = part.partition("-")
            try:
                start, end = int(first), int(last or first)
            except ValueError:
                parser.error(f"--pages: {part!r} is not a page or a range")
            if not 1 <= start <= end <= total:
                parser.error(f"--pages: {part!r} is outside 1-{total}")
            numbers.extend(range(start, end + 1))

    args.outdir.mkdir(parents=True, exist_ok=True)
    width = len(str(total))
    for number in numbers:
        target = args.outdir / f"{pdf.stem}-{number:0{width}d}.png"
        document[number - 1].render(scale=args.dpi / 72).to_pil().save(target)
        print(target)
    return 0


if __name__ == "__main__":
    sys.exit(main())
