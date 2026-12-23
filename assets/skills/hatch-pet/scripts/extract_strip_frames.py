#!/usr/bin/env python3
"""Extract generated horizontal row strips into 192x208 sprite frames."""

# Modified for NusaShell from OpenAI's hatch-pet skill (Apache-2.0).

from __future__ import annotations

from pathlib import Path

from PIL import Image, ImageOps

CELL_WIDTH = 192
CELL_HEIGHT = 208
FOREGROUND_ALPHA_THRESHOLD = 16


def load_native_alpha_image(image: Image.Image, source: Path) -> Image.Image:
    """Accept encoded transparent artwork without changing its colors or alpha.

    Preserve opaque originals for inspection and an approved replacement instead
    of extracting background pixels as part of the pet.
    """
    if "A" not in image.getbands() and "transparency" not in image.info:
        raise SystemExit(
            f"{source} has no encoded alpha channel; preserve the original and request "
            "approval for a replacement made with the image model's background set to transparent"
        )
    rgba = image.convert("RGBA")
    alpha = rgba.getchannel("A")
    minimum, maximum = alpha.getextrema()
    if minimum != 0:
        raise SystemExit(
            f"{source} has no fully transparent background pixels; preserve the original and "
            "request approval for a replacement made with the image model's background set to transparent"
        )
    if maximum == 0:
        raise SystemExit(f"{source} is fully transparent; a sprite requires visible pixels")
    corners = (
        (0, 0),
        (rgba.width - 1, 0),
        (0, rgba.height - 1),
        (rgba.width - 1, rgba.height - 1),
    )
    if any(alpha.getpixel((x, y)) > FOREGROUND_ALPHA_THRESHOLD for x, y in corners):
        raise SystemExit(
            f"{source} has an opaque exterior; the background must be transparent at all "
            "four corners"
        )
    return rgba


def mirror_strip_preserving_frame_order(
    source: Image.Image,
    frame_count: int,
) -> Image.Image:
    rgba = source.convert("RGBA")
    mirrored = Image.new("RGBA", rgba.size, (0, 0, 0, 0))
    slot_width = rgba.width / frame_count
    for index in range(frame_count):
        left = round(index * slot_width)
        right = round((index + 1) * slot_width)
        mirrored.alpha_composite(
            ImageOps.mirror(rgba.crop((left, 0, right, rgba.height))),
            (left, 0),
        )
    return mirrored


def fit_viewport_to_cell(image: Image.Image) -> Image.Image:
    target = Image.new("RGBA", (CELL_WIDTH, CELL_HEIGHT), (0, 0, 0, 0))
    if image.getbbox() is None:
        return target

    viewport = image.copy()
    max_width = CELL_WIDTH - 10
    max_height = CELL_HEIGHT - 10
    scale = min(max_width / viewport.width, max_height / viewport.height, 1.0)
    if scale != 1.0:
        viewport = viewport.resize(
            (max(1, round(viewport.width * scale)), max(1, round(viewport.height * scale))),
            Image.Resampling.LANCZOS,
        )
    left = (CELL_WIDTH - viewport.width) // 2
    top = (CELL_HEIGHT - viewport.height) // 2
    target.alpha_composite(viewport, (left, top))
    return target


def foreground_mask(image: Image.Image) -> Image.Image:
    """Measure silhouettes with the same alpha cutoff as connected components."""
    return image.getchannel("A").point(lambda a: 255 if a > FOREGROUND_ALPHA_THRESHOLD else 0)


def connected_components(image: Image.Image) -> list[dict[str, object]]:
    alpha = image.getchannel("A")
    width, height = image.size
    data = alpha.tobytes()
    visited = bytearray(width * height)
    components: list[dict[str, object]] = []

    for start, alpha_value in enumerate(data):
        if alpha_value <= FOREGROUND_ALPHA_THRESHOLD or visited[start]:
            continue

        stack = [start]
        visited[start] = 1
        pixels: list[int] = []
        min_x = width
        min_y = height
        max_x = 0
        max_y = 0

        while stack:
            current = stack.pop()
            pixels.append(current)
            x = current % width
            y = current // width
            min_x = min(min_x, x)
            min_y = min(min_y, y)
            max_x = max(max_x, x)
            max_y = max(max_y, y)

            if x > 0:
                neighbor = current - 1
                if not visited[neighbor] and data[neighbor] > FOREGROUND_ALPHA_THRESHOLD:
                    visited[neighbor] = 1
                    stack.append(neighbor)
            if x + 1 < width:
                neighbor = current + 1
                if not visited[neighbor] and data[neighbor] > FOREGROUND_ALPHA_THRESHOLD:
                    visited[neighbor] = 1
                    stack.append(neighbor)
            if y > 0:
                neighbor = current - width
                if not visited[neighbor] and data[neighbor] > FOREGROUND_ALPHA_THRESHOLD:
                    visited[neighbor] = 1
                    stack.append(neighbor)
            if y + 1 < height:
                neighbor = current + width
                if not visited[neighbor] and data[neighbor] > FOREGROUND_ALPHA_THRESHOLD:
                    visited[neighbor] = 1
                    stack.append(neighbor)

        components.append(
            {
                "pixels": pixels,
                "area": len(pixels),
                "bbox": (min_x, min_y, max_x + 1, max_y + 1),
                "center_x": (min_x + max_x + 1) / 2,
            }
        )

    return components


def component_group_image(
    source: Image.Image,
    components: list[dict[str, object]],
    padding: int = 4,
) -> Image.Image:
    width, height = source.size
    min_x = max(0, min(component["bbox"][0] for component in components) - padding)
    min_y = max(0, min(component["bbox"][1] for component in components) - padding)
    max_x = min(width, max(component["bbox"][2] for component in components) + padding)
    max_y = min(height, max(component["bbox"][3] for component in components) + padding)

    output = Image.new("RGBA", (max_x - min_x, max_y - min_y), (0, 0, 0, 0))
    source_pixels = source.load()
    output_pixels = output.load()
    for component in components:
        for pixel_index in component["pixels"]:
            x = pixel_index % width
            y = pixel_index // width
            output_pixels[x - min_x, y - min_y] = source_pixels[x, y]
    return output


def component_frame_groups(
    strip: Image.Image,
    frame_count: int,
) -> list[list[dict[str, object]]] | None:
    components = connected_components(strip)
    if not components:
        return None

    largest_area = max(component["area"] for component in components)
    seed_threshold = max(120, largest_area * 0.20)
    seeds = [component for component in components if component["area"] >= seed_threshold]
    if len(seeds) < frame_count:
        seeds = sorted(components, key=lambda component: component["area"], reverse=True)[
            :frame_count
        ]
    if len(seeds) < frame_count:
        return None

    seeds = sorted(
        sorted(seeds, key=lambda component: component["area"], reverse=True)[:frame_count],
        key=lambda component: component["center_x"],
    )
    seed_ids = {id(seed) for seed in seeds}
    groups: list[list[dict[str, object]]] = [[seed] for seed in seeds]
    noise_threshold = max(12, largest_area * 0.002)

    for component in components:
        if id(component) in seed_ids or component["area"] < noise_threshold:
            continue
        nearest_index = min(
            range(len(seeds)),
            key=lambda index: abs(seeds[index]["center_x"] - component["center_x"]),
        )
        groups[nearest_index].append(component)

    return groups


def component_bounds(components: list[dict[str, object]]) -> tuple[int, int, int, int]:
    return (
        min(component["bbox"][0] for component in components),
        min(component["bbox"][1] for component in components),
        max(component["bbox"][2] for component in components),
        max(component["bbox"][3] for component in components),
    )


def extract_stable_slot_frames(
    strip: Image.Image,
    frame_count: int,
    *,
    groups: list[list[dict[str, object]]] | None = None,
) -> list[Image.Image]:
    if groups is None:
        groups = component_frame_groups(strip, frame_count)
    padding = 4
    if groups is not None:
        bboxes = [component_bounds(group) for group in groups]
        shared_top = max(0, min(bbox[1] for bbox in bboxes) - padding)
        shared_bottom = min(strip.height, max(bbox[3] for bbox in bboxes) + padding)
        viewport_width = max(bbox[2] - bbox[0] for bbox in bboxes) + padding * 2
        viewport_height = max(1, shared_bottom - shared_top)
        frames = []
        for group, bbox in zip(groups, bboxes):
            grouped = component_group_image(strip, group, padding=padding)
            grouped_top = max(0, bbox[1] - padding)
            viewport = Image.new(
                "RGBA",
                (viewport_width, viewport_height),
                (0, 0, 0, 0),
            )
            left = (viewport_width - grouped.width) // 2
            viewport.alpha_composite(grouped, (left, grouped_top - shared_top))
            frames.append(fit_viewport_to_cell(viewport))
        return frames

    bbox = strip.getbbox()
    if bbox is None:
        return [
            Image.new("RGBA", (CELL_WIDTH, CELL_HEIGHT), (0, 0, 0, 0)) for _ in range(frame_count)
        ]

    shared_top = max(0, bbox[1] - padding)
    shared_bottom = min(strip.height, bbox[3] + padding)
    slot_width = strip.width / frame_count
    frames = []
    for index in range(frame_count):
        left = round(index * slot_width)
        right = round((index + 1) * slot_width)
        crop = strip.crop((left, shared_top, right, shared_bottom))
        frames.append(fit_viewport_to_cell(crop))
    return frames
