"""Reconstruct constrained arm motion from fresh estimated landmarks on a static rig."""

import os
from pathlib import Path

import numpy as np
from scipy.spatial.transform import Rotation

from .media import StageError, read_json, write_json

RIG_ID = "kinetic-pulldown-v1"


def unit(vector: np.ndarray) -> np.ndarray:
    length = np.linalg.norm(vector)
    if length <= 1e-8:
        raise ValueError("degenerate_direction")
    return vector / length


def aim_rotation(source: np.ndarray, target: np.ndarray) -> np.ndarray:
    a, b = unit(source), unit(target)
    axis = np.cross(a, b)
    sine, cosine = np.linalg.norm(axis), np.clip(a @ b, -1, 1)
    if sine < 1e-8:
        if cosine > 0:
            return np.eye(3)
        axis = unit(np.cross(a, np.eye(3)[np.argmin(np.abs(a))]))
        return Rotation.from_rotvec(np.pi * axis).as_matrix()
    return Rotation.from_rotvec(axis / sine * np.arctan2(sine, cosine)).as_matrix()


def arm_directions(landmarks: dict, side: str):
    def world(joint):
        p = landmarks.get(joint, {})
        return np.asarray(p["world_xyz"]) if p.get("valid") and p.get("world_xyz") is not None else None

    left, right = world("shoulder_L"), world("shoulder_R")
    shoulder, elbow, wrist, hip = [world(f"{j}_{side}") for j in ("shoulder", "elbow", "wrist", "hip")]
    if any(p is None for p in (left, right, shoulder, elbow, wrist, hip)):
        return None
    try:
        # Match landmark names to the rig's .L/.R nodes; remove camera yaw/roll.
        lateral = unit(left - right)
        torso = shoulder - hip
        vertical = unit(torso - lateral * float(torso @ lateral))
        basis = np.stack((lateral, vertical, np.cross(lateral, vertical)))
        return np.stack((basis @ unit(elbow - shoulder), basis @ unit(wrist - elbow)))
    except ValueError:
        return None


def local_tracks(world: np.ndarray, parents: np.ndarray) -> np.ndarray:
    # Parent -1 selects the appended identity for each scene root. glTF uses
    # column vectors, TRS order and (x,y,z,w) quaternions.
    parent_world = np.concatenate((world, np.eye(4)[None, ...]))[parents]
    local = np.linalg.solve(parent_world, world)
    linear = local[:, :3, :3]
    scale = np.linalg.norm(linear, axis=1)
    if np.any(scale < 1e-8):
        raise StageError("singular_rig_transform")
    rotation = Rotation.from_matrix(linear / scale[:, None, :]).as_quat()
    return np.concatenate((local[:, :3, 3], rotation, scale), axis=1)


class PulldownRig:
    def __init__(self, manifest: dict):
        if manifest.get("rig_id") != RIG_ID or len(manifest["joints"]) != 56:
            raise StageError("incompatible_rig")
        self.joints = manifest["joints"]
        self.indices = {j["name"]: i for i, j in enumerate(self.joints)}
        self.rest = np.repeat(np.eye(4)[None, ...], len(self.joints), axis=0)
        self.parents = np.array([j["parent"] if j["parent"] is not None else -1 for j in self.joints])
        for i, joint in enumerate(self.joints):
            local = np.eye(4)
            local[:3, :3] = Rotation.from_quat(joint["rotation"]).as_matrix() @ np.diag(joint["scale"])
            local[:3, 3] = joint["translation"]
            parent = joint["parent"]
            if parent is not None and not 0 <= parent < i:
                raise StageError("incompatible_rig")
            self.rest[i] = local if parent is None else self.rest[parent] @ local
        self.local = [
            g if j["parent"] is None else np.linalg.solve(self.rest[j["parent"]], g)
            for j, g in zip(self.joints, self.rest)
        ]

    def arm_indices(self, side):
        return [
            self.indices[name + "." + side]
            for name in ("upperarm01", "lowerarm01", "lowerarm02", "wrist")
        ]

    def solve(self, directions: np.ndarray, side: str):
        si, ei, _, wi = self.arm_indices(side)
        shoulder, elbow, wrist = self.rest[[si, ei, wi], :3, 3]
        upper_length, lower_length = np.linalg.norm(elbow - shoulder), np.linalg.norm(wrist - elbow)
        # Keep grip width fixed on a horizontal bar. Clamp reach to rigid limb
        # lengths, then solve the elbow in the plane selected by the observation.
        measured = directions[0] * upper_length + directions[1] * lower_length
        reach = upper_length + lower_length - 0.001
        dx = wrist[0] - shoulder[0]
        yz = measured[1:]
        yz = yz * min(1.0, np.sqrt(max(0, reach**2 - dx**2)) / max(1e-8, np.linalg.norm(yz)))
        offset = np.r_[dx, yz]
        distance, axis = np.linalg.norm(offset), unit(offset)
        along = (upper_length**2 - lower_length**2 + distance**2) / (2 * distance)
        pole = directions[0] - axis * (directions[0] @ axis)
        if np.linalg.norm(pole) < 0.02:
            lateral = np.array([np.sign(dx), 0.0, 0.0])
            pole = lateral - axis * (lateral @ axis)
        # Keep the near elbow outside the seated torso. The pole can rotate
        # around the shoulder–hand axis without changing grip or bone lengths.
        radius = np.sqrt(max(0, upper_length**2 - along**2))
        pole = unit(pole)
        outward = np.array([np.sign(dx), 0.0, 0.0])
        circle_out = outward - axis * (axis @ outward)
        amplitude = radius * np.linalg.norm(circle_out)
        if amplitude > 1e-6:
            circle_out = unit(circle_out)
            outward_cos = float(np.clip(pole @ circle_out, -1.0, 1.0))
            clearance = 0.16 * upper_length if yz[0] < 0 else 0.0
            required_cos = (clearance - (axis @ outward) * along) / amplitude
            if required_cos > 1.001:
                raise ValueError("unreachable_wide_grip")
            if required_cos > outward_cos:
                required_cos = np.clip(required_cos, -1, 1)
                tangent = pole - circle_out * outward_cos
                if np.linalg.norm(tangent) < 1e-6:
                    tangent = np.cross(axis, circle_out)
                pole = circle_out * required_cos + unit(tangent) * np.sqrt(1 - required_cos**2)
        upper = axis * along + pole * radius
        return shoulder + upper, shoulder + offset

    def matrices(self, directions: np.ndarray, side: str):
        target_elbow, target_wrist = self.solve(directions, side)
        global_pose = self.rest.copy()
        changed = {}
        for arm in ("L", "R"):
            mirror = np.array([1.0, 1.0, 1.0]) if arm == side else np.array([-1.0, 1.0, 1.0])
            elbow, wrist = target_elbow * mirror, target_wrist * mirror
            shoulder_i, elbow_i, forearm_i, wrist_i = self.arm_indices(arm)
            rs, re, rw = self.rest[[shoulder_i, elbow_i, wrist_i], :3, 3]
            shoulder_rot = aim_rotation(re - rs, elbow - rs)
            forearm_rot = aim_rotation(rw - re, wrist - elbow)
            for i, origin, destination, rotation in (
                (shoulder_i, rs, rs, shoulder_rot),
                (elbow_i, re, elbow, forearm_rot),
                (forearm_i, re, elbow, forearm_rot),
                (wrist_i, rw, wrist, np.eye(3)),
            ):
                transform = self.rest[i].copy()
                transform[:3, :3] = rotation @ transform[:3, :3]
                transform[:3, 3] = destination + rotation @ (transform[:3, 3] - origin)
                changed[i] = transform
        shift = target_wrist - self.rest[self.arm_indices(side)[-1], :3, 3]
        bar_i, cable_i, stack_i = [self.indices[x] for x in ("Bar", "Cable", "Stack")]
        for i in (bar_i, cable_i, stack_i):
            changed[i] = self.rest[i].copy()
        changed[bar_i][:3, 3] += shift
        changed[stack_i][1, 3] += max(0.0, -shift[1]) * 0.5
        cable = changed[cable_i]
        anchor = cable[:3, 3] + cable[:3, 1]
        cable[:3, 3] = changed[bar_i][:3, 3]
        delta = anchor - cable[:3, 3]
        rotation = aim_rotation(cable[:3, 1], delta)
        cable[:3, :3] = rotation @ cable[:3, :3]
        cable[:3, 1] = delta
        for i, j in enumerate(self.joints):
            if i in changed:
                global_pose[i] = changed[i]
            elif j["parent"] is not None:
                global_pose[i] = global_pose[j["parent"]] @ self.local[i]
        return global_pose, changed[bar_i][:3, 3]


def retarget(output: Path, assets: Path) -> int:
    path = assets / "rig-manifest.json"
    if not path.is_file():
        raise StageError("rig_assets_unavailable")
    rig = PulldownRig(read_json(path))
    raw, result = read_json(output / "raw.json"), read_json(output / "result.json")
    valid, trail, times = [], [], []
    last, last_side = None, None
    temp = output / "rig.tmp.bin"
    rest_tracks = local_tracks(rig.rest, rig.parents)
    previous_quat = rest_tracks[:, 3:7]
    with temp.open("wb") as file:
        for raw_frame, frame in zip(raw["frames"], result["frames"], strict=True):
            side = frame["side"]
            directions = (
                None
                if frame.get("camera_motion") == "moving"
                else arm_directions(raw_frame["landmarks"], side)
            )
            matrices = rig.rest
            bar = None
            if directions is not None:
                if last is not None and last_side == side:
                    # Reject a one-sample direction reversal, as on a swapped limb.
                    if np.any(np.sum(last * directions, axis=1) < -0.3):
                        directions = None
                    else:
                        blend = 1.0 - np.exp(-1 / (0.045 * raw["fps"]))
                        directions = np.stack(
                            [unit(v) for v in (1.0 - blend) * last + blend * directions]
                        )
                if directions is not None:
                    try:
                        matrices, bar = rig.matrices(directions, side)
                    except ValueError:
                        directions = None
            valid.append(directions is not None)
            trail.append([round(float(x), 5) for x in bar] if bar is not None else None)
            times.append(frame["t"])
            last, last_side = directions, side
            if not np.all(np.isfinite(matrices)):
                raise StageError("invalid_motion_matrices")
            tracks = local_tracks(matrices, rig.parents) if directions is not None else rest_tracks.copy()
            quaternions = tracks[:, 3:7]
            quaternions[np.sum(quaternions * previous_quat, axis=1) < 0] *= -1
            previous_quat = quaternions.copy()
            file.write(np.ascontiguousarray(tracks, dtype="<f4").tobytes())
    if not any(valid):
        temp.unlink()
        raise StageError("insufficient_3d_observations")
    os.replace(temp, output / "rig.bin")
    write_json(
        output / "motion.json",
        {
            "format": "local-trs-f32le",
            "rig_id": RIG_ID,
            "joint_count": len(rig.joints),
            "times": times,
            "valid": valid,
            "file": "rig.bin",
            "trail": trail,
            "mapping_version": "pulldown-arm-ik-v1",
            "provenance": "estimated_3d",
            "limitations": [
                "Симметричный хват и движение второй руки восстановлены моделью.",
                "Таз, ноги и туловище используют статическую позу рига. Положение грифа и тренажёра оценочное.",
            ],
        },
    )
    return sum(valid)
