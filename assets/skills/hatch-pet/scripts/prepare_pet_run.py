#!/usr/bin/env python3
"""Create a pet run folder, prompts, and image job manifest."""

# Modified for NusaShell from OpenAI's hatch-pet skill (Apache-2.0).

from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import sys
from datetime import datetime, timezone
from pathlib import Path
from tempfile import TemporaryDirectory

from PIL import Image

sys.path.insert(0, str(Path(__file__).resolve().parent))
from compose_atlas import CELL_HEIGHT, CELL_WIDTH, COLUMNS
from gaze_jobs import DIRECTIONS, grid_job
from pet_generation_inputs import write_text
from pet_jobs import VIEWS, WORKFLOW, make_animation_jobs
from sprite_layout import MIRRORS, V3_ROWS, read_run_request

ROW_PURPOSES = {
    **VIEWS,
    "idle": "calm resting, breathing, and blinking loop",
    "running-right": "rightward drag movement loop",
    "running-left": "leftward drag movement loop",
    "waving": "greeting or attention gesture",
    "jumping": "hover or playful jump",
    "failed": "blocked, failed, or cancelled reaction",
    "waiting": "waiting for approval, help, or user input",
    "running": "active task work or processing",
    "review": "ready or completed output review",
    "look-row-9": "clockwise look directions from up through down-right",
    "look-row-10": "clockwise look directions from down through up-left",
}

PET_SAFE_STYLE = (
    "Pet-safe sprite: compact full-body mascot, readable in a 192x208 cell, "
    "clear silhouette, simple face, stable palette/materials, and crisp edges "
    "for alpha-preserving sprite extraction."
)

STYLE_PRESETS = {
    "auto": (
        "Infer the most appropriate pet-safe style from the user request and "
        "reference images, then keep that exact style consistent across every row."
    ),
    "pixel": (
        "Pixel-art-adjacent digital mascot with a chunky silhouette, simple dark "
        "outline, limited palette, flat cel shading, and visible stepped edges."
    ),
    "plush": (
        "Soft plush toy mascot with rounded stitched forms, fuzzy fabric feel, "
        "simple sewn details, and readable toy-like proportions."
    ),
    "clay": (
        "Handmade clay or polymer-clay mascot with rounded sculpted forms, soft "
        "material texture, simple features, and clean readable edges."
    ),
    "sticker": (
        "Polished sticker mascot with bold clean shapes, crisp outline, flat "
        "colors, and minimal highlight detail."
    ),
    "flat-vector": (
        "Flat vector-style mascot with simple geometric forms, crisp color areas, "
        "clean outline, and minimal shading."
    ),
    "3d-toy": (
        "Stylized 3D toy mascot with smooth rounded forms, simple materials, "
        "clear silhouette, and no photoreal complexity."
    ),
    "painterly": (
        "Painterly mascot with simplified brush texture, readable forms, stable "
        "palette, and enough edge clarity for clean extraction."
    ),
    "brand-inspired": (
        "Brand-inspired mascot using approved public or user-provided brand cues "
        "such as colors, mascot themes, and vibe while avoiding readable text or "
        "logo copying unless explicitly approved."
    ),
}

NATIVE_ALPHA_BACKGROUND = "a transparent background with real alpha transparency"
NATIVE_ALPHA_BOUNDARY = (
    "Keep every pixel outside the pet at alpha 0; preserve all foreground colors "
    "and genuine translucent sprite edges without a painted backdrop. "
)

DEFAULT_PET_NAME = "Sprout"
BRAND_DISCOVERY_PATH = "references/brand-discovery.md"


def slugify(value: str) -> str:
    value = value.strip().lower()
    value = re.sub(r"[^a-z0-9]+", "-", value)
    value = re.sub(r"-{2,}", "-", value)
    return value.strip("-")


def display_from_slug(value: str) -> str:
    words = [word for word in re.split(r"[^a-zA-Z0-9]+", value.strip()) if word]
    return " ".join(word.capitalize() for word in words)


def concept_words(value: str) -> list[str]:
    stop_words = {
        "a",
        "an",
        "and",
        "app",
        "based",
        "nusashell",
        "compact",
        "digital",
        "for",
        "from",
        "in",
        "of",
        "on",
        "pet",
        "ready",
        "small",
        "the",
        "to",
        "with",
    }
    words = [
        word.lower()
        for word in re.findall(r"[a-zA-Z0-9]+", value)
        if word.lower() not in stop_words
    ]
    return words


def infer_name(args: argparse.Namespace, reference_paths: list[Path]) -> str:
    for raw_value in [args.display_name, args.pet_name]:
        value = raw_value.strip()
        if value:
            return value

    if args.pet_id.strip():
        display = display_from_slug(args.pet_id)
        if display:
            return display

    for raw_value in [args.pet_notes, args.description, args.brand_name]:
        words = concept_words(raw_value)
        if words:
            return words[0].capitalize()

    for path in reference_paths:
        display = display_from_slug(path.stem)
        if display:
            return display

    return DEFAULT_PET_NAME


def sentence(value: str) -> str:
    value = " ".join(value.strip().split())
    if not value:
        return value
    if value[-1] not in ".!?":
        value += "."
    return value


def infer_description(args: argparse.Namespace, reference_paths: list[Path]) -> str:
    if args.description.strip():
        return sentence(args.description)
    if args.pet_notes.strip():
        return sentence(f"A compact desktop pet: {args.pet_notes}")
    if args.brand_name.strip():
        return sentence(f"A compact desktop pet inspired by {args.brand_name}")
    if reference_paths:
        return "A compact desktop pet based on the provided reference image."
    return "A compact original desktop pet ready for animation."


def infer_pet_notes(args: argparse.Namespace, reference_paths: list[Path]) -> str:
    if args.pet_notes.strip():
        return args.pet_notes.strip()
    if args.description.strip():
        return args.description.strip().rstrip(".")
    if args.brand_name.strip():
        return f"a compact mascot inspired by {args.brand_name.strip()}"
    if reference_paths:
        return "the pet shown in the reference image(s)"
    return "a compact original desktop pet"


def default_output_dir(pet_id: str) -> Path:
    timestamp = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    return Path.cwd() / "output" / "hatch-pet" / f"{pet_id}-{timestamp}"


def image_metadata(path: Path) -> dict[str, object]:
    with Image.open(path) as image:
        return {
            "width": image.width,
            "height": image.height,
            "mode": image.mode,
            "format": image.format,
        }


def resolved_style_contract(style_preset: str, raw_style_notes: str) -> str:
    style_preset = style_preset.strip().lower()
    if style_preset not in STYLE_PRESETS:
        allowed = ", ".join(sorted(STYLE_PRESETS))
        raise SystemExit(f"invalid style preset: {style_preset}; expected one of: {allowed}")
    raw_style_notes = raw_style_notes.strip()
    preset_contract = STYLE_PRESETS[style_preset]
    if not raw_style_notes:
        return f"{PET_SAFE_STYLE} Style `{style_preset}`: {preset_contract}"
    return (
        f"{PET_SAFE_STYLE} Style `{style_preset}`: {preset_contract} "
        f"User style notes: {raw_style_notes}."
    )


def compact(value: str) -> str:
    return " ".join(value.strip().split())


def brand_inspiration_line(args: argparse.Namespace) -> str:
    brand_name = compact(args.brand_name)
    brand_brief = compact(args.brand_brief)
    if not brand_name and not brand_brief:
        return ""

    prefix = f"{brand_name}: " if brand_name else ""
    if brand_brief:
        return (
            f"{prefix}{brand_brief} Use only broad mascot-safe cues; do not copy "
            "readable logos, marks, UI screenshots, or text."
        )
    return (
        f"{prefix}Use only broad mascot-safe brand cues. Do not copy readable "
        "logos, marks, UI screenshots, or text."
    )


def base_pet_prompt(args: argparse.Namespace) -> str:
    pet_notes = args.pet_notes or "the pet shown in the reference image(s)"
    style_contract = resolved_style_contract(args.style_preset, args.style_notes)
    brand_line = brand_inspiration_line(args)
    brand_block = f"\nBrand inspiration: {brand_line}\n" if brand_line else "\n"
    return f"""Create one clean full-body reference sprite for the desktop pet {args.display_name}.

Pet identity: {pet_notes}.
Style: {style_contract}
{brand_block}
Place a single centered pose on {NATIVE_ALPHA_BACKGROUND}. Keep the full pet visible, compact, readable at 192x208, and easy to animate. Preserve approved reference identity cues. No scenery, text, borders, checkerboard transparency, shadows, glows, detached effects, or extra props. {NATIVE_ALPHA_BOUNDARY}"""


def make_base_job(reference_inputs: list[dict[str, str]]) -> dict[str, object]:
    return {
        "id": "base",
        "kind": "base-pet",
        "status": "pending",
        "prompt_file": "prompts/base-pet.md",
        "input_images": reference_inputs,
        "output_path": "decoded/base.png",
        "depends_on": [],
        "tool_args": {"aspect_ratio": "1:1"},
        "requires_grounded_generation": bool(reference_inputs),
        "allow_prompt_only_generation": not reference_inputs,
    }


def make_jobs(run_dir: Path, request: dict, references: list[dict[str, str]]) -> dict:
    animations = make_animation_jobs(run_dir, request, references)
    approved_rows = [row["state"] for row in request["rows"] if "directions" not in row]
    gaze = grid_job(run_dir, request, [job["id"] for job in animations], approved_rows)
    return {
        "jobs": [make_base_job(references), *animations, gaze],
        "sprite_version_number": 3,
        "mirrored_pairs": MIRRORS,
        "workflow": WORKFLOW,
    }


def prepare_files(
    args: argparse.Namespace,
    run_dir: Path,
    destination: Path,
    references: list[Path],
    brand_brief: Path | None,
) -> None:
    ref_dir = run_dir / "references"
    prompt_dir = run_dir / "prompts"
    for directory in [ref_dir, prompt_dir, run_dir / "decoded", run_dir / "qa"]:
        directory.mkdir(parents=True, exist_ok=True)

    copied_refs = []
    reference_inputs = []
    for index, source in enumerate(references, start=1):
        if not source.is_file():
            raise SystemExit(f"reference not found: {source}")
        suffix = source.suffix.lower() or ".png"
        copied = ref_dir / f"reference-{index:02d}{suffix}"
        shutil.copy2(source, copied)
        asset = copied.relative_to(run_dir)
        published = str(destination / asset)
        copied_refs.append(
            {
                **image_metadata(copied),
                "source_path": str(source),
                "path": published,
                "copied_path": published,
            }
        )
        reference_inputs.append({"path": asset.as_posix(), "role": "pet reference"})

    brand_discovery_path = ""
    if brand_brief is not None:
        if not brand_brief.is_file():
            raise SystemExit(f"brand discovery file not found: {brand_brief}")
        copied_discovery = run_dir / BRAND_DISCOVERY_PATH
        shutil.copy2(brand_brief, copied_discovery)
        brand_discovery_path = BRAND_DISCOVERY_PATH

    headings = list(DIRECTIONS)
    gaze_rows = {"look-row-9": headings[:8], "look-row-10": headings[8:]}
    request = {
        "pet_id": args.pet_id,
        "display_name": args.display_name,
        "description": args.description,
        "created_at": datetime.now(timezone.utc).isoformat(),
        "sprite_version_number": 3,
        "gaze_layout": "4x4",
        "atlas": {
            "columns": COLUMNS,
            "rows": len(V3_ROWS),
            "cell_width": CELL_WIDTH,
            "cell_height": CELL_HEIGHT,
            "width": COLUMNS * CELL_WIDTH,
            "height": len(V3_ROWS) * CELL_HEIGHT,
        },
        "rows": [
            {
                "state": state,
                "row": row,
                "frames": count,
                "purpose": ROW_PURPOSES[state],
                **({"directions": gaze_rows[state]} if state in gaze_rows else {}),
            }
            for row, (state, count) in enumerate(V3_ROWS)
        ],
        "layout_guides": [],
        "references": copied_refs,
        "background_mode": "native_alpha",
        "pet_notes": args.pet_notes,
        "style_preset": args.style_preset,
        "style_notes": args.style_notes,
        "style_contract": args.style_contract,
        "brand_name": args.brand_name,
        "brand_brief": args.brand_brief,
        "brand_sources": args.brand_source,
        "pet_safe_style": PET_SAFE_STYLE,
    }
    if brand_discovery_path:
        request["brand_discovery_path"] = brand_discovery_path
    write_text(prompt_dir / "base-pet.md", base_pet_prompt(args))
    jobs = {
        "schema_version": 1,
        "created_at": datetime.now(timezone.utc).isoformat(),
        "run_dir": str(destination),
        "background_mode": "native_alpha",
        **make_jobs(run_dir, request, reference_inputs),
    }
    (run_dir / "pet_request.json").write_text(
        json.dumps(request, indent=2) + "\n", encoding="utf-8"
    )
    (run_dir / "image-jobs.json").write_text(json.dumps(jobs, indent=2) + "\n", encoding="utf-8")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--pet-name",
        default="",
        help="User-facing pet name. Ask the user for this when practical; otherwise choose a short appropriate name.",
    )
    parser.add_argument(
        "--pet-id",
        default="",
        help="Stable pet folder/id slug. Defaults to the slugified pet name.",
    )
    parser.add_argument(
        "--display-name",
        default="",
        help="Display label. Defaults to the pet name.",
    )
    parser.add_argument("--description", default="")
    parser.add_argument("--reference", action="append", default=[])
    parser.add_argument("--output-dir", default="")
    parser.add_argument("--pet-notes", default="")
    parser.add_argument(
        "--brand-name",
        default="",
        help="Brand, company, or product name used for broad mascot inspiration.",
    )
    parser.add_argument(
        "--brand-brief",
        default="",
        help="Compact researched brand cue sentence for the base pet only.",
    )
    parser.add_argument(
        "--brand-source",
        action="append",
        default=[],
        help="Source URL used to produce the brand brief. May be passed multiple times.",
    )
    parser.add_argument(
        "--brand-discovery-file",
        default="",
        help="Optional markdown discovery brief to copy into the run for review.",
    )
    parser.add_argument(
        "--style-preset",
        default="auto",
        choices=sorted(STYLE_PRESETS),
        help="Pet-safe style preset to use across the base and all animation rows.",
    )
    parser.add_argument("--style-notes", default="")
    args = parser.parse_args()

    raw_reference_paths = [Path(raw_path).expanduser().resolve() for raw_path in args.reference]
    raw_brand_discovery_path = (
        Path(args.brand_discovery_file).expanduser().resolve()
        if args.brand_discovery_file.strip()
        else None
    )

    args.display_name = infer_name(args, raw_reference_paths)
    args.pet_name = (args.pet_name or args.display_name).strip()
    args.description = infer_description(args, raw_reference_paths)
    args.pet_notes = infer_pet_notes(args, raw_reference_paths)
    args.pet_id = slugify(args.pet_id or args.pet_name or args.display_name)
    args.style_preset = args.style_preset.strip().lower()
    args.style_contract = resolved_style_contract(args.style_preset, args.style_notes)
    args.brand_name = compact(args.brand_name)
    args.brand_brief = compact(args.brand_brief)
    args.brand_source = [compact(source) for source in args.brand_source if compact(source)]
    if not args.pet_id:
        raise SystemExit("pet id must contain at least one letter or digit")

    run_dir = (
        Path(args.output_dir).expanduser().resolve()
        if args.output_dir
        else default_output_dir(args.pet_id).resolve()
    )
    if run_dir.is_dir() and any(run_dir.iterdir()):
        try:
            read_run_request(run_dir)
        except (OSError, ValueError) as error:
            raise SystemExit(
                f"Choose a new run directory. Cannot reuse {run_dir}: {error}"
            ) from error
        manifest = run_dir / "image-jobs.json"
        if manifest.is_file():
            raise SystemExit(
                f"Resume the saved hatch with {manifest}, or choose a new run directory."
            )
        raise SystemExit(
            f"Incomplete hatch in {run_dir}. Keep its artwork and choose a new run directory."
        )

    # Publish the entire fresh plan together. Failed input validation leaves the
    # chosen destination reusable, and a concurrent hatch cannot replace a populated one.
    run_dir.parent.mkdir(parents=True, exist_ok=True)
    with TemporaryDirectory(dir=run_dir.parent) as tmp:
        staged = Path(tmp) / "run"
        prepare_files(args, staged, run_dir, raw_reference_paths, raw_brand_discovery_path)
        if run_dir.is_dir():
            staged.chmod(run_dir.stat().st_mode)
            if os.name == "nt":
                run_dir.rmdir()  # Windows requires an absent destination for a directory rename.
        staged.rename(run_dir)

    print(
        json.dumps(
            {
                "ok": True,
                "run_dir": str(run_dir),
                "request": str(run_dir / "pet_request.json"),
                "jobs": str(run_dir / "image-jobs.json"),
                "ready_jobs": ["base"],
                "workflow": WORKFLOW,
            },
            indent=2,
        )
    )


if __name__ == "__main__":
    try:
        main()
    except OSError as error:
        raise SystemExit(str(error)) from error
