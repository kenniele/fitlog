"""Wide-grip pulldown profile. All detections use this clip's timestamps and signal."""

import math
from pathlib import Path

import numpy as np
from scipy.ndimage import gaussian_filter1d, median_filter
from scipy.signal import find_peaks

from .media import StageError, read_json, write_json

PROFILE = "lat_pulldown_wide"
PROFILE_VERSION = "pulldown-projected-v1"


def angle_degrees(a, vertex, b) -> float | None:
    if a is None or vertex is None or b is None:
        return None
    u, v = np.subtract(a, vertex), np.subtract(b, vertex)
    denominator = np.linalg.norm(u) * np.linalg.norm(v)
    if denominator <= 1e-8:
        return None
    return math.degrees(math.acos(float(np.clip(np.dot(u, v) / denominator, -1, 1))))


def runs(mask: np.ndarray):
    edges = np.diff(np.r_[False, mask, False].astype(int))
    return zip(np.flatnonzero(edges == 1), np.flatnonzero(edges == -1))


def normalized_signal(raw: np.ndarray, fps: int) -> tuple[np.ndarray, np.ndarray]:
    smooth = raw.copy()
    interpolated = np.zeros(len(raw), dtype=bool)
    for begin, end in runs(~np.isfinite(raw)):
        if 0 < begin and end < len(raw) and (end - begin) / fps <= 0.2:
            smooth[begin:end] = np.linspace(raw[begin - 1], raw[end], end - begin + 2)[1:-1]
            interpolated[begin:end] = True
    for begin, end in runs(np.isfinite(smooth)):
        filtered = median_filter(smooth[begin:end], size=3, mode="nearest")
        smooth[begin:end] = gaussian_filter1d(filtered, sigma=max(0.065 * fps, 0.5), mode="nearest")
    values = smooth[np.isfinite(smooth)]
    if not values.size:
        return smooth, interpolated
    low, high = np.percentile(values, [5, 95])
    # Units are torso lengths in the image. Tiny excursions cannot establish a
    # cycle even when normalizing them would span the entire plot.
    if high - low < 0.22:
        smooth[:] = np.nan
    else:
        smooth = np.clip((smooth - low) / (high - low), 0, 1)
    return smooth, interpolated


def segment_signal(times: np.ndarray, signal: np.ndarray, fps: int) -> list[tuple[int, int, int]]:
    reps = []
    for begin, end in runs(np.isfinite(signal)):
        data = signal[begin:end]
        if len(data) < fps * 0.5:
            continue
        tops = list(find_peaks(-data, prominence=0.28, distance=max(2, round(0.35 * fps)))[0])
        if data[0] <= 0.20:
            tops.insert(0, 0)
        if data[-1] <= 0.20:
            tops.append(len(data) - 1)
        for left, right in zip(tops, tops[1:]):
            bottom = left + int(np.argmax(data[left : right + 1]))
            if max(data[left], data[right]) > 0.40 or data[bottom] - max(data[left], data[right]) < 0.48:
                continue
            start, turn, stop = int(begin + left), int(begin + bottom), int(begin + right)
            if all(0.18 <= t <= 12 for t in (times[turn] - times[start], times[stop] - times[turn])):
                reps.append((start, turn, stop))
    return reps


def tracking_sides(frames: list[dict], fps: int) -> list[str]:
    # Switch only across a sustained occlusion and start a new measurement
    # interval at that boundary. Angles from opposite arms are never averaged.
    scores = []
    for frame in frames:
        scores.append(
            [
                min(
                    (
                        frame["landmarks"].get(name + "_" + side, {}).get("visibility", 0)
                        if frame["landmarks"].get(name + "_" + side, {}).get("valid")
                        else 0
                    )
                    for name in ("hip", "shoulder", "elbow", "wrist")
                )
                for side in ("L", "R")
            ]
        )
    values = np.asarray(scores)
    window = max(2, round(0.35 * fps))
    current = int(np.argmax(np.sum(values[:window], axis=0)))
    sides = []
    for i, score in enumerate(values):
        if score[current] == 0:
            future = values[i : i + window]
            if (
                len(future) == window
                and not np.any(future[:, current])
                and np.all(future[:, 1 - current] > 0)
            ):
                current = 1 - current
        sides.append(("L", "R")[current])
    return sides


def finite(value: float) -> float | None:
    return round(float(value), 5) if np.isfinite(value) else None


def analyze(raw: dict, options: dict) -> dict:
    if options.get("exercise_id", PROFILE) != PROFILE:
        raise StageError("unsupported_exercise")
    observations = raw["frames"]
    sides = tracking_sides(observations, raw["fps"])
    frames, signal = [], []
    for item, side in zip(observations, sides):
        landmarks = {k: p["xy"] for k, p in item["landmarks"].items() if p["valid"]}
        hip, shoulder, elbow, wrist = [
            landmarks.get(k + "_" + side) for k in ("hip", "shoulder", "elbow", "wrist")
        ]
        torso = math.dist(hip, shoulder) if hip and shoulder else 0
        displacement = (
            (wrist[1] - shoulder[1]) / torso if wrist and torso >= 0.045 * raw["height"] else np.nan
        )
        angle = angle_degrees(shoulder, elbow, wrist)
        if (
            elbow
            and shoulder
            and wrist
            and min(math.dist(elbow, shoulder), math.dist(elbow, wrist)) < 0.018 * raw["height"]
        ):
            angle = None
        camera = item.get("camera_motion", "unknown")
        signal.append(np.nan if camera == "moving" else displacement)
        frames.append(
            {
                "t": item["t"],
                "motion_time_s": item["t"],
                "source_time_s": item["source_time_s"],
                "source_frame": item["source_frame"],
                "side": side,
                "landmarks": landmarks,
                "projected_elbow_deg": None if angle is None else round(angle, 2),
                "quality": (
                    "medium"
                    if angle is not None and np.isfinite(displacement) and camera != "moving"
                    else "low"
                ),
                "tracking": item["tracking"],
                "camera_motion": camera,
                "rep": None,
                "phase": None,
            }
        )
    fps = raw["fps"]
    times = np.array([f["t"] for f in frames])
    smooth = np.full(len(signal), np.nan)
    interpolated = np.zeros(len(signal), dtype=bool)
    detected = []
    for side in ("L", "R"):
        for begin, end in runs(
            (np.asarray(sides) == side) & np.asarray([f["camera_motion"] != "moving" for f in frames])
        ):
            part, filled = normalized_signal(np.asarray(signal[begin:end]), fps)
            smooth[begin:end], interpolated[begin:end] = part, filled
            detected += [
                tuple(begin + i for i in rep) for rep in segment_signal(times[begin:end], part, fps)
            ]
    detected.sort()
    for i, f in enumerate(frames):
        f["progress"] = finite(smooth[i])
        f["interpolated"] = bool(interpolated[i])
    automatic = [[float(times[i]) for i in rep] for rep in detected]
    manual = options.get("repetitions")
    intervals = automatic
    if manual is not None:
        intervals = []
        last_end = 0.0
        for rep in manual:
            start, turn, end = (float(rep[k]) for k in ("start_s", "turn_s", "end_s"))
            if not last_end <= start < turn < end <= times[-1] + 1e-6:
                raise StageError("invalid_segmentation")
            intervals.append([start, turn, end])
            last_end = end
    reps = []
    for index, (start, turn, end) in enumerate(intervals, 1):
        left, right = int(np.searchsorted(times, start)), int(np.searchsorted(times, end, side="right"))
        values = smooth[left:right]
        reps.append(
            {
                "index": index,
                "start_s": start,
                "turn_s": turn,
                "end_s": end,
                "pull_s": round(turn - start, 5),
                "return_s": round(end - turn, 5),
                "duration_s": round(end - start, 5),
                "amplitude_relative": (
                    finite(np.ptp(values[np.isfinite(values)])) if np.isfinite(values).any() else None
                ),
                "provenance": "manual" if manual is not None else "video_timing",
            }
        )
        for frame in frames[left:right]:
            frame["rep"] = index
            frame["phase"] = "pull" if frame["t"] <= turn else "return"
    coverage = sum(f["quality"] == "medium" for f in frames) / len(frames) if frames else 0.0
    summary = {
        "complete_reps": len(reps),
        "coverage": round(coverage, 4),
        "needs_review": coverage < 0.75 or not reps,
        "working_duration_s": round(intervals[-1][-1] - intervals[0][0], 5) if intervals else None,
    }
    for key, source in (
        ("median_pull_s", "pull_s"),
        ("median_return_s", "return_s"),
        ("median_cycle_s", "duration_s"),
    ):
        summary[key] = finite(np.median([r[source] for r in reps])) if reps else None
    warnings = [
        "Угол локтя и относительный ход запястья измерены в плоскости изображения. "
        "Ракурс и движение камеры влияют на результат."
    ]
    if any(f["camera_motion"] == "moving" for f in frames):
        warnings.append(
            "На части кадров движется фон или меняется масштаб. Эти интервалы исключены из автоматической сегментации и 3D."
        )
    if all(f["camera_motion"] == "unknown" for f in frames):
        warnings.append(
            "Недостаточно фоновых ориентиров для автоматической проверки неподвижности камеры."
        )
    if coverage < 0.75:
        warnings.append(
            "На части кадров суставы скрыты или потерян выбранный человек. Проверьте разметку и выбор атлета."
        )
    if not reps:
        warnings.append("Полный цикл тяги не выделен. Проверьте интервал или укажите границы вручную.")
    if options.get("declared_reps") and len(reps) != options["declared_reps"]:
        warnings.append("Количество выделенных циклов отличается от указанного в подходе.")
    uncovered = np.array([f["rep"] is None for f in frames]) & np.isfinite(smooth)
    partial = [
        {"start_s": float(times[a]), "end_s": float(times[b - 1])}
        for a, b in runs(uncovered)
        if b - a >= 0.25 * fps and np.ptp(smooth[a:b]) > 0.4
    ]
    return {
        "schema_version": 1,
        "profile_version": PROFILE_VERSION,
        "exercise_id": PROFILE,
        "fps": fps,
        "width": raw["width"],
        "height": raw["height"],
        "duration_s": raw["duration_s"],
        "frames": frames,
        "repetitions": reps,
        "automatic_boundaries": automatic,
        "possible_incomplete_intervals": partial,
        "summary": summary,
        "limitations": warnings,
        "definitions": {
            "progress": {
                "unit": "relative",
                "provenance": "projected_2d",
                "definition": "Высота запястья относительно плеча, нормированная по длине туловища и диапазону видео.",
            },
            "projected_elbow_deg": {
                "unit": "deg",
                "provenance": "projected_2d",
                "definition": "Внутренний угол плечо–локоть–запястье в плоскости кадра.",
            },
            "phase_duration": {
                "unit": "s",
                "provenance": "manual" if manual is not None else "video_timing",
                "definition": "Разность временных меток на шкале прокси.",
            },
        },
    }


def metrics(output: Path, options: dict) -> None:
    write_json(output / "result.json", analyze(read_json(output / "raw.json"), options))
