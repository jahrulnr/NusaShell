"""Extract, align and arrange animation strips for a supplied pet layout."""

from __future__ import annotations

import tempfile
from itertools import pairwise
from math import sqrt
from pathlib import Path
from statistics import median

from compose_atlas import CELL_HEIGHT as H
from compose_atlas import CELL_WIDTH as W
from compose_atlas import clear_transparent_rgb
from extract_strip_frames import (
    component_bounds,
    component_frame_groups,
    extract_stable_slot_frames,
    foreground_mask,
    load_native_alpha_image,
)
from gaze_geometry import atlas_cell
from PIL import Image


def grouped_bands(image: Image.Image, count: int) -> list[Image.Image | None]:
    """Separate rows at a scan line with no visible foreground near their boundary."""
    _, occupied = foreground_mask(image).getprojection()
    boundaries: list[int | None] = [0]
    for index in range(1, count):
        target = image.height * index / count
        radius = image.height / (3 * count)
        blank = (
            y
            for y in range(
                max(1, round(target - radius)),
                min(image.height, round(target + radius) + 1),
            )
            if not occupied[y]
        )
        boundaries.append(min(blank, key=lambda y: abs(y - target), default=None))
    boundaries.append(image.height)
    return [
        None
        if top is None or bottom is None
        else image.crop((0, top, image.width, min(bottom + 1, image.height)))
        for top, bottom in pairwise(boundaries)
    ]


def fit_strip(strip: Image.Image, count: int) -> Image.Image:
    """Validate a generated row and pack its stable-slot frames before registration."""
    groups = component_frame_groups(strip, count)
    if groups is None:
        if not foreground_mask(strip).getbbox():
            raise ValueError("empty source strip")
        raise ValueError(f"need {count} complete separated poses")

    bounds = [component_bounds(group) for group in groups]
    if any(
        x0 == 0 or y0 == 0 or x1 == strip.width or y1 == strip.height for x0, y0, x1, y1 in bounds
    ):
        raise ValueError("source foreground reaches a strip edge")
    # A detached effect can be promoted to a frame when a body is missing.
    areas = [sum(component["area"] for component in group) for group in groups]
    if min(areas) < max(areas) * 0.20:
        raise ValueError(f"need {count} complete poses; one has too little foreground")
    if any(a[2] > b[0] for a, b in pairwise(bounds)):
        # Overlapping columns need one substantial, disconnected silhouette per frame.
        if any(len(group) != 1 for group in groups) or min(areas) < 120:
            raise ValueError(f"cannot isolate {count} complete poses in overlapping columns")
    else:
        # A gap within one pose's retained components can mean an extra body was
        # assigned to its neighbor. Discarded gutter specks never enter the frames.
        for index, group in enumerate(groups):
            right = bounds[index][0]
            for left, _, end, _ in sorted(component["bbox"] for component in group):
                if left > right:
                    raise ValueError(f"extra separated foreground at pose {index + 1}")
                right = max(right, end)

    packed = Image.new("RGBA", (count * W, H))
    for index, frame in enumerate(extract_stable_slot_frames(strip, count, groups=groups)):
        if foreground_mask(frame).histogram()[255] < 400:
            raise ValueError(f"extracted pose {index + 1} is too sparse")
        packed.paste(frame, (W * index, 0))
    return packed


def extract_panel_rows(
    image: Path, frame_counts: dict[str, int]
) -> tuple[dict[str, tuple[Image.Image, Image.Image]], dict[str, str]]:
    """Recover each source row and its packed frames; report failures per row."""
    try:
        with Image.open(image) as opened:
            bands = grouped_bands(load_native_alpha_image(opened, image), len(frame_counts))
    except SystemExit as error:
        # Native alpha is a property of the entire generated canvas.
        return {}, dict.fromkeys(frame_counts, str(error))

    extracted, rejected = {}, {}
    for (state, count), strip in zip(frame_counts.items(), bands, strict=True):
        if strip is None:
            rejected[state] = "no transparent separator between adjacent strips"
            continue
        try:
            extracted[state] = (strip, fit_strip(strip, count))
        except ValueError as error:
            rejected[state] = str(error)
    return extracted, rejected


def save_png(image: Image.Image, path: Path) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=path.parent) as tmp:
        staging = Path(tmp) / "image.png"
        image.save(staging)
        staging.replace(path)


def frames_by_state(strips: dict[str, Image.Image]) -> dict[str, list[Image.Image]]:
    return {
        state: [atlas_cell(strip, 0, col) for col in range(strip.width // W)]
        for state, strip in strips.items()
    }


def strip_anchor(poses: list[Image.Image]) -> tuple[float, float]:
    """Estimate the loop's linear size and ground without flattening its stride."""
    sizes = []
    feet = []
    for frame in poses:
        bounds = foreground_mask(frame).getbbox()
        if bounds is None:
            raise ValueError("empty animation pose")
        alpha = frame.getchannel("A")
        area = sum(a * n for a, n in enumerate(alpha.histogram())) / 255
        sizes.append(sqrt(area))
        feet.append(bounds[3])
    return median(sizes), median(feet)


def fit_registration(
    cells: dict[str, list[Image.Image]],
    anchors: dict[str, tuple[float, float]],
    target_size: float,
    ground: float,
) -> dict[str, tuple[float, float, float]]:
    """Fit a group at one target size and ground, with room for every pose."""
    above = below = radius = 0.0
    margin = 4
    for state, (size, origin) in anchors.items():
        scale = target_size / size
        for frame in cells[state]:
            bounds = frame.getchannel("A").getbbox()
            if bounds is None:
                raise ValueError(f"empty pose in {state}")
            radius = max(radius, max(W / 2 - bounds[0], bounds[2] - W / 2) * scale)
            above = max(above, (origin - bounds[1]) * scale)
            below = max(below, (bounds[3] - origin) * scale)
    fit = min(1.0, (W / 2 - margin) / radius, (H - 2 * margin) / (above + below))
    baseline = max(margin + above * fit, min(ground, H - margin - below * fit))
    return {
        state: (target_size / size * fit, origin, baseline)
        for state, (size, origin) in anchors.items()
    }


def align_animation_strips(
    strips: dict[str, Image.Image],
    *,
    movement_states: set[str],
    idle_state: str,
    landing_state: str,
    landing_frame: int,
) -> dict[str, Image.Image]:
    """Align the jump landing and all movement loops before mirroring or assembly."""
    cells = frames_by_state(strips)
    anchors = {
        state: strip_anchor(poses) for state, poses in cells.items() if state in movement_states
    }
    if idle_state in cells and (anchors or landing_state in cells):
        idle = strip_anchor(cells[idle_state])
        size, ground = idle
        anchors[idle_state] = idle
        if landing_state in cells:
            landing = strip_anchor([cells[landing_state][landing_frame]])
            # Other actions keep their drawn size relative to idle.
            anchors = dict.fromkeys(cells, idle) | anchors
            anchors[landing_state] = landing
            size, ground = min(size, landing[0]), H - 8
    elif len(anchors) > 1:
        size, ground = median(size for size, _ in anchors.values()), H - 8
    else:
        return strips.copy()

    # Fit once so a long stride that limits a run also limits the resting pose.
    transforms = fit_registration(cells, anchors, size, ground)
    registered = strips.copy()
    for state, (scale, origin, baseline) in transforms.items():
        transform = (
            1 / scale,
            0,
            W / 2 - W / (2 * scale),
            0,
            1 / scale,
            origin - baseline / scale,
        )
        row = Image.new("RGBA", strips[state].size)
        for col, frame in enumerate(cells[state]):
            pose = frame.transform(
                (W, H), Image.Transform.AFFINE, transform, Image.Resampling.BICUBIC
            )
            row.paste(pose, (col * W, 0))
        # Filtering can leave color in fully transparent pixels. Use the same
        # canonical encoding as the standard sheet passed into gaze registration.
        registered[state] = clear_transparent_rgb(row)
    return registered


def atlas_rows(
    atlas: Image.Image, rows: tuple[tuple[str, int], ...]
) -> dict[str, list[Image.Image]]:
    return {
        state: [atlas_cell(atlas, row, col) for col in range(count)]
        for row, (state, count) in enumerate(rows)
    }


def compose_strips(
    strips: dict[str, Image.Image], row_order: list[str | None], *, columns: int
) -> Image.Image:
    """Place packed strips in layout order, leaving reserved rows transparent."""
    atlas = Image.new("RGBA", (columns * W, len(row_order) * H))
    for row, state in enumerate(row_order):
        if state is not None:
            atlas.paste(strips[state], (0, row * H))
    return atlas
