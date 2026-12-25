"""Prepare generate_image attachments and tool arguments."""

# Modified for NusaShell from OpenAI's hatch-pet skill (Apache-2.0).

from __future__ import annotations

import filecmp
import math
from hashlib import sha256
from pathlib import Path
from tempfile import TemporaryDirectory

from PIL import Image, ImageOps


def run_artifact(run: Path, name: str) -> Path:
    path = (run / name).resolve()
    if not path.is_relative_to(run.resolve()) or not path.is_file():
        raise ValueError(f"Missing approved run artifact: {name}")
    return path


def image_request(
    run: Path,
    prompt: str,
    images: list[dict],
    *,
    tool_args: dict,
    number_references: bool,
) -> dict:
    refs = [(run_artifact(run, entry["path"]), entry["role"]) for entry in images]
    # Image models commonly take at most five attachments. Keep guides and approved gaze
    # rows full-size and gather the character references into one identity sheet.
    if len(refs) > 5:
        identity_roles = {"pet reference", "approved identity", "canonical identity reference"}
        identity_paths = [p for p, role in refs if role in identity_roles]
        other = [(p, role) for p, role in refs if role not in identity_roles]
        if not identity_paths or len(other) >= 5:
            raise ValueError("Cannot fit the required visual references in one image request")
        columns = math.ceil(math.sqrt(len(identity_paths)))
        sheet = Image.new("RGBA", (512 * columns, 512 * math.ceil(len(identity_paths) / columns)))
        for index, path in enumerate(identity_paths):
            with Image.open(path) as original:
                tile = ImageOps.contain(
                    ImageOps.exif_transpose(original).convert("RGBA"), (512, 512)
                )
            sheet.paste(
                tile,
                (
                    index % columns * 512 + (512 - tile.width) // 2,
                    index // columns * 512 + (512 - tile.height) // 2,
                ),
            )
        name = "identity-" + sha256(sheet.tobytes()).hexdigest()[:16] + ".png"
        path = run / "references" / name
        with TemporaryDirectory(dir=path.parent) as tmp:
            staged = Path(tmp) / "identity.png"
            sheet.save(staged)
            if not path.exists() or not filecmp.cmp(staged, path, shallow=False):
                staged.replace(path)
        refs = [(path, "combined pet identity references"), *other]
    if number_references and refs:
        roles = "\n".join(f"{index}. {role}" for index, (_, role) in enumerate(refs, start=1))
        prompt += "\n\nReference images in attachment order:\n" + roles
    payload = {**tool_args, "prompt": prompt}
    if refs:
        payload["references"] = [str(path) for path, _ in refs]
    return payload
