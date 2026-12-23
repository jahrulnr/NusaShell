"""Row order and generation groups for the eight-direction desktop pet sheet."""

# Modified for NusaShell from OpenAI's hatch-pet skill (Apache-2.0).

import json
from pathlib import Path

V3_ROWS = (
    ("idle", 4),
    ("running-right", 4),
    ("running-left", 4),
    ("waving", 4),
    ("jumping", 4),
    ("failed", 4),
    ("waiting", 4),
    ("running", 4),
    ("review", 4),
    ("look-row-9", 8),
    ("look-row-10", 8),
    ("up", 4),
    ("down", 4),
    ("up-right", 4),
    ("up-left", 4),
    ("down-right", 4),
    ("down-left", 4),
)

ANIMATION_BATCHES = (
    ("up", "down", "up-right", "down-right"),
    ("waiting", "running", "review", "idle"),
    ("waving", "running-right", "jumping", "failed"),
)

MIRRORS = {
    "running-left": "running-right",
    "up-left": "up-right",
    "down-left": "down-right",
}


def check_saved_layout(request: dict) -> None:
    message = "This run uses an older or unsupported hatch format. Keep its artwork and start a new run directory."
    if not isinstance(request, dict) or (
        request.get("sprite_version_number") != 3
        or request.get("gaze_layout") != "4x4"
        or request.get("background_mode", "native_alpha") != "native_alpha"
        or request.get("chroma_key") is not None
    ):
        raise ValueError(message)
    rows = request.get("rows")
    if (
        not isinstance(rows, list)
        or len(rows) != len(V3_ROWS)
        or any(
            not isinstance(row, dict) or (row.get("state"), row.get("frames")) != expected
            for row, expected in zip(rows, V3_ROWS)
        )
    ):
        raise ValueError(message)


def read_run_request(run: Path) -> dict:
    request = json.loads((run / "pet_request.json").read_text(encoding="utf-8"))
    check_saved_layout(request)
    return request
