#!/usr/bin/env python3
"""Create a labeled contact sheet from a desktop pet atlas."""

# Modified for NusaShell from OpenAI's hatch-pet skill (Apache-2.0).

from __future__ import annotations

import argparse
import sys
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont

sys.path.insert(0, str(Path(__file__).resolve().parent))
from sprite_layout import V3_ROWS

COLUMNS = 8
ROWS = 9
CELL_WIDTH = 192
CELL_HEIGHT = 208
LABEL_HEIGHT = 22
ROW_NAMES = [
    "idle",
    "running-right",
    "running-left",
    "waving",
    "jumping",
    "failed",
    "waiting",
    "running",
    "review",
    "look 000-157.5",
    "look 180-337.5",
]
USED_COUNTS = [6, 8, 8, 4, 5, 8, 6, 6, 6, 8, 8]
EXTENDED_NEUTRAL_LOOK_FRAME = (0, 6)


def checker(size: tuple[int, int], square: int = 16) -> Image.Image:
    image = Image.new("RGB", size, "#ffffff")
    draw = ImageDraw.Draw(image)
    for y in range(0, size[1], square):
        for x in range(0, size[0], square):
            if (x // square + y // square) % 2:
                draw.rectangle((x, y, x + square - 1, y + square - 1), fill="#e8e8e8")
    return image


PET_SIZE = (112, 121)
PET_BACKGROUND = checker(PET_SIZE, square=12)


def at_pet_size(frame: Image.Image) -> Image.Image:
    tile = PET_BACKGROUND.copy()
    sprite = frame.resize(PET_SIZE, Image.Resampling.LANCZOS)
    tile.paste(sprite, mask=sprite.getchannel("A"))
    return tile


def pet_contact_sheet(
    rows: dict[str, list[Image.Image]], specs: tuple[tuple[str, int], ...]
) -> Image.Image:
    step = PET_SIZE[1] + 20
    sheet = Image.new("RGB", (8 * PET_SIZE[0], len(specs) * step), "#fafafa")
    draw = ImageDraw.Draw(sheet)
    for i, (state, count) in enumerate(specs):
        top = i * step
        for j, frame in enumerate(rows[state]):
            left = j * PET_SIZE[0]
            if state.startswith("look-row-"):
                heading = ((8 if state == "look-row-10" else 0) + j) * 22.5
                label = f"{heading:g} deg"
            else:
                label = f"{state} ({count})" if j == 0 else ""
            draw.text((left + 3, top + 2), label, fill="#222222")
            sheet.paste(at_pet_size(frame), (left, top + 20))
    return sheet


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("atlas")
    parser.add_argument("--output", required=True)
    parser.add_argument("--scale", type=float, default=0.5)
    parser.add_argument(
        "--sprite-version",
        type=int,
        choices=(1, 2, 3),
        default=2,
        help="Choose the animation layout. V2 and V3 gaze intermediates are both 11 rows.",
    )
    args = parser.parse_args()

    with Image.open(Path(args.atlas).expanduser().resolve()) as opened:
        atlas = opened.convert("RGBA")
    rows = atlas.height // CELL_HEIGHT
    if atlas.width != COLUMNS * CELL_WIDTH or rows not in {9, 11}:
        raise SystemExit(f"atlas must be 1536x1872 or 1536x2288; got {atlas.width}x{atlas.height}")

    cell_w = max(1, round(CELL_WIDTH * args.scale))
    cell_h = max(1, round(CELL_HEIGHT * args.scale))
    width = COLUMNS * cell_w
    height = rows * (cell_h + LABEL_HEIGHT)
    sheet = Image.new("RGB", (width, height), "#f7f7f7")
    draw = ImageDraw.Draw(sheet)
    font = ImageFont.load_default()

    for row in range(rows):
        frame_count = V3_ROWS[row][1] if args.sprite_version == 3 else USED_COUNTS[row]
        has_neutral = rows == 11 and row == EXTENDED_NEUTRAL_LOOK_FRAME[0]
        y = row * (cell_h + LABEL_HEIGHT)
        draw.rectangle((0, y, width, y + LABEL_HEIGHT - 1), fill="#111111")
        draw.text((6, y + 5), f"row {row}: {ROW_NAMES[row]}", fill="#ffffff", font=font)
        draw.text(
            (width - 92, y + 5),
            f"{frame_count} + neutral" if has_neutral else f"{frame_count} frames",
            fill="#ffffff",
            font=font,
        )
        for column in range(COLUMNS):
            crop = atlas.crop(
                (
                    column * CELL_WIDTH,
                    row * CELL_HEIGHT,
                    (column + 1) * CELL_WIDTH,
                    (row + 1) * CELL_HEIGHT,
                )
            )
            crop = crop.resize((cell_w, cell_h), Image.Resampling.LANCZOS)
            bg = checker((cell_w, cell_h))
            bg.paste(crop, (0, 0), crop)
            x = column * cell_w
            sheet.paste(bg, (x, y + LABEL_HEIGHT))
            used = column < frame_count or (
                has_neutral and column == EXTENDED_NEUTRAL_LOOK_FRAME[1]
            )
            outline = "#18a058" if used else "#cc3344"
            draw.rectangle(
                (x, y + LABEL_HEIGHT, x + cell_w - 1, y + LABEL_HEIGHT + cell_h - 1),
                outline=outline,
            )
            draw.text((x + 4, y + LABEL_HEIGHT + 4), str(column), fill="#111111", font=font)

    output = Path(args.output).expanduser().resolve()
    output.parent.mkdir(parents=True, exist_ok=True)
    sheet.save(output)
    print(f"wrote {output}")


if __name__ == "__main__":
    main()
