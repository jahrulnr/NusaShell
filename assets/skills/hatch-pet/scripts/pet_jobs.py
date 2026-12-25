"""Prepare V3 animation jobs and repairs for generate_image."""

# Modified for NusaShell from OpenAI's hatch-pet skill (Apache-2.0).

from __future__ import annotations

import argparse
import json
import sys
from collections.abc import Iterable
from functools import partial
from hashlib import sha256
from pathlib import Path
from uuid import uuid4

from PIL import Image

sys.path.insert(0, str(Path(__file__).resolve().parent))
import animation_jobs
from compose_atlas import CELL_HEIGHT, CELL_WIDTH
from image_request import image_request, run_artifact
from pet_generation_inputs import STATE_PROMPTS, STATE_REQUIREMENTS
from sprite_layout import ANIMATION_BATCHES, MIRRORS, V3_ROWS, read_run_request

WORKFLOW = [
    (
        "Use pet_jobs.py request for every image job and repair. Pass its output to generate_image "
        "and preserve each native-alpha original."
    ),
    (
        "Run base first. Generate independent animation batches after base approval. Inspect each output "
        "with pet_frames.py extract and visually review each strip at pet size. Correct extraction issues "
        "locally first. Use pet_jobs.py animation-repairs for failed rows of a square. Only a background "
        "defect shared by all four rows warrants one square retry; then repair individual strips."
    ),
    (
        "Use preview_pet.py --run-dir to inspect actual gait and jump landing. Apply the running-left mirror review from SKILL.md "
        "independently to each of the three reflected runs. Record mirror or generate for each left row. "
        "Use pet_jobs.py left-batch to prepare a single request for all left strips requiring original art. Save its job JSON and pass it as "
        "--job-file to pet_frames.py extract, including for a left-strip repair. Skip the request if empty."
    ),
    (
        "Run pet_frames.py compose --standard-only to build the standard atlas and qa/contact-sheet.png. "
        "Review the standard rows before gaze generation. For a look-grid job, use gaze_grid.py to "
        "extract all 16 headings, review the grid at pet size and use gaze-repairs for failed poses only. "
        "Compose the final sheet with pet_frames.py compose --gaze-atlas, validate the exact encoded artifact "
        "with validate_atlas.py --require-v3, review preview_pet.py --atlas on the final WebP and package it "
        "using package_pet.py --run-dir RUN --atlas WEBP."
    ),
]

RIGHT_GAIT_ROLE = "right-facing artwork for gait timing only"
COUNTS = dict(V3_ROWS)


def top_down_view(target: str) -> str:
    return (
        f"Look down from steeply overhead. Aim the nose, beak or other leading end toward the {target} "
        "of the frame, with the back visible and the body trailing behind. "
        "Keep this angle through all four poses as the pet travels along the screen."
    )


VIEWS = {
    "up": top_down_view("top edge"),
    "down": top_down_view("bottom edge"),
    "up-right": top_down_view("top-right corner"),
    "up-left": top_down_view("top-left corner"),
    "down-right": top_down_view("bottom-right corner"),
    "down-left": top_down_view("bottom-left corner"),
    "running-right": "Travel toward screen-right in profile.",
    "running-left": "Travel toward screen-left in profile.",
}


def strip_action(state: str) -> str:
    if state in VIEWS:
        action = (
            VIEWS[state] + " Show contact, push-off, flight and landing, or four equivalent "
            "phases of the character's own locomotion. Keep its heading steady."
        )
        if state in MIRRORS.values():
            action += (
                " We may flip these frames horizontally for the matching left-facing run. "
                "Use even lighting and avoid introducing new one-sided details. "
                "Preserve any asymmetry already present in the reference."
            )
        return action
    return " ".join([STATE_PROMPTS[state], *STATE_REQUIREMENTS[state]])


def animation_job(
    run: Path,
    request: dict,
    name: str,
    states: tuple[str, ...],
    reference_inputs: list[dict[str, str]] | None = None,
) -> dict:
    if reference_inputs is None:
        # Resumed work uses the base job's run-relative copies even if the hatch was moved.
        jobs = json.loads((run / "image-jobs.json").read_text())["jobs"]
        base = next(job for job in jobs if job["id"] == "base")
        reference_inputs = base["input_images"]
    return animation_jobs.animation_job(
        run,
        request,
        name,
        {state: strip_action(state) for state in states},
        reference_inputs=reference_inputs,
        frames_per_strip=4,
        row_specific_views="running-left" in states and len(states) > 1,
        canvas_size=(1024, 1024) if len(states) == 4 else (1536, 1024),
        aspect_ratio="1:1" if len(states) == 4 else "3:2",
        prompt_dir=Path("prompts/v3"),
    )


def make_animation_jobs(
    run: Path, request: dict, reference_inputs: list[dict[str, str]]
) -> list[dict]:
    """Prepare the three square V3 animation batches and record their layout guides."""
    (run / "originals").mkdir(exist_ok=True)
    groups = [
        animation_job(run, request, f"animation-{i}", states, reference_inputs)
        for i, states in enumerate(ANIMATION_BATCHES, 1)
    ]
    request["layout_guides"].extend(
        {
            "path": job["input_images"][1]["path"],
            "width": 1024,
            "height": 1024,
            "states": job["states"],
        }
        for job in groups
    )
    return groups


def left_batch(run: Path, request: dict, decisions: dict) -> dict | None:
    decision_ids = animation_jobs.record_mirror_decisions(run, decisions, MIRRORS)

    def needs_generation(state: str) -> bool:
        receipt = run / "frames" / f"{state}.decision-id"
        return decisions[state] == "generate" and not (
            (run / "frames" / f"{state}.png").is_file()
            and receipt.is_file()
            and receipt.read_text().strip() == decision_ids[state]
        )

    states = tuple(state for state in MIRRORS if needs_generation(state))
    if not states:
        return None
    revision = sha256(" ".join(decision_ids[state] for state in states).encode()).hexdigest()[:12]
    job = animation_job(run, request, f"left-runs-{revision}", states)
    job["required_approved_rows"] = [MIRRORS[state] for state in states]
    job["depends_on"] = [
        f"animation-{i}"
        for i, group in enumerate(ANIMATION_BATCHES, 1)
        if set(group).intersection(job["required_approved_rows"])
    ]
    # One reference preserves the matching gaits even when all three need independent left art.
    gait = Image.new("RGBA", (4 * CELL_WIDTH, len(states) * CELL_HEIGHT))
    for i, state in enumerate(states):
        with Image.open(run / "frames" / f"{MIRRORS[state]}.png") as source:
            gait.paste(source, (0, i * CELL_HEIGHT))
    gait_path = f"references/right-gaits-{revision}.png"
    gait.save(run / gait_path)
    job["input_images"].insert(2, {"path": gait_path, "role": RIGHT_GAIT_ROLE})
    job["decision_ids"] = {state: decision_ids[state] for state in states}
    return job


def reviewed_left_decision_ids(run: Path, states: Iterable[str]) -> dict[str, str]:
    """Return current decision IDs for independent left runs and their reviewed source strips."""
    review = json.loads(run_artifact(run, "qa/mirror-review.json").read_text())
    decision_ids = {}
    for state in states:
        source = MIRRORS[state]
        strip = run_artifact(run, f"frames/{source}.png")
        if (
            review["decisions"][state] != "generate"
            or sha256(strip.read_bytes()).hexdigest() != review["source_sha256"][source]
        ):
            raise ValueError(f"Review the current {source} before generating {state}")
        decision_ids[state] = review["decision_ids"][state]
    return decision_ids


def repair(run: Path, request: dict, state: str, reason: str) -> dict:
    if not reason.strip():
        raise ValueError("Provide the recorded defect for this strip")
    if state in {"look-row-9", "look-row-10"}:
        raise ValueError("Use gaze-repairs for individual failed directions in the gaze grid")
    name = f"repair-{state}-{uuid4().hex[:12]}"
    job = animation_job(run, request, name, (state,))
    if state in MIRRORS:
        job["decision_ids"] = reviewed_left_decision_ids(run, [state])
        source = MIRRORS[state]
        job["input_images"].insert(2, {"path": f"frames/{source}.png", "role": RIGHT_GAIT_ROLE})
    with (run / job["prompt_file"]).open("a", encoding="utf-8") as prompt:
        prompt.write(f"\nRepair this observed defect: {reason.strip()}\n")
    return job


def animation_repairs(
    run: Path,
    request: dict,
    batch_id: str,
    failed: dict[str, str],
    shared_background: str | None = None,
) -> list[dict]:
    return animation_jobs.animation_repairs(
        run,
        batch_id,
        failed,
        shared_background,
        rows_per_square=4,
        repair_strip=partial(repair, run, request),
    )


def native_request(run: Path, job: dict) -> dict:
    kind = job["kind"]
    states = tuple(job.get("states", ()))
    if (
        kind not in {"base-pet", "animation-batch", "row-strip", "look-grid", "look-pose"}
        or (kind == "row-strip" and len(states) != 1)
        or (
            kind == "animation-batch"
            and not job.get("decision_ids")
            and states not in ANIMATION_BATCHES
        )
    ):
        raise ValueError(f"Unsupported hatch job: {kind} {states}")

    decision_ids = job.get("decision_ids")
    if decision_ids and reviewed_left_decision_ids(run, decision_ids) != decision_ids:
        raise ValueError("Mirror review changed; prepare a new left-facing job")

    prompt = run_artifact(run, job["prompt_file"]).read_text()
    if defect := job.get("shared_background"):
        if (run / job["output_path"]).exists():
            raise ValueError(f"Review the saved square retry instead: {job['output_path']}")
        prompt += f"\n\nCorrect the background across all four strips: {defect}"
    if mechanics := job.get("look_mechanics_file"):
        notes = run_artifact(run, mechanics).read_text()
        prompt = prompt.rstrip() + "\n\n" + notes.strip()
    return image_request(
        run,
        prompt,
        job["input_images"],
        tool_args=job["tool_args"],
        number_references=kind == "base-pet" or bool(decision_ids),
    )


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    tasks = parser.add_subparsers(dest="task", required=True)
    left = tasks.add_parser("left-batch")
    left.add_argument("--decisions", type=Path, required=True)
    retry = tasks.add_parser("repair")
    retry.add_argument(
        "--state",
        choices=list(COUNTS),
        required=True,
    )
    retry.add_argument("--reason", required=True)
    animation = tasks.add_parser("animation-repairs", help="Plan repairs for a reviewed V3 square")
    animation.add_argument("--batch", required=True, help="ID of the initial or replacement square")
    animation.add_argument(
        "--failed", type=Path, required=True, help="JSON mapping failed states to defects"
    )
    animation.add_argument(
        "--shared-background", help="Background defect confirmed across all four strips"
    )
    gaze = tasks.add_parser("gaze-repairs", help="Plan one image request per rejected gaze heading")
    gaze.add_argument(
        "--failed",
        type=Path,
        required=True,
        help="JSON object mapping failed direction labels to observed defects",
    )
    emit = tasks.add_parser(
        "request",
        help="Print the generate_image arguments without making a paid call",
    )
    source = emit.add_mutually_exclusive_group(required=True)
    source.add_argument("--job", help="Initial job ID in image-jobs.json")
    source.add_argument(
        "--job-file", type=Path, help="A job returned by a repair planner or left-batch"
    )
    for command in (left, retry, animation, gaze, emit):
        command.add_argument("--run-dir", type=Path, required=True)
    args = parser.parse_args()
    run = args.run_dir.resolve()
    request = read_run_request(run)
    if args.task == "left-batch":
        result = left_batch(run, request, json.loads(args.decisions.read_text()))
    elif args.task == "gaze-repairs":
        from gaze_jobs import repair_jobs

        result = repair_jobs(run, request, json.loads(args.failed.read_text()))
    elif args.task == "repair":
        result = repair(run, request, args.state, args.reason)
    elif args.task == "animation-repairs":
        result = animation_repairs(
            run,
            request,
            args.batch,
            json.loads(args.failed.read_text()),
            args.shared_background,
        )
    else:
        if args.job_file:
            job = json.loads(args.job_file.read_text())
        else:
            jobs = json.loads((run / "image-jobs.json").read_text())["jobs"]
            job = next((j for j in jobs if j["id"] == args.job), None)
            if job is None:
                parser.error(f"Unknown initial job: {args.job}")
        result = native_request(run, job)
    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError) as error:
        raise SystemExit(str(error)) from error
