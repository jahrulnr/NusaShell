"""Register the 16 poses of a V3 gaze grid against the approved standard atlas."""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path
from statistics import median

from PIL import Image

sys.path.insert(0, str(Path(__file__).resolve().parent))
import gaze_geometry as gaze
from animation_frames import save_png
from compose_atlas import clear_transparent_rgb
from extract_strip_frames import (
    component_bounds,
    component_frame_groups,
    component_group_image,
)
from sprite_layout import read_run_request
from validate_atlas import DEFAULT_MIN_USED_PIXELS, alpha_nonzero_count


def neighbor_directions(label: str, excluded: set[str]) -> list[str]:
    labels = gaze.LOOK_DIRECTION_LABELS
    index = labels.index(label)
    neighbors = []
    for step in (-1, 1):
        for distance in range(1, len(labels)):
            other = labels[(index + step * distance) % len(labels)]
            if other not in excluded:
                if other not in neighbors:
                    neighbors.append(other)
                break
    return neighbors


def extract_pose(tile: Image.Image) -> Image.Image:
    groups = component_frame_groups(tile, 1)
    if not groups:
        raise ValueError("no visible pose in the source cell")
    group = groups[0]
    left, top, right, bottom = component_bounds(group)
    if left == 0 or top == 0 or right == tile.width or bottom == tile.height:
        raise ValueError("pose reaches the source cell edge")
    pose = component_group_image(tile, group)
    if alpha_nonzero_count(pose) < DEFAULT_MIN_USED_PIXELS:
        raise ValueError("source pose is too sparse")
    return pose


def grid_poses(grid: Image.Image) -> tuple[dict[str, Image.Image], dict[str, str]]:
    poses = {}
    rejected = {}
    for index, label in enumerate(gaze.LOOK_DIRECTION_LABELS):
        row, col = divmod(index, 4)
        box = (
            col * grid.width // 4,
            row * grid.height // 4,
            (col + 1) * grid.width // 4,
            (row + 1) * grid.height // 4,
        )
        try:
            poses[label] = extract_pose(grid.crop(box))
        except ValueError as error:
            rejected[label] = str(error)
    return poses, rejected


def register_cell(pose: Image.Image, target: gaze.CellGeometry, scale: float) -> Image.Image:
    cell = gaze.normalize_cell_to_geometry(pose, target, scale)
    if gaze.cell_geometry(cell) is None or alpha_nonzero_count(cell) < DEFAULT_MIN_USED_PIXELS:
        raise ValueError("registered pose is empty or too sparse")
    if gaze.edge_alpha_count(cell, gaze.DEFAULT_EDGE_MARGIN) > gaze.DEFAULT_EDGE_PIXEL_THRESHOLD:
        raise ValueError("pose reaches the registered cell edge")
    return cell


def registered_poses(
    grid: Image.Image, neutral: Image.Image, repair_dir: Path
) -> tuple[dict[str, Image.Image], dict[str, str]]:
    originals, rejected = grid_poses(grid)
    target = gaze.cell_geometry(neutral)
    # Use the same first-eight-pose scale as the stock atlas. Freeze it to the
    # original grid, so selecting another single-pose repair never moves a sibling.
    scale_refs = [
        originals[label] for label in gaze.LOOK_DIRECTION_LABELS[:8] if label in originals
    ]
    scale_refs = scale_refs or list(originals.values())
    scale = gaze.normalization_scale(scale_refs, target) if scale_refs else 1.0
    repairs = {
        label: repair_dir / f"{label}.png"
        for label in gaze.LOOK_DIRECTION_LABELS
        if (repair_dir / f"{label}.png").is_file()
    }
    cells = {}
    for label, pose in originals.items():
        if label in repairs:
            continue
        try:
            cells[label] = register_cell(pose, target, scale)
        except ValueError as error:
            rejected[label] = str(error)

    # A replacement has its own canvas. Size it against grid poses that survived
    # registration and review, skipping whole runs of rejected neighbors.
    excluded = set(gaze.LOOK_DIRECTION_LABELS) - cells.keys()
    for label, repair in repairs.items():
        try:
            pose = extract_pose(gaze.load_source_image(repair))
            neighbors = neighbor_directions(label, excluded)
            heights = [gaze.cell_geometry(originals[n]).height for n in neighbors]
            height = median(heights) if heights else target.height / scale
            factor = height / gaze.cell_geometry(pose).height
            pose = pose.resize(
                (max(1, round(pose.width * factor)), max(1, round(pose.height * factor))),
                Image.Resampling.LANCZOS,
            )
            cells[label] = register_cell(pose, target, scale)
            rejected.pop(label, None)
        except (OSError, ValueError, SystemExit) as error:
            rejected[label] = str(error)
    return cells, rejected


def assemble(run: Path) -> dict[str, str]:
    read_run_request(run)
    base_atlas = run / "final/standard.png"
    output = run / "final/spritesheet-extended.png"
    raw = run / "originals/look-grid.png"
    repairs = run / "decoded/look-repairs"
    cells_dir = run / "qa/look-grid"
    report = run / "qa/look-grid-extraction.json"
    # A failed rerun must not leave a previously valid atlas or neighbor reference available.
    output.unlink(missing_ok=True)
    report.unlink(missing_ok=True)
    for label in gaze.LOOK_DIRECTION_LABELS:
        (cells_dir / f"{label}.png").unlink(missing_ok=True)
    atlas = gaze.load_base_rows(base_atlas)
    neutral = gaze.base_neutral_cell(atlas)
    cells, rejected = registered_poses(gaze.load_source_image(raw), neutral, repairs)
    for label, cell in cells.items():
        save_png(cell, cells_dir / f"{label}.png")
    report.parent.mkdir(parents=True, exist_ok=True)
    report.write_text(json.dumps({"rejected": rejected}, indent=2) + "\n", encoding="utf-8")
    if not rejected:
        gaze.paste_look_cells(atlas, [cells[label] for label in gaze.LOOK_DIRECTION_LABELS])
        gaze.paste_neutral_cell(atlas, neutral)
        save_png(clear_transparent_rgb(atlas), output)
    return rejected


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--run-dir", required=True, type=Path)
    args = parser.parse_args()
    rejected = assemble(args.run_dir)
    print(json.dumps({"rejected": rejected}, indent=2))
    return int(bool(rejected))


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, ValueError) as error:
        raise SystemExit(str(error)) from error
