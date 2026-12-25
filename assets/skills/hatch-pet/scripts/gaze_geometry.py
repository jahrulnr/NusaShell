"""Register gaze poses at a common size and place them in the desktop atlas."""

from __future__ import annotations

from pathlib import Path

from compose_atlas import CELL_HEIGHT, CELL_WIDTH, COLUMNS
from extract_strip_frames import load_native_alpha_image
from PIL import Image

STANDARD_ROWS = 9
EXTENDED_ROWS = 11
ATLAS_WIDTH = COLUMNS * CELL_WIDTH
STANDARD_ATLAS_HEIGHT = STANDARD_ROWS * CELL_HEIGHT
EXTENDED_ATLAS_HEIGHT = EXTENDED_ROWS * CELL_HEIGHT
LOOK_DIRECTION_LABELS = [
    "000",
    "022.5",
    "045",
    "067.5",
    "090",
    "112.5",
    "135",
    "157.5",
    "180",
    "202.5",
    "225",
    "247.5",
    "270",
    "292.5",
    "315",
    "337.5",
]
MIN_DETACHED_COMPONENT_PIXELS = 128
DEFAULT_EDGE_MARGIN = 2
DEFAULT_EDGE_PIXEL_THRESHOLD = 24


class CellGeometry:
    def __init__(self, height: int, lower_center_x: float, bottom: int) -> None:
        self.height = height
        self.lower_center_x = lower_center_x
        self.bottom = bottom


def edge_alpha_count(image: Image.Image, margin: int) -> int:
    alpha = image.getchannel("A")
    width, height = alpha.size
    total = 0
    for box in (
        (0, 0, width, margin),
        (0, height - margin, width, height),
        (0, 0, margin, height),
        (width - margin, 0, width, height),
    ):
        total += sum(alpha.crop(box).histogram()[1:])
    return total


def remove_small_detached_components(image: Image.Image) -> Image.Image:
    rgba = image.convert("RGBA")
    alpha = rgba.getchannel("A")
    width, height = rgba.size
    visited: set[tuple[int, int]] = set()
    components: list[list[tuple[int, int]]] = []

    for y in range(height):
        for x in range(width):
            if (x, y) in visited or alpha.getpixel((x, y)) <= 16:
                continue

            component: list[tuple[int, int]] = []
            stack = [(x, y)]
            visited.add((x, y))
            while stack:
                current_x, current_y = stack.pop()
                component.append((current_x, current_y))
                for next_x, next_y in (
                    (current_x - 1, current_y),
                    (current_x + 1, current_y),
                    (current_x, current_y - 1),
                    (current_x, current_y + 1),
                ):
                    if (
                        next_x < 0
                        or next_x >= width
                        or next_y < 0
                        or next_y >= height
                        or (next_x, next_y) in visited
                        or alpha.getpixel((next_x, next_y)) <= 16
                    ):
                        continue
                    visited.add((next_x, next_y))
                    stack.append((next_x, next_y))
            components.append(component)

    if not components:
        return rgba

    largest = max(len(component) for component in components)
    pixels = rgba.load()
    for component in components:
        if len(component) == largest or len(component) >= MIN_DETACHED_COMPONENT_PIXELS:
            continue
        for x, y in component:
            pixels[x, y] = (0, 0, 0, 0)
    return rgba


def opaque_points(image: Image.Image) -> list[tuple[int, int]]:
    alpha = image.getchannel("A")
    width, height = image.size
    return [(x, y) for y in range(height) for x in range(width) if alpha.getpixel((x, y)) > 16]


def lower_band_points(
    points: list[tuple[int, int]], top: int, bottom: int
) -> list[tuple[int, int]]:
    threshold = top + (bottom - top) * 0.72
    return [(x, y) for x, y in points if y >= threshold] or points


def cell_geometry(cell: Image.Image) -> CellGeometry | None:
    points = opaque_points(cell)
    if not points:
        return None

    ys = [y for _, y in points]
    top = min(ys)
    bottom = max(ys) + 1
    lower_points = lower_band_points(points, top, bottom)
    return CellGeometry(
        height=bottom - top,
        lower_center_x=sum(x for x, _ in lower_points) / len(lower_points),
        bottom=bottom,
    )


def normalize_cell_to_geometry(
    cell: Image.Image,
    target: CellGeometry,
    scale: float,
) -> Image.Image:
    bbox = cell.getbbox()
    if bbox is None:
        return cell

    source_geometry = cell_geometry(cell)
    if source_geometry is None or source_geometry.height <= 0:
        return cell

    left, top, right, bottom = bbox
    crop = cell.crop(bbox)
    scaled_width = max(1, round(crop.width * scale))
    scaled_height = max(1, round(crop.height * scale))
    if crop.size != (scaled_width, scaled_height):
        crop = crop.resize((scaled_width, scaled_height), Image.Resampling.LANCZOS)

    local_lower_center_x = source_geometry.lower_center_x - left
    target_left = round(target.lower_center_x - local_lower_center_x * scale)
    target_top = target.bottom - scaled_height

    output = Image.new("RGBA", (CELL_WIDTH, CELL_HEIGHT), (0, 0, 0, 0))
    output.alpha_composite(crop, (target_left, target_top))
    return remove_small_detached_components(output)


def normalization_scale(cells: list[Image.Image], target: CellGeometry) -> float:
    geometries = [cell_geometry(cell) for cell in cells]
    if any(geometry is None for geometry in geometries):
        raise SystemExit("look direction cells must contain visible pixels")

    visible_geometries = [geometry for geometry in geometries if geometry is not None]
    max_height = max(geometry.height for geometry in visible_geometries)
    max_width = max(cell.getbbox()[2] - cell.getbbox()[0] for cell in cells)
    scale_limits = [
        target.height / max_height,
        (CELL_WIDTH - 10) / max_width,
        (CELL_HEIGHT - 10) / max_height,
        1.0,
    ]
    margin = 5
    for cell, geometry in zip(cells, geometries):
        if geometry is None:
            continue
        left, _, right, _ = cell.getbbox()
        local_lower_center_x = geometry.lower_center_x - left
        left_extent = local_lower_center_x
        right_extent = right - left - local_lower_center_x
        if left_extent > 0:
            scale_limits.append((target.lower_center_x - margin) / left_extent)
        if right_extent > 0:
            scale_limits.append((CELL_WIDTH - margin - target.lower_center_x) / right_extent)
        scale_limits.append((target.bottom - margin) / geometry.height)
    return min(scale_limits)


def load_base_rows(base_atlas_path: Path) -> Image.Image:
    with Image.open(base_atlas_path) as opened:
        base = load_native_alpha_image(opened, base_atlas_path)
    if base.width != ATLAS_WIDTH or base.height not in {
        STANDARD_ATLAS_HEIGHT,
        EXTENDED_ATLAS_HEIGHT,
    }:
        raise SystemExit(
            f"base atlas must be 1536x1872 or 1536x2288; got {base.width}x{base.height}"
        )

    extended = Image.new("RGBA", (ATLAS_WIDTH, EXTENDED_ATLAS_HEIGHT), (0, 0, 0, 0))
    standard_region = base.crop((0, 0, ATLAS_WIDTH, STANDARD_ATLAS_HEIGHT))
    extended.alpha_composite(standard_region, (0, 0))
    return extended


def load_source_image(path: Path) -> Image.Image:
    with Image.open(path) as opened:
        return load_native_alpha_image(opened, path)


def atlas_cell(atlas: Image.Image, row: int, column: int) -> Image.Image:
    return atlas.crop(
        (
            column * CELL_WIDTH,
            row * CELL_HEIGHT,
            (column + 1) * CELL_WIDTH,
            (row + 1) * CELL_HEIGHT,
        )
    )


def base_neutral_cell(atlas: Image.Image) -> Image.Image:
    for column in [6, 0, 1, 2, 3, 4, 5, 7]:
        cell = atlas_cell(atlas, 0, column)
        if cell_geometry(cell) is not None:
            return cell

    raise SystemExit("base atlas must contain a visible idle or neutral frame")


def paste_look_cells(atlas: Image.Image, cells: list[Image.Image]) -> None:
    if len(cells) != len(LOOK_DIRECTION_LABELS):
        raise SystemExit(f"expected 16 look cells, got {len(cells)}")
    for index, cell in enumerate(cells):
        row = STANDARD_ROWS + index // COLUMNS
        column = index % COLUMNS
        atlas.alpha_composite(cell, (column * CELL_WIDTH, row * CELL_HEIGHT))


def paste_neutral_cell(
    atlas: Image.Image,
    neutral: Image.Image,
) -> None:
    # Reassembly replaces the cell without accumulating alpha or retaining old pixels.
    atlas.paste(neutral, (6 * CELL_WIDTH, 0))
