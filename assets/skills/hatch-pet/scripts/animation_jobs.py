"""Build batched animation strips and plan repairs for the reviewed artwork."""

# Modified for NusaShell from OpenAI's hatch-pet skill (Apache-2.0).

from __future__ import annotations

import json
from collections.abc import Callable
from hashlib import sha256
from pathlib import Path
from tempfile import NamedTemporaryFile, TemporaryDirectory
from uuid import uuid4

from pet_generation_inputs import (
    CANONICAL_BASE_PATH,
    LAYOUT_GUIDE_DIR,
    create_slot_guide,
    write_text,
)
from PIL import Image


def animation_job(
    run: Path,
    request: dict,
    name: str,
    actions: dict[str, str],
    *,
    reference_inputs: list[dict[str, str]],
    frames_per_strip: int,
    row_specific_views: bool = False,
    canvas_size: tuple[int, int],
    aspect_ratio: str,
    prompt_dir: Path,
) -> dict:
    """Prepare a panel whose rows follow the insertion order of the supplied actions."""
    guide = Path(LAYOUT_GUIDE_DIR) / f"{name}.png"
    width, height = canvas_size
    layout = Image.new("RGB", (width, height))
    row_guide = run / LAYOUT_GUIDE_DIR / f"slots-{frames_per_strip}.png"
    if not row_guide.exists():
        create_slot_guide(row_guide, frames_per_strip)
    with Image.open(row_guide) as source:
        for index in range(len(actions)):
            top, bottom = index * height // len(actions), (index + 1) * height // len(actions)
            layout.paste(source.resize((width, bottom - top), Image.Resampling.NEAREST), (0, top))
    layout.save(run / guide)
    framing = (
        "the same identity and apparent body size, using the specified view for each row"
        if row_specific_views
        else "the same camera, identity and apparent body size"
    )
    prompt = prompt_dir / f"{name}.md"
    write_text(
        run / prompt,
        "\n\n".join(
            [
                (
                    f"Create a {width}×{height} canvas with {len(actions)} horizontal animation strip(s) for {request['display_name']}, "
                    "ordered top to bottom. Read each row left to right. Follow the guide for spacing only. "
                    "Keep the background and gutters transparent and omit the guide lines. "
                    f"Keep complete figures separated, with {framing}. "
                    "Retain intentional jump height. Ground the style, anatomy, markings and attachments in the canonical base."
                ),
                request["pet_notes"],
                request["style_contract"],
                *(
                    f"Row {index}: {state}, exactly {frames_per_strip} poses. {instruction}"
                    for index, (state, instruction) in enumerate(actions.items(), start=1)
                ),
            ]
        ),
    )
    refs = [
        {"path": CANONICAL_BASE_PATH, "role": "approved identity"},
        {"path": guide.as_posix(), "role": "row order, spacing and pose counts"},
        *reference_inputs,
    ]
    return {
        "id": name,
        "kind": "animation-batch" if len(actions) > 1 else "row-strip",
        "status": "pending",
        "depends_on": ["base"],
        "states": list(actions),
        "decoded_rows": {state: f"decoded/{state}.png" for state in actions},
        "input_images": refs,
        "prompt_file": prompt.as_posix(),
        "output_path": f"originals/{name}.png",
        "tool_args": {"aspect_ratio": aspect_ratio},
    }


def record_mirror_decisions(run: Path, decisions: dict, mirrors: dict[str, str]) -> dict[str, str]:
    """Tie each mirror decision to the source artwork that was actually reviewed."""
    if set(decisions) != set(mirrors) or any(
        v not in ("mirror", "generate") for v in decisions.values()
    ):
        raise ValueError(
            f"Record mirror or generate for each left-facing row: {', '.join(mirrors)}"
        )
    reviewed = run / "qa/mirror-review.json"
    previous = json.loads(reviewed.read_text()) if reviewed.exists() else {}
    source_hashes = {}
    decision_ids = {}
    for state, source in mirrors.items():
        strip = run / "frames" / f"{source}.png"
        if not strip.is_file():
            raise ValueError(
                f"Extract and inspect the {source} strip before deciding whether to mirror"
            )
        source_hashes[source] = sha256(strip.read_bytes()).hexdigest()
        same_review = (
            previous.get("decisions", {}).get(state) == decisions[state]
            and previous.get("source_sha256", {}).get(source) == source_hashes[source]
        )
        decision_ids[state] = previous["decision_ids"][state] if same_review else uuid4().hex
    if decision_ids != previous.get("decision_ids"):
        (reviewed.parent / "contact-sheet.png").unlink(missing_ok=True)
    with NamedTemporaryFile(mode="w", dir=reviewed.parent, delete=False) as handle:
        json.dump(
            {
                "decisions": decisions,
                "source_sha256": source_hashes,
                "decision_ids": decision_ids,
            },
            handle,
        )
    Path(handle.name).replace(reviewed)
    return decision_ids


def animation_repairs(
    run: Path,
    batch_id: str,
    failed: dict[str, str],
    shared_background: str | None,
    *,
    rows_per_square: int,
    repair_strip: Callable[[str, str], dict],
) -> list[dict]:
    jobs = json.loads((run / "image-jobs.json").read_text())["jobs"]
    for batch in jobs:
        if batch["kind"] == "animation-batch" and len(batch["states"]) == rows_per_square:
            retry_id = f"{batch['id']}-background-retry"
            if batch_id in (batch["id"], retry_id):
                break
    else:
        raise ValueError(f"Expected a square animation batch or its background retry: {batch_id}")

    states = batch["states"]
    if not isinstance(failed, dict) or any(
        state not in states or not isinstance(reason, str) or not reason.strip()
        for state, reason in failed.items()
    ):
        raise ValueError("Map each failed strip in this batch to its observed defect")
    if shared_background is not None and not shared_background.strip():
        raise ValueError("Describe the shared background defect")

    output = f"originals/{retry_id}.png"
    record = run / "qa" / f"{retry_id}.json"
    if batch_id == batch["id"] and (run / output).exists():
        raise ValueError(f"Review the saved replacement and use --batch {retry_id}")
    image = run / (output if batch_id == retry_id else batch["output_path"])
    if not image.is_file():
        raise ValueError(f"Review the returned image before planning repairs: {image}")
    if batch_id == retry_id or not shared_background or len(failed) < len(states):
        if batch_id == batch["id"] and record.exists():
            raise ValueError(
                f"Resolve the pending square retry before planning strip repairs: {record}"
            )
        return [repair_strip(state, failed[state]) for state in states if state in failed]

    retry = {
        **batch,
        "id": retry_id,
        "status": "pending",
        "output_path": output,
        "shared_background": shared_background.strip(),
    }
    # Publish the complete job once so concurrent or resumed planners share one retry.
    with TemporaryDirectory(dir=record.parent) as tmp:
        staged = Path(tmp) / "job.json"
        staged.write_text(json.dumps(retry, indent=2) + "\n", encoding="utf-8")
        try:
            record.hardlink_to(staged)
        except FileExistsError as error:
            raise ValueError(
                f"Square retry already planned; check its dispatch before resuming {record}"
            ) from error
    return [retry]
