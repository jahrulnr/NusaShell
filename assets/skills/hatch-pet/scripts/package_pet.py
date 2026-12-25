"""Validate a reviewed V3 pet and install it in NusaShell Desktop's pet library."""

# Modified for NusaShell from OpenAI's hatch-pet skill (Apache-2.0).

from __future__ import annotations

import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from sprite_layout import read_run_request


def desktop_data() -> Path:
    """NusaShell Desktop's data folder, where Electron puts it on each system."""
    if override := os.environ.get("NUSASHELL_ELECTRON_USER_DATA"):
        return Path(override)
    if sys.platform == "win32":
        config = Path(os.environ.get("APPDATA") or Path.home() / "AppData" / "Roaming")
    elif sys.platform == "darwin":
        config = Path.home() / "Library" / "Application Support"
    else:
        config = Path(os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config")
    return config / "nusashell-desktop"


def default_destination(run: Path) -> Path:
    """The pet's folder in the library NusaShell Desktop lists in Settings."""
    return desktop_data() / "pets" / read_run_request(run)["pet_id"]


def is_lossless_webp(path: Path) -> bool:
    with path.open("rb") as image:
        header = image.read(12)
        if header[:4] != b"RIFF" or header[8:] != b"WEBP":
            return False
        while len(chunk := image.read(8)) == 8:
            if chunk[:4] == b"VP8L":
                return True
            if chunk[:4] in {b"VP8 ", b"ANIM", b"ANMF"}:
                return False
            length = int.from_bytes(chunk[4:], "little")
            image.seek(length + length % 2, 1)
    return False


def package(run: Path, atlas: Path, destination: Path) -> None:
    request = read_run_request(run)
    manifest = {
        "id": request["pet_id"],
        "displayName": request["display_name"],
        "description": request["description"],
        "spriteVersionNumber": 3,
        "spritesheetPath": "spritesheet.webp",
    }
    if any(
        not isinstance(manifest[key], str) or not manifest[key].strip()
        for key in ("id", "displayName")
    ):
        raise ValueError("Pet ID and display name are required")
    if manifest["description"] is not None and not isinstance(manifest["description"], str):
        raise ValueError("Pet description must be text")
    destination.parent.mkdir(parents=True, exist_ok=True)
    if destination.exists():
        raise FileExistsError(f"Choose a new pet folder; {destination} already exists")
    with tempfile.TemporaryDirectory(dir=destination.parent) as tmp:
        folder = Path(tmp)
        copied = folder / "spritesheet.webp"
        shutil.copyfile(atlas, copied)
        if not is_lossless_webp(copied):
            raise ValueError("The packaged sprite sheet must be a static, lossless WebP")
        checked = subprocess.run(
            [
                sys.executable,
                str(Path(__file__).with_name("validate_atlas.py")),
                str(copied),
                "--require-v3",
            ],
            stdout=subprocess.PIPE,
            text=True,
            check=False,
        )
        if checked.returncode:
            raise ValueError("Invalid V3 atlas: " + "; ".join(json.loads(checked.stdout)["errors"]))
        staged_manifest = folder / "manifest.ready"
        staged_manifest.write_text(
            json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
        )
        # Reserve the folder exclusively. Only publication of pet.json makes it visible to the loader.
        destination.mkdir()
        try:
            copied.rename(destination / "spritesheet.webp")
            staged_manifest.rename(destination / "pet.json")
        except OSError:
            (destination / "spritesheet.webp").unlink(missing_ok=True)
            destination.rmdir()
            raise


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--run-dir", type=Path, required=True)
    parser.add_argument("--atlas", type=Path, required=True)
    parser.add_argument(
        "--destination",
        type=Path,
        help="A fresh pet folder; defaults to the pet's id in NusaShell Desktop's library",
    )
    args = parser.parse_args()
    try:
        destination = args.destination or default_destination(args.run_dir)
        package(args.run_dir, args.atlas, destination)
    except (OSError, ValueError) as error:
        parser.exit(1, f"{error}\n")
    print(destination)


if __name__ == "__main__":
    main()
