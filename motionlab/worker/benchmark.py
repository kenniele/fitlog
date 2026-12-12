"""Measure the real JSON-lines worker against one local, consented clip."""

import argparse
import json
import os
import platform
import resource
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

import numpy as np


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("video", type=Path)
    parser.add_argument("assets", type=Path)
    parser.add_argument("--athlete", type=float, nargs=2, metavar=("X", "Y"))
    parser.add_argument("--fps", type=int, choices=[15, 30], default=15)
    parser.add_argument("--runs", type=int, default=5)
    args = parser.parse_args()
    if args.runs < 2 or args.runs > 100:
        parser.error("--runs must be between 2 and 100 (first run is cold)")
    opts = {"exercise_id": "lat_pulldown_wide"}
    if args.athlete:
        opts.update(athlete_x=args.athlete[0], athlete_y=args.athlete[1])
    with tempfile.TemporaryDirectory(prefix="fitlog-motion-bench-") as directory:
        root = Path(directory)
        shutil.copyfile(args.video, root / "source")
        assets = root / "assets"
        assets.mkdir()
        shutil.copyfile(args.assets / "rig-manifest.json", assets / "rig-manifest.json")
        measure(root, opts, args.fps, args.runs)


def measure(root: Path, opts: dict, fps: int, runs: int) -> None:
    readings = []
    origin = time.monotonic()
    with subprocess.Popen(
        [sys.executable, "-m", "motionlab.worker"],
        env=dict(os.environ, MOTION_LAB_FPS=str(fps), MOTION_LAB_ROOT=str(root)),
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        text=True,
    ) as child:
        try:
            for index in range(runs):
                with tempfile.TemporaryDirectory(dir=root) as directory:
                    request = {
                        "input": str(root / "source"),
                        "assets": str(root / "assets"),
                        "output": directory,
                        "options": opts,
                        "stage": "normalize",
                    }
                    start = origin if index == 0 else time.monotonic()
                    child.stdin.write(json.dumps(request) + "\n")
                    child.stdin.flush()
                    durations = {}
                    for line in child.stdout:
                        event = json.loads(line)
                        if event.get("elapsed_ms") is not None:
                            durations[event["stage"]] = event["elapsed_ms"] / 1000.0
                        if event.get("done"):
                            break
                    else:
                        raise SystemExit("worker terminated before terminal event")
                    durations["total"] = time.monotonic() - start
                    if "metrics" not in durations:
                        raise SystemExit(event.get("error_code", "missing_metrics"))
                    summary = json.loads((Path(directory) / "result.json").read_text())["summary"]
                    print(
                        json.dumps(
                            {
                                "run": index + 1,
                                "seconds": durations,
                                "status": event["status"],
                                "complete_reps": summary["complete_reps"],
                                "coverage": summary["coverage"],
                            }
                        ),
                        flush=True,
                    )
                    readings.append(durations)
        finally:
            child.stdin.close()
    warm = readings[1:]
    peak = resource.getrusage(resource.RUSAGE_CHILDREN).ru_maxrss
    if sys.platform != "darwin":
        peak *= 1024
    stats = {
        key: dict(zip(("p50", "p95"), np.percentile([run[key] for run in warm], [50, 95]).round(3)))
        for key in readings[0]
        if all(key in run for run in warm)
    }
    print(
        json.dumps(
            {
                "platform": platform.platform(),
                "fps": fps,
                "cold_s": readings[0],
                "warm_runs": len(warm),
                "warm_s": stats,
                "max_child_rss_mib": round(peak / 2**20, 1),
            }
        )
    )


if __name__ == "__main__":
    main()
