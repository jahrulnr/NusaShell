"""Extract batched V3 animation strips and assemble an eight-direction sprite sheet."""

from __future__ import annotations

import argparse
import hashlib
import json
import sys
from pathlib import Path

from PIL import Image

sys.path.insert(0, str(Path(__file__).resolve().parent))
import compose_atlas
import gaze_geometry as gaze
from animation_frames import (
    align_animation_strips,
    atlas_rows,
    compose_strips,
    extract_panel_rows,
    save_png,
)
from extract_strip_frames import (
    load_native_alpha_image,
    mirror_strip_preserving_frame_order,
)
from make_contact_sheet import pet_contact_sheet
from sprite_layout import MIRRORS, V3_ROWS, read_run_request

W, H = compose_atlas.CELL_WIDTH, compose_atlas.CELL_HEIGHT
GAZE_ROWS = {"look-row-9", "look-row-10"}
MOVEMENT_STATES = {"up", "down", *MIRRORS, *MIRRORS.values()}


def mirror_review(root: Path, *, allow_pending: bool = False) -> dict:
    path = root / "qa/mirror-review.json"
    if not path.is_file():
        if allow_pending:
            return {"decisions": {}, "decision_ids": {}}
        raise ValueError("review all three run pairs and record their mirror decisions first")
    record = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(record, dict) or not all(
        isinstance(record.get(key), dict) for key in ("decisions", "source_sha256", "decision_ids")
    ):
        raise ValueError(f"incomplete mirror review in {path}")
    if (
        set(record["decisions"]) != MIRRORS.keys()
        or set(record["decisions"].values()) - {"mirror", "generate"}
        or set(record["decision_ids"]) != MIRRORS.keys()
        or any(not isinstance(i, str) or not i for i in record["decision_ids"].values())
    ):
        raise ValueError(f"incomplete mirror review in {path}")
    for state, source in MIRRORS.items():
        packed = root / "frames" / f"{source}.png"
        if (
            packed.is_file()
            and record["source_sha256"].get(source)
            == hashlib.sha256(packed.read_bytes()).hexdigest()
        ):
            continue
        if not allow_pending:
            raise ValueError(f"{source} changed after review; inspect the run pairs again")
        del record["decisions"][state]
        del record["decision_ids"][state]
    return record


def extract_batch(
    image: Path | None, states: list[str] | None, root: Path, job: dict | None = None
) -> dict[str, dict[str, str]]:
    if job is not None:
        if states is not None and states != job.get("states"):
            raise ValueError("the requested states must match the animation job in order")
        states = job.get("states")
        output = job.get("output_path")
        if not isinstance(output, str) or not output:
            raise ValueError("the animation job must name its saved original in output_path")
        original = root / output
        if image is not None and original.resolve() != image.resolve():
            raise ValueError("extract the exact saved original named by the animation job")
        image = original
    if image is None:
        raise ValueError("provide the animation job file or its image and states")
    counts = dict(V3_ROWS)
    if (
        not isinstance(states, list)
        or not 1 <= len(states) <= 4
        or not all(isinstance(state, str) for state in states)
        or len(set(states)) != len(states)
        or set(states) - (counts.keys() - GAZE_ROWS)
    ):
        raise ValueError("provide one to four distinct V3 animation states in top-to-bottom order")
    generated_lefts = MIRRORS.keys() & set(states)
    if generated_lefts:
        review = mirror_review(root)
        if job is None or any(
            review["decisions"][state] != "generate"
            or job.get("decision_ids", {}).get(state) != review["decision_ids"][state]
            for state in generated_lefts
        ):
            raise ValueError(
                "use the current left-generation job file and its exact saved original"
            )
    extracted, rejected = extract_panel_rows(image, {state: counts[state] for state in states})
    (root / "qa" / "contact-sheet.png").unlink(missing_ok=True)
    accepted = {}
    for state in states:
        frame_path = root / "frames" / f"{state}.png"
        decision_file = frame_path.with_suffix(".decision-id")
        if state in rejected:
            # A rejected repair cannot leave previously extracted art ready for composition.
            frame_path.unlink(missing_ok=True)
            decision_file.unlink(missing_ok=True)
            continue
        strip, packed = extracted[state]
        if state in generated_lefts:
            decision_file.unlink(missing_ok=True)
        save_png(strip, root / "decoded" / f"{state}.png")
        save_png(packed, frame_path)
        if state in generated_lefts:
            decision_file.write_text(review["decision_ids"][state] + "\n", encoding="utf-8")
        accepted[state] = str(frame_path)
    return {"accepted": accepted, "rejected": rejected}


def register_animation_strips(strips: dict[str, Image.Image]) -> dict[str, Image.Image]:
    return align_animation_strips(
        strips,
        movement_states=MOVEMENT_STATES,
        idle_state="idle",
        landing_state="jumping",
        landing_frame=-1,
    )


def animation_strips(
    root: Path, decisions: dict[str, str], *, allow_pending: bool = False
) -> dict[str, Image.Image]:
    """Resolve the same registered strips for review and assembly, including reflected gaits."""
    decision_ids = {}
    if decisions or not allow_pending:
        review = mirror_review(root, allow_pending=allow_pending)
        if decisions != review["decisions"]:
            raise ValueError("mirror choices differ from the last reviewed run pairs")
        decision_ids = review["decision_ids"]

    strips = {}
    for state, count in V3_ROWS:
        if state in GAZE_ROWS or (state in MIRRORS and decisions.get(state, "mirror") == "mirror"):
            continue
        path = root / "frames" / f"{state}.png"
        if state in MIRRORS:
            decision_file = path.with_suffix(".decision-id")
            if (
                not decision_file.exists()
                or decision_file.read_text().strip() != decision_ids[state]
            ):
                if allow_pending:
                    continue
                raise ValueError(
                    f"generate {state} for the current reviewed source before composition"
                )
        if allow_pending and not path.is_file():
            continue
        with Image.open(path) as opened:
            packed = load_native_alpha_image(opened, path)
        if packed.size != (count * W, H):
            raise ValueError(f"{path} must contain exactly {count} registered {W}x{H} frames")
        strips[state] = packed

    strips = register_animation_strips(strips)
    for left, right in MIRRORS.items():
        if decisions.get(left, "mirror") == "mirror" and right in strips:
            strips[left] = mirror_strip_preserving_frame_order(
                strips[right], strips[right].width // W
            )
    return strips


def compose(root: Path, decisions: dict[str, str], gaze_atlas: Path | None) -> Image.Image:
    strips = animation_strips(root, decisions)
    rows = V3_ROWS if gaze_atlas is not None else V3_ROWS[: gaze.STANDARD_ROWS]
    order = [None if state in GAZE_ROWS else state for state, _ in rows]
    atlas = compose_strips(strips, order, columns=compose_atlas.COLUMNS)
    if gaze_atlas is not None:
        with Image.open(gaze_atlas) as opened:
            registered = load_native_alpha_image(opened, gaze_atlas)
        if registered.size != (gaze.ATLAS_WIDTH, gaze.EXTENDED_ATLAS_HEIGHT):
            raise ValueError("expected an 11-row registered gaze atlas")
        # A repaired idle/animation must go back through the gaze registration stage.
        # Row 0, column 6 is the dedicated neutral look cell inserted by that stage.
        standard = registered.crop((0, 0, atlas.width, gaze.STANDARD_ROWS * H))
        neutral = gaze.atlas_cell(registered, 0, 6)
        gaze.paste_neutral_cell(atlas, neutral)
        if standard.tobytes() != atlas.crop((0, 0, atlas.width, standard.height)).tobytes():
            raise ValueError(
                "registered gaze belongs to different standard frames; rebuild the gaze atlas"
            )
        atlas.paste(
            registered.crop((0, standard.height, atlas.width, registered.height)),
            (0, standard.height),
        )
    return atlas


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    extract = commands.add_parser("extract")
    extract.add_argument("--image", type=Path)
    extract.add_argument("--states", nargs="+")
    extract.add_argument(
        "--job-file",
        type=Path,
        help="Use the job's original and ordered states. Required for original left-facing art.",
    )
    extract.add_argument("--run-dir", type=Path, required=True)
    extract.add_argument("--json-out", type=Path)
    build = commands.add_parser("compose")
    build.add_argument("--run-dir", type=Path, required=True)
    build.add_argument("--mirror-decisions", type=Path, required=True)
    phase = build.add_mutually_exclusive_group(required=True)
    phase.add_argument("--standard-only", action="store_true")
    phase.add_argument("--gaze-atlas", type=Path)
    build.add_argument("--output", type=Path, required=True)
    build.add_argument("--webp-output", type=Path)
    args = parser.parse_args()
    read_run_request(args.run_dir)
    if args.command == "extract":
        job = json.loads(args.job_file.read_text()) if args.job_file else None
        result = extract_batch(args.image, args.states, args.run_dir, job)
        report = json.dumps(result, indent=2) + "\n"
        if args.json_out:
            args.json_out.parent.mkdir(parents=True, exist_ok=True)
            args.json_out.write_text(report, encoding="utf-8")
        print(report, end="")
        return int(bool(result["rejected"]))
    contact = args.run_dir / "qa" / "contact-sheet.png"
    if args.standard_only:
        contact.unlink(missing_ok=True)
    atlas = compose(args.run_dir, json.loads(args.mirror_decisions.read_text()), args.gaze_atlas)
    compose_atlas.save_outputs(atlas, args.output, args.webp_output)
    if args.standard_only:
        rows = V3_ROWS[: gaze.STANDARD_ROWS]
        save_png(pet_contact_sheet(atlas_rows(atlas, rows), rows), contact)
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, ValueError) as error:
        raise SystemExit(str(error)) from error
