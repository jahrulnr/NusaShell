"""Review available V3 loops and the exact packaged artwork at desktop pet size."""

# Modified for NusaShell from OpenAI's hatch-pet skill (Apache-2.0).

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

from PIL import Image

sys.path.insert(0, str(Path(__file__).resolve().parent))
from animation_frames import atlas_rows, frames_by_state
from compose_atlas import CELL_HEIGHT, CELL_WIDTH
from make_contact_sheet import at_pet_size, pet_contact_sheet
from pet_frames import GAZE_ROWS, animation_strips, mirror_review
from sprite_layout import MIRRORS, V3_ROWS, read_run_request

# The timing NusaShell Desktop plays (desktop/electron/src/pets/library.cjs).
# It does not play jumping, waiting, or review yet; those keep the source timing.
ACTION_DURATIONS = {
    "idle": [560, 280, 280, 640],
    "waving": [280, 280, 280, 560],
    "jumping": [175, 175, 175, 315],
    "failed": [280, 280, 280, 480],
    "waiting": [225, 225, 225, 335],
    "running": [300, 300, 300, 440],
    "review": [225, 225, 225, 355],
}
RUN_DURATIONS = [240, 240, 240, 320]


def save_preview(frames: list[Image.Image], durations: list[int], output: Path) -> None:
    output.parent.mkdir(parents=True, exist_ok=True)
    frames[0].save(
        output,
        save_all=True,
        append_images=frames[1:],
        duration=durations,
        loop=0,
        disposal=2,
        optimize=False,
    )


def write_previews(run: Path, decisions: dict[str, str], atlas_path: Path | None) -> Path:
    out = run / "qa" / "v3-previews"
    out.mkdir(parents=True, exist_ok=True)
    if atlas_path:
        with Image.open(atlas_path) as atlas:
            if atlas.size != (8 * CELL_WIDTH, len(V3_ROWS) * CELL_HEIGHT):
                raise ValueError("Final preview requires a complete V3 atlas")
            rows = atlas_rows(atlas.convert("RGBA"), V3_ROWS)
    else:
        if not decisions:
            decisions = mirror_review(run, allow_pending=True)["decisions"]
        rows = frames_by_state(animation_strips(run, decisions, allow_pending=True))

    index = [
        "<!doctype html><meta charset=utf-8><title>V3 pet review</title>",
        (
            "<style>body{font:15px system-ui;max-width:1050px;margin:auto;padding:16px}"
            "section{display:flex;gap:12px;flex-wrap:wrap}figure{margin:0 0 16px}"
            "figcaption{margin-top:4px}</style>"
        ),
        "<h1>Packaged pet</h1>" if atlas_path else "<h1>Extracted strips</h1>",
        "<section>",
    ]
    for state, _ in V3_ROWS:
        if state in GAZE_ROWS:
            continue
        if state not in rows:
            index.append(f"<figure><figcaption>{state} (waiting for strip)</figcaption></figure>")
            continue
        frames = [at_pet_size(f) for f in rows[state]]
        durations = ACTION_DURATIONS.get(state, RUN_DURATIONS)
        save_preview(frames, durations, out / f"{state}.gif")
        label = state
        if state in MIRRORS:
            if state in decisions:
                label += " (mirrored)" if decisions[state] == "mirror" else " (generated)"
            elif not atlas_path:
                label += " (mirror candidate)"
        index.append(f'<figure><img src="{state}.gif"><figcaption>{label}</figcaption></figure>')
    if "idle" in rows and "jumping" in rows:
        idle = rows["idle"][0]
        transition = [idle, *rows["jumping"], idle]
        save_preview(
            [at_pet_size(f) for f in transition],
            [500, *ACTION_DURATIONS["jumping"], 500],
            out / "landing.gif",
        )
        index.append(
            '<figure><img src="landing.gif"><figcaption>Idle → jump → idle</figcaption></figure>'
        )
    index.append("</section>")
    if atlas_path:
        pet_contact_sheet(rows, V3_ROWS[9:11]).save(out / "gaze.png")
        index.append(
            '<h2>Gaze headings</h2><img src="gaze.png" alt="All sixteen clockwise headings">'
        )
    path = out / "index.html"
    path.write_text("\n".join(index), encoding="utf-8")
    return path


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--run-dir", type=Path, required=True)
    parser.add_argument("--mirror-decisions", type=Path)
    parser.add_argument("--atlas", type=Path, help="Review the exact packaged V3 PNG or WebP.")
    args = parser.parse_args()
    read_run_request(args.run_dir)
    decisions = json.loads(args.mirror_decisions.read_text()) if args.mirror_decisions else {}
    if args.mirror_decisions and (
        set(decisions) != set(MIRRORS)
        or any(value not in {"generate", "mirror"} for value in decisions.values())
    ):
        parser.error(
            "--mirror-decisions must specify mirror or generate for all three left headings"
        )
    print(write_previews(args.run_dir, decisions, args.atlas))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError) as error:
        raise SystemExit(str(error)) from error
