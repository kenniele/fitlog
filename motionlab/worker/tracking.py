"""One resident CPU model. Subject identity is scoped to one clip."""

import hashlib
import math
import os
from collections.abc import Callable
from pathlib import Path

import cv2
import numpy as np

from .media import StageError, read_json, write_json

MODEL_SHA256 = "5134a3aad27a58b93da0088d431f366da362b44e3ccfbe3462b3827a839011b1"
LANDMARKS = {
    "shoulder_L": 11,
    "shoulder_R": 12,
    "elbow_L": 13,
    "elbow_R": 14,
    "wrist_L": 15,
    "wrist_R": 16,
    "hip_L": 23,
    "hip_R": 24,
}


class SubjectLock:
    def __init__(self, selection: tuple[float, float] | None):
        self.selection = selection
        self.last = None
        self.last_time = 0.0
        self.ambiguous = False

    def choose(self, subjects: list[tuple[float, float, float]], time_s: float) -> int | None:
        if not subjects or self.ambiguous:
            return None
        if self.last is None:
            if len(subjects) == 1 and self.selection is None:
                index = 0
            elif self.selection is None:
                self.ambiguous = True
                return None
            else:
                distances = [math.dist(self.selection, subject[:2]) for subject in subjects]
                index = min(range(len(subjects)), key=distances.__getitem__)
                ordered = sorted(distances)
                if (
                    distances[index] > max(0.10, subjects[index][2] * 0.95)
                    or len(ordered) > 1
                    and ordered[1] - ordered[0] < 0.05
                ):
                    return None
        else:
            if time_s - self.last_time > 0.75:
                return None
            distances = [math.dist(subject[:2], self.last[:2]) for subject in subjects]
            index = min(range(len(subjects)), key=distances.__getitem__)
            ordered = sorted(distances)
            if (
                distances[index] > min(0.14, max(0.055, self.last[2] * 0.42))
                or not 0.55 <= subjects[index][2] / self.last[2] <= 1.8
                or len(ordered) > 1
                and ordered[1] - ordered[0] < 0.035
            ):
                return None
        self.last = subjects[index]
        self.last_time = time_s
        return index


def unavailable_reason(point) -> str | None:
    if point.x is None or point.y is None or not all(math.isfinite(n) for n in (point.x, point.y)):
        return "missing_coordinates"
    if not (0 <= point.x <= 1 and 0 <= point.y <= 1):
        return "outside_frame"
    if point.presence is None or not math.isfinite(point.presence) or point.presence < 0.55:
        return "low_presence"
    if point.visibility is None or not math.isfinite(point.visibility) or point.visibility < 0.55:
        return "low_visibility"
    return None


def visible(point) -> bool:
    return unavailable_reason(point) is None


def raw_point(p, w, width: int, height: int) -> dict:
    reason = unavailable_reason(p)
    coords = [w.x, w.y, w.z]
    return {
        "xy": (
            None if reason == "missing_coordinates" else [round(p.x * width, 3), round(p.y * height, 3)]
        ),
        "world_xyz": (
            [round(n, 6) for n in coords]
            if all(n is not None and math.isfinite(n) for n in coords)
            else None
        ),
        "presence": (
            round(p.presence, 4) if p.presence is not None and math.isfinite(p.presence) else None
        ),
        "visibility": (
            round(p.visibility, 4) if p.visibility is not None and math.isfinite(p.visibility) else None
        ),
        "valid": reason is None,
        "reason": reason,
    }


def signature(points) -> tuple[float, float, float] | None:
    shoulders = [points[i] for i in [11, 12] if visible(points[i])]
    hips = [points[i] for i in [23, 24] if visible(points[i])]
    if not shoulders or not hips:
        return None
    shoulder = tuple(sum(getattr(p, k) for p in shoulders) / len(shoulders) for k in ("x", "y"))
    hip = tuple(sum(getattr(p, k) for p in hips) / len(hips) for k in ("x", "y"))
    size = math.dist(shoulder, hip)
    if size < 0.045:
        return None
    return ((shoulder[0] + hip[0]) / 2, (shoulder[1] + hip[1]) / 2, size)


class CameraMotion:
    """Check background motion between thumbnails with distributed RANSAC inliers."""

    def __init__(self):
        self.previous = None
        self.mask = None
        self.time = -1.0
        self.state = "unknown"

    def update(self, image: np.ndarray, poses: list, time_s: float) -> str:
        if time_s - self.time < 0.29:
            return self.state
        h, w = image.shape[:2]
        size = (max(12, round(248 * w / max(w, h))), max(12, round(248 * h / max(w, h))))
        gray = cv2.resize(cv2.cvtColor(image, cv2.COLOR_BGR2GRAY), size, interpolation=cv2.INTER_AREA)
        mask = np.full(gray.shape, 255, dtype=np.uint8)
        for points in poses:
            xs = [p.x * size[0] for p in points if visible(p)]
            ys = [p.y * size[1] for p in points if visible(p)]
            if xs:
                cv2.rectangle(
                    mask,
                    (int(min(xs)) - 6, int(min(ys)) - 6),
                    (int(max(xs)) + 6, int(max(ys)) + 6),
                    0,
                    -1,
                )
        self.state = "unknown"
        if self.previous is not None:
            corners = cv2.goodFeaturesToTrack(self.previous, 100, 0.012, 5, mask=self.mask)
            if corners is not None and len(corners) >= 12:
                new, ok, _ = cv2.calcOpticalFlowPyrLK(self.previous, gray, corners, None)
                if new is not None:
                    src = corners[ok.ravel() == 1, 0, :]
                    dst = new[ok.ravel() == 1, 0, :]
                    x = np.clip(np.rint(dst[:, 0]).astype(int), 0, size[0] - 1)
                    y = np.clip(np.rint(dst[:, 1]).astype(int), 0, size[1] - 1)
                    keep = mask[y, x] != 0
                    src, dst = src[keep], dst[keep]
                    if len(src) >= 12:
                        affine, inliers = cv2.estimateAffinePartial2D(src, dst, ransacReprojThreshold=1.5)
                        if affine is not None and inliers is not None:
                            consistent = src[inliers.ravel() == 1]
                            quadrants = {(x > size[0] / 2, y > size[1] / 2) for x, y in consistent}
                            if len(quadrants) >= 3 and len(consistent) >= max(10, 0.7 * len(src)):
                                center = np.array(size) * 0.5
                                shift = np.linalg.norm(
                                    affine[:, :2] @ center + affine[:, 2] - center
                                ) / max(size)
                                zoom = np.linalg.norm(affine[:, 0])
                                rotation = abs(math.atan2(affine[1, 0], affine[0, 0]))
                                self.state = (
                                    "moving"
                                    if shift > 0.03 or abs(1 - zoom) > 0.04 or rotation > 0.05
                                    else "stable"
                                )
        self.previous, self.mask, self.time = gray, mask, time_s
        return self.state


class PoseEstimator:
    def __init__(self):
        import mediapipe as mp
        from mediapipe.tasks.python import vision

        path = Path(os.getenv("MOTION_LAB_MODEL", "/opt/fitlog/models/pose_landmarker_full.task"))
        if not path.is_file() or hashlib.sha256(path.read_bytes()).hexdigest() != MODEL_SHA256:
            raise StageError("pose_model_unavailable")
        self.mp = mp
        self.model = vision.PoseLandmarker.create_from_options(
            vision.PoseLandmarkerOptions(
                base_options=mp.tasks.BaseOptions(
                    model_asset_path=str(path), delegate=mp.tasks.BaseOptions.Delegate.CPU
                ),
                running_mode=vision.RunningMode.IMAGE,
                num_poses=3,
                min_pose_detection_confidence=0.45,
                min_pose_presence_confidence=0.45,
            )
        )

    def close(self):
        self.model.close()

    def process(self, output: Path, options: dict, progress: Callable[[int], None]) -> None:
        timeline = read_json(output / "timeline.json")
        width, height = timeline["width"], timeline["height"]
        fps = int(options.get("inference_fps") or os.getenv("MOTION_LAB_FPS", "15"))
        if fps not in (15, 30):
            raise StageError("invalid_inference_fps")
        selection = None
        if options.get("athlete_x") is not None or options.get("athlete_y") is not None:
            try:
                selection = float(options["athlete_x"]), float(options["athlete_y"])
                if not all(0 <= n <= 1 for n in selection):
                    raise ValueError()
            except (TypeError, KeyError, ValueError) as exc:
                raise StageError("invalid_athlete_selection") from exc
        lock = SubjectLock(selection)
        camera = CameraMotion()
        frames = []
        capture = cv2.VideoCapture(str(output / "proxy.mp4"))
        try:
            total = len(timeline["source_frames"])
            for index in range(total):
                if not capture.grab():
                    raise StageError("incomplete_proxy_decode")
                if index % (30 // fps):
                    continue
                ok, image = capture.retrieve()
                if not ok:
                    raise StageError("incomplete_proxy_decode")
                if max(width, height) > 640:
                    image = cv2.resize(
                        image,
                        (
                            round(width * 640 / max(width, height)),
                            round(height * 640 / max(width, height)),
                        ),
                        interpolation=cv2.INTER_AREA,
                    )
                rgb = cv2.cvtColor(image, cv2.COLOR_BGR2RGB)
                result = self.model.detect(self.mp.Image(image_format=self.mp.ImageFormat.SRGB, data=rgb))
                camera_state = camera.update(image, result.pose_landmarks, index / 30)
                candidates, signatures = [], []
                for i, points in enumerate(result.pose_landmarks):
                    sig = signature(points)
                    if sig:
                        candidates.append(i)
                        signatures.append(sig)
                selected = lock.choose(signatures, index / 30)
                landmarks = {}
                if selected is not None:
                    person = candidates[selected]
                    points = result.pose_landmarks[person]
                    world = result.pose_world_landmarks[person]
                    for name, joint in LANDMARKS.items():
                        p = points[joint]
                        w = world[joint]
                        landmarks[name] = raw_point(p, w, width, height)
                frames.append(
                    {
                        "t": index / 30,
                        "source_time_s": timeline["source_pts_s"][index],
                        "source_frame": timeline["source_frames"][index],
                        "landmarks": landmarks,
                        "camera_motion": camera_state,
                        "tracking": (
                            "selected"
                            if selected is not None
                            else "ambiguous_or_lost" if candidates else "missing"
                        ),
                    }
                )
                if len(frames) % fps == 0:
                    progress(int((index + 1) * 100 / total))
        finally:
            capture.release()
        write_json(
            output / "raw.json",
            {
                "schema_version": 1,
                "model": "mediapipe-full-v1",
                "fps": fps,
                "width": width,
                "height": height,
                "duration_s": timeline["duration_s"],
                "frames": frames,
            },
        )
