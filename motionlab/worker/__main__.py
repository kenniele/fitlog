"""Private standard-I/O subprocess supervised and fenced by the FitLog Go worker."""

import json
import os
import sys
import time
from pathlib import Path

from . import isolation


def emit(**event) -> None:
    print(json.dumps(event, ensure_ascii=True, allow_nan=False), flush=True)


def main() -> None:
    try:
        landlocked = isolation.apply()
        if sys.platform == "linux" and not landlocked:
            print("motion_worker landlock=unavailable network=denied", file=sys.stderr, flush=True)
    except (OSError, ValueError, isolation.SandboxError):
        print("motion_worker worker_sandbox_unavailable", file=sys.stderr, flush=True)
        for _ in sys.stdin:
            emit(stage="normalize", status="failed", error_code="worker_sandbox_unavailable")
            emit(done=True, status="failed", error_code="worker_sandbox_unavailable")
        return
    # Native inference libraries can create threads on import. Apply kernel
    # restrictions first so all their threads and decoder subprocesses inherit them.
    from .media import StageError, normalize, read_json
    from .metrics import PROFILE, metrics
    from .retarget import retarget
    from .tracking import PoseEstimator

    profiles = {PROFILE: (metrics, retarget)}
    stages = ("normalize", "pose", "metrics", "motion")
    model = None
    os.umask(0o077)
    try:
        for line in sys.stdin:
            stage = "normalize"
            available = False
            try:
                isolation.reset_cpu_budget()
                request = json.loads(line)
                output = Path(request["output"])
                options = request["options"]
                start = stages.index(request.get("stage", "normalize"))
                profile = profiles.get(options.get("exercise_id"))
                if profile is None:
                    raise StageError("unsupported_exercise")
                calculate_metrics, build_motion = profile
                output.mkdir(exist_ok=True, mode=0o700, parents=True)
                assets = Path(
                    request.get("assets") or Path(os.environ.get("MOTION_LAB_ROOT", ".")) / "assets"
                )
                available = start > 0
                for stage in stages[start:]:
                    began = time.monotonic()
                    emit(stage=stage, status="running", progress=0)
                    if stage == "normalize":
                        normalize(Path(request["input"]), output, options)
                        files = ["timeline.json", "proxy.mp4", "preview.jpg"]
                    elif stage == "pose":
                        if model is None:
                            model = PoseEstimator()
                        model.process(
                            output, options, lambda pc: emit(stage="pose", status="running", progress=pc)
                        )
                        files = ["raw.json"]
                    elif stage == "metrics":
                        calculate_metrics(output, options)
                        files = ["result.json"]
                    else:
                        build_motion(output, assets)
                        files = ["motion.json", "rig.bin"]
                    available = True
                    emit(
                        stage=stage,
                        status="succeeded",
                        progress=100,
                        files=files,
                        elapsed_ms=round((time.monotonic() - began) * 1000),
                    )
                review = read_json(output / "result.json")["summary"].get("needs_review", False)
                if review:
                    emit(done=True, status="partial", error_code="tracking_needs_review")
                else:
                    emit(done=True, status="completed")
            except Exception as exc:
                # One line is an isolation boundary. Persist only bounded codes,
                # never a filesystem path, detector input, or exception payload.
                code = exc.code if isinstance(exc, StageError) else "worker_stage_failed"
                status = "skipped" if code == "insufficient_3d_observations" else "failed"
                emit(stage=stage, status=status, error_code=code)
                emit(done=True, status="partial" if available else "failed", error_code=code)
    finally:
        if model is not None:
            model.close()


if __name__ == "__main__":
    main()
