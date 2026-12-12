"""Install the private Kinetic reference and its reusable meshes. No archived code is executed."""

import argparse
import base64
import gzip
import io
import json
import math
from pathlib import Path
import re
import statistics
import struct
import subprocess
import tempfile
import zipfile

RIG_ID = "kinetic-pulldown-v1"
MIB = 1024 * 1024
MESHES = {
    "surface",
    "hair",
    "eyes",
    "bottom",
    "bones",
    "muscles",
    "shoes",
    "tower",
    "handle",
    "bench",
}
CREDITS = ("ATTRIBUTION.md", "LICENSE.md", "README.txt", "three.license")


def member(archive, name, limit):
    items = [item for item in archive.infolist() if item.filename == name]
    if len(items) != 1 or items[0].file_size > limit:
        raise ValueError(f"Missing, duplicate or oversized member: {name}")
    return archive.read(items[0])


def embedded(html, prefix):
    match = re.search(re.escape(prefix) + rb"([A-Za-z0-9+/=]+)", html)
    if not match:
        raise ValueError("Missing embedded archive data")
    return base64.b64decode(match[1], validate=True)


def save_json(path, value):
    path.write_text(
        json.dumps(value, ensure_ascii=False, allow_nan=False, separators=(",", ":"))
    )


def product(a, b):
    # Both matrices are column-major as in glTF and WebGL.
    return [
        sum(a[k * 4 + row] * b[col * 4 + k] for k in range(4))
        for col in range(4)
        for row in range(4)
    ]


def local_transform(joint):
    x, y, z, w = joint["rotation"]
    sx, sy, sz = joint["scale"]
    return [
        (1 - 2 * y * y - 2 * z * z) * sx,
        (2 * x * y + 2 * w * z) * sx,
        (2 * x * z - 2 * w * y) * sx,
        0,
        (2 * x * y - 2 * w * z) * sy,
        (1 - 2 * x * x - 2 * z * z) * sy,
        (2 * y * z + 2 * w * x) * sy,
        0,
        (2 * x * z + 2 * w * y) * sz,
        (2 * y * z - 2 * w * x) * sz,
        (1 - 2 * x * x - 2 * y * y) * sz,
        0,
        *joint["translation"],
        1,
    ]


def read_rig(glb, first_palette):
    if glb[:4] != b"glTF" or struct.unpack_from("<II", glb, 4) != (2, len(glb)):
        raise ValueError("Invalid source GLB")
    size, kind = struct.unpack_from("<I4s", glb, 12)
    if kind != b"JSON" or glb[24 + size : 28 + size] != b"BIN\0":
        raise ValueError("Missing GLB chunks")
    doc = json.loads(glb[20 : 20 + size])
    (skin,) = doc["skins"]
    ids = skin["joints"]
    if len(ids) != 56 or len(first_palette) != len(ids) * 64:
        raise ValueError("Incompatible Kinetic rig")
    accessor = doc["accessors"][skin["inverseBindMatrices"]]
    if (accessor["componentType"], accessor["type"], accessor["count"]) != (
        5126,
        "MAT4",
        len(ids),
    ):
        raise ValueError("Unsupported inverse bind matrices")
    view = doc["bufferViews"][accessor["bufferView"]]
    offset = 28 + size + view.get("byteOffset", 0) + accessor.get("byteOffset", 0)
    stride = view.get("byteStride", 64)
    parents = {
        child: i
        for i, node in enumerate(doc["nodes"])
        for child in node.get("children", [])
    }
    palettes = list(struct.iter_unpack("<16f", first_palette))
    joints, world, order = [], [], []
    for i, node_index in enumerate(ids):
        node = doc["nodes"][node_index]
        parent_node = parents.get(node_index)
        parent = ids.index(parent_node) if parent_node in ids else None
        joint = {
            "name": node["name"],
            "parent": parent,
            "translation": node.get("translation", [0, 0, 0]),
            "rotation": node.get("rotation", [0, 0, 0, 1]),
            "scale": node.get("scale", [1, 1, 1]),
            "inverse_bind": list(struct.unpack_from("<16f", glb, offset + i * stride)),
        }
        local = local_transform(joint)
        world.append(product(world[parent], local) if parent is not None else local)
        matrix = product(world[-1], joint["inverse_bind"])
        # Studio interleaves left/right bones. Prove the permutation from bind transforms
        # rather than assuming GLB joint indices also index the Studio weights.
        matches = [
            j
            for j, p in enumerate(palettes)
            if max(abs(x - y) for x, y in zip(p, matrix)) < 1e-5
        ]
        if len(matches) != 1 or matches[0] in order:
            raise ValueError("Skin matrices do not match the candidate rest pose")
        order.append(matches[0])
        joints.append(joint)
    return joints, order


def unpack_meshes(data, descriptors, order, assets, rig_bytes):
    if set(descriptors) != MESHES:
        raise ValueError("Unexpected mesh names")
    reverse = bytes(order.index(i) if i < len(order) else 0 for i in range(256))
    meshes = {}
    for name, fields in descriptors.items():
        dest = bytearray()
        layout = {}
        if set(fields) != {"pos", "nor", "wt", "ix", "matid", "f"}:
            raise ValueError("Unexpected mesh attributes")
        vertices = fields["pos"][1] // 3
        for key, (offset, count, width, kind) in fields.items():
            expected = {
                "pos": (3, "f"),
                "nor": (3, "f"),
                "wt": (4, "f"),
                "ix": (4, "B"),
                "matid": (1, "B"),
                "f": (1, "i"),
            }[key]
            size = 1 if kind == "B" else 4
            if (
                (width, kind) != expected
                or offset < rig_bytes
                or count <= 0
                or offset + count * size > len(data)
            ):
                raise ValueError("Invalid mesh range")
            if key != "f" and count != vertices * width:
                raise ValueError("Attribute size mismatch")
            source = data[offset : offset + count * size]
            if key == "ix":
                if max(source) >= len(order):
                    raise ValueError("Vertex joint outside rig")
                source = source.translate(reverse)
            if (
                key == "f"
                and max(u for u, in struct.iter_unpack("<I", source)) >= vertices
            ):
                raise ValueError("Mesh index out of bounds")
            if kind == "f" and not all(
                math.isfinite(x) for x, in struct.iter_unpack("<f", source)
            ):
                raise ValueError("Non-finite mesh attribute")
            dest.extend(bytes((-len(dest)) % size))
            layout[key] = [len(dest), count, width, kind]
            dest.extend(source)
        (assets / f"{name}.bin").write_bytes(dest)
        meshes[name] = layout
    return meshes


def adapt(legacy):
    source, items = legacy["source"], legacy["frames"]
    # The reference supplies manual spline intervals in its methods; these are
    # annotations on that clip, never segmentation thresholds for a new upload.
    manual_intervals = [
        (int(start), int(end))
        for start, end in re.findall(r"(\d+)[–-](\d+)", legacy["methods"]["progress"])
    ]
    frames = []
    for item in items:
        side, quality = item["image_side"], item["image_quality"]
        keys = [f"{name}_{side}" for name in ("shoulder", "elbow", "wrist", "hip")]
        points = item["near_side_shoulder_elbow_wrist_hip_px"] or [None] * 4
        visibility = item["mediapipe_visibility"] or [None] * 4
        frames.append(
            {
                "t": item["t_animation_s"],
                "source_time_s": item["t_source_s"],
                "source_frame": item["source_frame"],
                "quality": quality,
                "side": side,
                "landmarks": dict(zip(keys, points)),
                "visibility": dict(zip(keys, visibility)),
                "projected_elbow_deg": item["projected_elbow_deg"],
                "progress": item["progress_down_0_to_1"],
                "progress_provenance": (
                    "manual"
                    if any(
                        lo <= item["source_frame"] <= hi for lo, hi in manual_intervals
                    )
                    else "projected_2d"
                ),
                "model_elbow_deg": item["model_elbow_deg"],
                "model_upper_arm_to_torso_deg": item["model_upper_arm_to_torso_deg"],
                "rep": item["rep"],
                "phase": item["phase"],
            }
        )
    if (
        not frames
        or frames[0]["t"] != 0
        or any(a["t"] >= b["t"] for a, b in zip(frames, frames[1:]))
    ):
        raise ValueError("Non-monotonic reference timeline")
    times = {f["source_frame"]: f["t"] for f in frames}
    repetitions = []
    for rep in legacy["repetitions"]:
        a, b, c = (times[rep[k]] for k in ("start_frame", "bottom_frame", "end_frame"))
        if not a < b < c:
            raise ValueError("Inconsistent repetition boundaries")
        repetitions.append(
            {
                "index": rep["rep"],
                "start_s": a,
                "turn_s": b,
                "end_s": c,
                "duration_s": round(c - a, 5),
                "pull_s": round(b - a, 5),
                "return_s": round(c - b, 5),
                "provenance": "video_timing",
            }
        )
    duration = frames[-1]["t"]
    summary = {
        "repetitions": len(repetitions),
        "elapsed_s": duration,
        "median_pull_s": statistics.median(r["pull_s"] for r in repetitions),
        "median_return_s": statistics.median(r["return_s"] for r in repetitions),
        "median_cycle_s": statistics.median(r["duration_s"] for r in repetitions),
    }
    return {
        "schema_version": 1,
        "exercise_id": "lat_pulldown_wide",
        "width": source["width"],
        "height": source["height"],
        "fps": source["fps"],
        "duration_s": duration,
        "source_offset_s": frames[0]["source_time_s"],
        "frames": frames,
        "repetitions": repetitions,
        "summary": summary,
        "methods": legacy["methods"],
        "limitations": [
            "Интервалы с окклюзиями и движением камеры частично размечены вручную.",
            "В 3D руки зеркальны, таз и ноги фиксированы. Глубина и траектория грифа оценочные.",
        ],
    }


def build(archive, reference, assets):
    html = member(archive, "Kinetic_Studio.html", 40 * MIB)
    video = embedded(html, b'const vURL=URL.createObjectURL(new Blob([bytes("')
    if video[4:8] != b"ftyp":
        raise ValueError("Embedded clip is not MP4")
    (reference / "proxy.mp4").write_bytes(video)
    meta = subprocess.check_output(
        [
            "ffprobe",
            "-v",
            "error",
            "-select_streams",
            "v:0",
            "-show_entries",
            "stream=codec_name,width,height,nb_frames",
            "-of",
            "json",
            str(reference / "proxy.mp4"),
        ],
        timeout=30,
    )
    (stream,) = json.loads(meta)["streams"]
    legacy = json.loads(member(archive, "Kinetic_Motion.json", 10 * MIB))
    result = adapt(legacy)
    frames = result["frames"]
    if (
        stream["codec_name"],
        stream["width"],
        stream["height"],
        int(stream["nb_frames"]),
    ) != ("h264", result["width"], result["height"], len(frames)):
        raise ValueError("Reference clip and timeline disagree")
    cfg = json.JSONDecoder().raw_decode(
        html.split(b"const cfg=", 1)[1].split(b";", 1)[0].decode()
    )[0]
    with gzip.GzipFile(
        fileobj=io.BytesIO(embedded(html, b"new Blob([bytes('"))
    ) as zipped:
        data = zipped.read(64 * MIB + 1)
    if len(data) > 64 * MIB:
        raise ValueError("Unpacked geometry exceeds limit")
    stride = 56 * 64
    rig_bytes = cfg["rigsize"] * 4
    if rig_bytes != len(frames) * stride or len(data) < rig_bytes:
        raise ValueError("Rig and video frame counts disagree")
    joints, order = read_rig(
        member(archive, "Kinetic_Pulldown.glb", 16 * MIB), data[:stride]
    )
    if not all(
        math.isfinite(v)
        for v, in struct.iter_unpack("<f", memoryview(data)[:rig_bytes])
    ):
        raise ValueError("Invalid motion transform")
    with (reference / "rig.bin").open("wb") as file:
        for i in range(len(frames)):
            start = i * stride
            file.write(
                b"".join(data[start + j * 64 : start + (j + 1) * 64] for j in order)
            )
    meshes = unpack_meshes(data, cfg["mesh"], order, assets, rig_bytes)
    save_json(
        assets / "rig-manifest.json",
        {
            "version": 1,
            "rig_id": RIG_ID,
            "joints": joints,
            "meshes": meshes,
            "coordinates": "right-handed, Y up, metres; +X is athlete left, +Z forward",
        },
    )
    bar_trail = [f["model_xyz_m"]["bar_center"] for f in legacy["frames"]]
    save_json(
        reference / "motion.json",
        {
            "format": "mat4-f32le",
            "rig_id": RIG_ID,
            "file": "rig.bin",
            "joint_count": len(joints),
            "times": [f["t"] for f in frames],
            "valid": [True] * len(frames),
            "trail": bar_trail,
            "provenance": "estimated_3d",
        },
    )
    save_json(reference / "result.json", result)
    for name in CREDITS:
        (assets / name).write_bytes(member(archive, "Credits/" + name, MIB))
    (assets / "CHANGES.txt").write_text(
        "Kinetic Studio to FitLog: separated geometry and animation, "
        "remapped joint indices to glTF order, preserved original vertex positions, normals, "
        "skin weights and faces. Derived anatomical meshes bones.bin and muscles.bin remain "
        "licensed under CC BY-SA 4.0: https://creativecommons.org/licenses/by-sa/4.0/\n"
        "See ATTRIBUTION.md, LICENSE.md and README.txt for original credits and source links.\n"
    )


def import_project(archive_path, destination):
    destination = Path(destination)
    if destination.exists():
        raise ValueError(
            "Choose a new private destination; existing files are preserved"
        )
    destination.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=destination.parent) as temp:
        staging = Path(temp) / "pack"
        staging.mkdir(mode=0o700)
        reference, assets = staging / "reference", staging / "assets"
        reference.mkdir(mode=0o700)
        assets.mkdir(mode=0o700)
        with zipfile.ZipFile(archive_path) as archive:
            build(archive, reference, assets)
        staging.rename(destination)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archive", type=Path)
    parser.add_argument("destination", type=Path)
    args = parser.parse_args()
    import_project(args.archive, args.destination)
