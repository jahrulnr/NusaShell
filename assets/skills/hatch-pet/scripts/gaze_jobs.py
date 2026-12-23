"""Plan a clockwise gaze grid and independent replacements for its rejected cells."""

# Modified for NusaShell from OpenAI's hatch-pet skill (Apache-2.0).

from __future__ import annotations

import math
from pathlib import Path
from shutil import copyfile
from uuid import uuid4

from gaze_geometry import LOOK_DIRECTION_LABELS
from pet_generation_inputs import CANONICAL_BASE_PATH, LAYOUT_GUIDE_DIR, write_text
from PIL import Image, ImageDraw, ImageFont

GAZE_POSTURE = (
    "Start from the approved idle posture and keep the same scale and vertical position. "
    "Use the pet-specific gaze mechanics below to show the target direction."
)

DIRECTIONS = dict(
    zip(
        LOOK_DIRECTION_LABELS,
        (
            "straight up",
            "mostly up with a little screen-right",
            "up and screen-right",
            "mostly screen-right with a little up",
            "straight screen-right",
            "mostly screen-right with a little down",
            "down and screen-right",
            "mostly down with a little screen-right",
            "straight down",
            "mostly down with a little screen-left",
            "down and screen-left",
            "mostly screen-left with a little down",
            "straight screen-left",
            "mostly screen-left with a little up",
            "up and screen-left",
            "mostly up with a little screen-left",
        ),
        strict=True,
    )
)


def draw_guide(path: Path, labels: list[str]) -> None:
    single = len(labels) == 1
    size = 360 if single else 1024
    image = Image.new("RGB", (size, size), "white" if single else "#fafafa")
    draw = ImageDraw.Draw(image)
    try:
        font = ImageFont.truetype("Arial.ttf", 29)
    except OSError:
        font = ImageFont.load_default(size=29)
    for i, label in enumerate(labels):
        row, col = divmod(i, 4)
        left, top = col * 256, row * 256
        x, y = (180, 180) if single else (left + 128, top + 125)
        angle = math.radians(float(label))
        dx, dy = math.sin(angle), -math.cos(angle)
        tail, length, tip, head, wing, stroke = (
            (65, 82, 12, 30, 21, 16) if single else (33, 40, 7, 16, 11, 9)
        )
        ex, ey = x + length * dx, y + length * dy
        fill = "black" if single else "#264f69"
        draw.line(
            (x - tail * dx, y - tail * dy, ex, ey),
            fill=fill,
            width=stroke,
        )
        draw.polygon(
            [
                (ex + tip * dx, ey + tip * dy),
                (ex - head * dx + wing * dy, ey - head * dy - wing * dx),
                (ex - head * dx - wing * dy, ey - head * dy + wing * dx),
            ],
            fill=fill,
        )
        if not single:
            draw.rounded_rectangle(
                (left + 10, top + 10, left + 245, top + 245),
                radius=9,
                outline="#adadad",
                width=2,
            )
            draw.text(
                (x, top + 202),
                f"{float(label):g}°",
                fill="#303030",
                font=font,
                anchor="mm",
            )
    path.parent.mkdir(parents=True, exist_ok=True)
    image.save(path)


def gaze_job(run: Path, job_id: str, kind: str, prompt: str, guide: Path) -> dict:
    prompt_path = f"prompts/v3/{job_id}.md"
    write_text(run / prompt_path, prompt)
    return {
        "id": job_id,
        "kind": kind,
        "status": "pending",
        "prompt_file": prompt_path,
        "look_mechanics_file": "qa/look-mechanics.md",
        "input_images": [
            {
                "path": guide.relative_to(run).as_posix(),
                "role": "screen-relative gaze guide",
            },
            {"path": CANONICAL_BASE_PATH, "role": "canonical identity reference"},
            {
                "path": "qa/contact-sheet.png",
                "role": "approved standard-row identity, scale and baseline",
            },
        ],
        "output_path": f"originals/{job_id}.png",
        "tool_args": {"aspect_ratio": "1:1"},
    }


def grid_job(run: Path, request: dict, dependencies: list[str], approved_rows: list[str]) -> dict:
    labels = list(DIRECTIONS)
    guide = run / LAYOUT_GUIDE_DIR / "look-grid.png"
    draw_guide(guide, labels)
    request["layout_guides"].append(
        {
            "path": guide.relative_to(run).as_posix(),
            "width": 1024,
            "height": 1024,
            "directions": labels,
        }
    )
    pet = request["display_name"]
    rows = "\n".join(
        f"Row {i // 4 + 1}: "
        + "; ".join(f"{float(k):g}° {DIRECTIONS[k]}" for k in labels[i : i + 4])
        + "."
        for i in range(0, 16, 4)
    )
    prompt = f"""Create one square, four-column by four-row look-direction sprite sheet for the desktop pet {pet}. Synthesize all sixteen cells together as a single clockwise gaze sweep on a truly transparent background. Each equal cell contains one full-body view of {pet} with generous transparent gutters on every side. Keep the camera, lighting, palette and materials consistent.

Attachment 1 is the geometric guide. Its arrow directions and degree labels specify the direction of {pet}'s gaze in screen coordinates. Omit all lines, labels, arrows, text and backgrounds from the output. Attachment 2 is {pet}'s canonical identity. Attachment 3 shows {pet}'s approved standard animations. {GAZE_POSTURE}

Read each row from left to right, then continue on the next row:
{rows}

The two straight vertical poses have centered horizontal gaze. Opposite horizontal directions must be distinguishable at desktop pet size. Keep every pose fully visible and preserve the pet's distinctive markings. Omit copies, guide artifacts, cast shadows, borders and scenery."""
    return {
        **gaze_job(run, "look-grid", "look-grid", prompt, guide),
        "directions": labels,
        "depends_on": dependencies,
        "required_approved_rows": approved_rows,
        "required_artifact": "qa/contact-sheet.png",
    }


def repair_jobs(run: Path, request: dict, failed: dict[str, str]) -> list[dict]:
    from gaze_grid import neighbor_directions

    if not isinstance(failed, dict) or any(
        label not in DIRECTIONS or not isinstance(reason, str) or not reason.strip()
        for label, reason in failed.items()
    ):
        raise ValueError(
            "Provide failed headings as a JSON object mapping direction labels to observed defects"
        )
    if not failed:
        return []
    if not (run / "qa/look-grid-extraction.json").is_file():
        raise ValueError("Extract the gaze grid before requesting pose repairs")
    cells = run / "qa/look-grid"
    # A different heading may also have failed extraction. Only existing cells
    # can serve as approved references when repairing a subset of the grid.
    excluded = set(failed) | {
        label for label in DIRECTIONS if not (cells / f"{label}.png").is_file()
    }
    jobs = []
    for label, reason in failed.items():
        name = f"repair-look-{label}-{uuid4().hex[:12]}"
        ref_dir = run / "references" / name
        guide = ref_dir / "target.png"
        draw_guide(guide, [label])
        neighbors = neighbor_directions(label, excluded)
        context = ", ".join(f"{float(n):g}°" for n in neighbors)
        neighbor_note = (
            f"The remaining references are accepted neighboring gaze poses ({context}) in order for camera, "
            "scale, posture and markings. "
            if neighbors
            else ""
        )
        prompt = (
            f"Draw ONE isolated full-body static gaze pose of {request['display_name']} on a genuinely transparent background. "
            f"The single target is {float(label):g} degrees clockwise from screen-up: {DIRECTIONS[label]}. "
            "Use viewer-relative screen coordinates. The first reference arrow indicates the desired gaze. "
            "The second shows the canonical identity and the third shows the approved standard animations. "
            f"{neighbor_note}{GAZE_POSTURE} "
            "Keep the pet completely inside the canvas. Leave generous clear margins, with no arrows, text, labels, bars, scenery or shadow. "
            f"Show one pet only.\nObserved defect on the rejected target: {reason.strip()}"
        )
        job = gaze_job(run, name, "look-pose", prompt, guide)
        for neighbor in neighbors:
            source = cells / f"{neighbor}.png"
            if not source.resolve().is_relative_to(run.resolve()):
                raise ValueError(f"Expected registered gaze inside run directory: {source}")
            snapshot = ref_dir / source.name
            copyfile(source, snapshot)
            job["input_images"].append(
                {
                    "path": snapshot.relative_to(run).as_posix(),
                    "role": f"approved gaze at {neighbor}°",
                }
            )
        jobs.append({**job, "direction": label, "neighbor_directions": neighbors})
    return jobs
