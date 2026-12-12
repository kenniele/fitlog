"""Private H.264 playback proxy with an explicit proxy-frame ↔ input-PTS map."""

import bisect
import json
import math
import os
import subprocess
from fractions import Fraction
from pathlib import Path


class StageError(ValueError):
    def __init__(self, code: str):
        super().__init__(code)
        self.code = code


def write_json(path: Path, value: object) -> None:
    temporary = path.with_suffix(path.suffix + ".tmp")
    with temporary.open("w", encoding="utf-8") as file:
        json.dump(value, file, ensure_ascii=False, allow_nan=False, separators=(",", ":"))
    temporary.replace(path)


def read_json(path: Path) -> dict:
    return json.loads(path.read_text(encoding="utf-8"))


def probe(path: Path, *entries: str) -> dict:
    command = [
        "ffprobe",
        "-v",
        "error",
        "-protocol_whitelist",
        "file",
        "-format_whitelist",
        "mov",
        "-threads",
        "2",
        "-select_streams",
        "v:0",
        *entries,
        "-of",
        "json",
        str(path),
    ]
    try:
        proc = subprocess.run(command, capture_output=True, timeout=90, check=True)
        return json.loads(proc.stdout)
    except (subprocess.SubprocessError, ValueError) as exc:
        raise StageError("invalid_video") from exc


def source_mapping(pts: list[float], times: list[float], origin: float) -> list[int]:
    # The proxy uses fps:round=up. A source sample appears on the first CFR tick
    # at or after its timestamp, and remains visible until its successor.
    return [max(0, bisect.bisect_right(pts, origin + t + 1e-7) - 1) for t in times]


def write_preview(proxy: Path, destination: Path) -> None:
    import cv2

    capture = cv2.VideoCapture(str(proxy))
    try:
        ok, image = capture.read()
        if not ok:
            raise StageError("incomplete_proxy_decode")
    finally:
        capture.release()
    height, width = image.shape[:2]
    factor = min(1.0, 320 / max(width, height))
    size = (max(1, round(width * factor)), max(1, round(height * factor)))
    thumbnail = cv2.resize(image, size, interpolation=cv2.INTER_AREA)
    ok, jpeg = cv2.imencode(".jpg", thumbnail, [cv2.IMWRITE_JPEG_QUALITY, 78])
    if not ok:
        raise StageError("preview_encoding_failed")
    temporary = destination.with_suffix(".tmp.jpg")
    temporary.write_bytes(jpeg.tobytes())
    temporary.replace(destination)


def normalize(path: Path, output: Path, options: dict) -> None:
    if not path.is_file() or path.stat().st_size > int(os.getenv("MOTION_LAB_MAX_BYTES", 250 * 1024**2)):
        raise StageError("video_size_limit")
    meta = probe(
        path,
        "-show_entries",
        "stream=codec_name,width,height,time_base,nb_frames,duration,sample_aspect_ratio:"
        "stream_side_data=rotation:stream_tags=rotate:format=duration",
    )
    if len(meta.get("streams", [])) != 1:
        raise StageError("missing_video_stream")
    stream = meta["streams"][0]
    duration = float(meta["format"].get("duration", 0))
    limit = float(os.getenv("MOTION_LAB_MAX_SECONDS", 120))
    if not math.isfinite(duration) or not 0 < duration <= limit:
        raise StageError("video_duration_limit")
    if stream.get("codec_name") not in {"h264", "hevc"}:
        raise StageError("unsupported_video_codec")
    width, height = stream["width"], stream["height"]
    if min(width, height) < 16 or max(width, height) > 4096 or width * height > 4096 * 2160:
        raise StageError("unsupported_video_dimensions")
    sample_limit = int(limit * 240)
    count = int(stream.get("nb_frames", 0))
    if count > sample_limit:
        raise StageError("source_frame_limit")
    samples = probe(
        path, "-read_intervals", f"%+#{sample_limit + 1}", "-show_entries", "frame=best_effort_timestamp"
    )
    clock = Fraction(stream["time_base"])
    pts = [float(frame["best_effort_timestamp"] * clock) for frame in samples.get("frames", [])]
    if (
        not 1 < len(pts) <= sample_limit
        or any(not math.isfinite(t) for t in pts)
        or any(t1 >= t2 for t1, t2 in zip(pts, pts[1:]))
    ):
        raise StageError("invalid_video_timestamps")
    start = float(options.get("trim_start_s") or 0)
    end_input = options.get("trim_end_s")
    end = duration if end_input is None else float(end_input)
    if not 0 <= start < end <= duration + 0.001:
        raise StageError("invalid_trim")
    relative_pts = [p - pts[0] for p in pts]
    first = bisect.bisect_left(relative_pts, start - 1e-7)
    last = bisect.bisect_left(relative_pts, end - 1e-7)
    if last - first < 2:
        raise StageError("empty_trim")
    # Numbers go into a filter only after conversion and bounds checks. Frame
    # indices avoid rounding differences in trim decisions on VFR recordings.
    display_width = "iw*if(gt(sar,0),sar,1)"
    factor = f"min(1,960/max({display_width},ih))"
    filters = (
        f"trim=start_frame={first}:end_frame={last},setpts=PTS-STARTPTS,"
        f"fps=30:round=up,scale=w='max(2,trunc(({display_width})*({factor})/2)*2)':"
        f"h='max(2,trunc(ih*({factor})/2)*2)',setsar=1"
    )
    temp = output / "proxy.tmp.mp4"
    try:
        subprocess.run(
            [
                "ffmpeg",
                "-nostdin",
                "-v",
                "error",
                "-y",
                "-protocol_whitelist",
                "file",
                "-format_whitelist",
                "mov",
                "-threads",
                "2",
                "-i",
                str(path),
                "-map",
                "0:v:0",
                "-map_metadata",
                "-1",
                "-an",
                "-sn",
                "-dn",
                "-vf",
                filters,
                "-t",
                str(min(limit, end - start + 0.07)),
                "-threads",
                "2",
                "-pix_fmt",
                "yuv420p",
                "-c:v",
                "libx264",
                "-preset",
                "veryfast",
                "-crf",
                "20",
                "-movflags",
                "+faststart",
                str(temp),
            ],
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            timeout=180,
            check=True,
        )
    except subprocess.SubprocessError as exc:
        raise StageError("normalization_failed") from exc
    proxy = probe(temp, "-show_entries", "stream=width,height,nb_frames,duration")["streams"][0]
    times = [i / 30 for i in range(int(proxy["nb_frames"]))]
    if not times:
        raise StageError("empty_trim")
    mapping = [i + first for i in source_mapping(pts[first:last], times, pts[first])]
    rotation = next(
        (data["rotation"] for data in stream.get("side_data_list", []) if "rotation" in data),
        stream.get("tags", {}).get("rotate", 0),
    )
    write_json(
        output / "timeline.json",
        {
            "schema_version": 1,
            "fps": 30,
            "width": proxy["width"],
            "height": proxy["height"],
            "duration_s": float(proxy["duration"]),
            "original_duration_s": duration,
            "original_width": width,
            "original_height": height,
            "original_codec": stream["codec_name"],
            "original_rotation_deg": float(rotation),
            "original_sample_aspect_ratio": stream.get("sample_aspect_ratio"),
            "source_pts_origin_s": pts[0],
            "source_frames": mapping,
            "source_pts_s": [pts[i] for i in mapping],
        },
    )
    write_preview(temp, output / "preview.jpg")
    temp.replace(output / "proxy.mp4")
