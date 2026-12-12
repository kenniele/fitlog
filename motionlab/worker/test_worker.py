import math
import unittest

from .metrics import angle_degrees, segment_signal
from .media import source_mapping
from .tracking import SubjectLock
from .retarget import aim_rotation
import numpy as np


class AnalysisContract(unittest.TestCase):
    def test_projected_angle_is_nullable(self):
        self.assertAlmostEqual(angle_degrees([0, 0], [1, 0], [1, 1]), 90)
        self.assertIsNone(angle_degrees(None, [1, 0], [1, 1]))
        self.assertIsNone(angle_degrees([1, 0], [1, 0], [1, 1]))

    def test_two_cycles_and_incomplete_pull(self):
        times = np.arange(0, 5.1, 1 / 15)
        signal = (1 - np.cos(times * math.pi)) / 2
        reps = segment_signal(times, signal, fps=15)
        self.assertEqual(len(reps), 2)
        for actual, expected in zip(reps[0], [0, 1, 2]):
            self.assertLessEqual(abs(times[actual] - expected), 0.15)

    def test_long_gap_cannot_complete_a_cycle(self):
        times = np.arange(0, 2.01, 1 / 15)
        signal = (1 - np.cos(times * math.pi)) / 2
        signal[8:21] = np.nan
        self.assertEqual(segment_signal(times, signal, fps=15), [])

    def test_vfr_mapping_preserves_pts(self):
        self.assertEqual(source_mapping([7.4, 7.47, 7.6], [0, 0.05, 0.1, 0.2], 7.4), [0, 0, 1, 2])

    def test_tracking_refuses_jump_to_another_athlete(self):
        lock = SubjectLock(None)
        self.assertEqual(lock.choose([(0.25, 0.5, 0.2)], 0), 0)
        self.assertIsNone(lock.choose([(0.8, 0.5, 0.2)], 0.07))
        self.assertIsNone(lock.choose([(0.81, 0.5, 0.2)], 1.5))

    def test_rotating_bone_keeps_length(self):
        for target in ([0, 1, 0], [0, -2, 0], [1, 1, -3]):
            actual = aim_rotation(np.array([0.0, 1.0, 0.0]), np.asarray(target)) @ [0.0, 1.0, 0.0]
            np.testing.assert_allclose(actual, target / np.linalg.norm(target), atol=1e-8)


class MediaContract(unittest.TestCase):
    def test_real_vfr_trim_maps_each_proxy_image_to_its_original_frame(self):
        import subprocess
        import tempfile
        from pathlib import Path
        import cv2
        from .media import normalize, read_json

        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            # Unequal exposure times, with distinctive luminance for every frame.
            frames = b"".join(bytes([20 + n * 30]) * 32 * 32 for n in range(7))
            src = output / "source.mp4"
            subprocess.run(
                [
                    "ffmpeg",
                    "-v",
                    "error",
                    "-f",
                    "rawvideo",
                    "-pix_fmt",
                    "gray",
                    "-s",
                    "32x32",
                    "-framerate",
                    "30",
                    "-i",
                    "pipe:0",
                    "-vf",
                    "setpts='if(lt(N,3),N,3+(N-3)*2)'",
                    "-fps_mode",
                    "vfr",
                    "-c:v",
                    "libx264",
                    "-pix_fmt",
                    "yuv420p",
                    "-crf",
                    "0",
                    str(src),
                ],
                input=frames,
                check=True,
            )
            normalize(src, output, {"trim_start_s": 0.03, "trim_end_s": 0.3})
            timeline = read_json(output / "timeline.json")
            self.assertEqual(timeline["source_frames"][0], 1)
            self.assertEqual(cv2.imread(str(output / "preview.jpg")).shape[:2], (32, 32))
            self.assertGreater(len(timeline["source_frames"]), len(set(timeline["source_frames"])))
            cap = cv2.VideoCapture(str(output / "proxy.mp4"))
            try:
                for source_frame in timeline["source_frames"]:
                    ok, frame = cap.read()
                    self.assertTrue(ok)
                    self.assertAlmostEqual(float(np.mean(frame)), 20 + source_frame * 30, delta=4)
            finally:
                cap.release()

    def test_rejects_malformed_file_before_emitting_proxy(self):
        import tempfile
        from pathlib import Path
        from .media import StageError, normalize

        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "video.mov"
            path.write_bytes(b"not a video")
            with self.assertRaises(StageError):
                normalize(path, path.parent, {})
            self.assertFalse((path.parent / "proxy.mp4").exists())


class MetricContract(unittest.TestCase):
    def test_manual_empty_boundaries_preserve_detector_result(self):
        from .metrics import analyze

        frames = []
        for i in range(61):
            t = i / 15
            y = 55 - 25 * math.cos(t * math.pi)
            landmarks = {
                k + "_L": {"xy": xy, "valid": True, "visibility": 1}
                for k, xy in {
                    "wrist": [31, y],
                    "elbow": [35, 60],
                    "shoulder": [40, 60],
                    "hip": [40, 105],
                }.items()
            }
            frames.append(
                {
                    "t": t,
                    "source_time_s": t + 5,
                    "source_frame": i,
                    "tracking": "selected",
                    "landmarks": landmarks,
                }
            )
        raw = {"frames": frames, "fps": 15, "duration_s": 4.0667, "width": 120, "height": 120}
        result = analyze(raw, {"repetitions": []})
        self.assertEqual(len(result["automatic_boundaries"]), 2)
        self.assertEqual(result["summary"]["complete_reps"], 0)
        manual = analyze(raw, {"repetitions": [{"start_s": 0.1, "turn_s": 0.9, "end_s": 1.9}]})
        self.assertEqual(manual["repetitions"][0]["provenance"], "manual")
        self.assertEqual(manual["summary"]["median_pull_s"], 0.8)
        self.assertEqual(manual["frames"][0]["source_time_s"], 5)


class CameraContract(unittest.TestCase):
    def test_detects_background_pan_and_accepts_static_frame(self):
        import cv2
        from .tracking import CameraMotion

        rng = np.random.default_rng(42)
        image = rng.integers(0, 255, (180, 240, 3), dtype=np.uint8)
        camera = CameraMotion()
        self.assertEqual(camera.update(image, [], 0), "unknown")
        self.assertEqual(camera.update(image, [], 0.31), "stable")
        shifted = cv2.warpAffine(image, np.float32([[1, 0, 9], [0, 1, 1]]), (240, 180))
        self.assertEqual(camera.update(shifted, [], 0.62), "moving")


class RigConstraintContract(unittest.TestCase):
    def test_inward_estimated_elbow_cannot_cross_the_torso(self):
        from .retarget import PulldownRig

        rig = PulldownRig.__new__(PulldownRig)
        rig.indices = {"upperarm01.L": 0, "lowerarm01.L": 1, "lowerarm02.L": 2, "wrist.L": 3}
        rig.rest = np.repeat(np.eye(4)[None, ...], 4, axis=0)
        rig.rest[:, :3, 3] = [
            [0.2, 1.22, -0.095],
            [0.38, 1.52, -0.009],
            [0.418, 1.673, 0.033],
            [0.458, 1.823, 0.074],
        ]
        directions = np.array([[-0.20, -0.97, 0.05], [0.91, 0.0, 0.39]])
        elbow, wrist = rig.solve(directions, "L")
        shoulder = rig.rest[0, :3, 3]
        self.assertGreater(elbow[0], shoulder[0] + 0.04)
        self.assertAlmostEqual(
            np.linalg.norm(elbow - shoulder), np.linalg.norm(rig.rest[1, :3, 3] - shoulder)
        )
        self.assertAlmostEqual(
            np.linalg.norm(wrist - elbow), np.linalg.norm(rig.rest[3, :3, 3] - rig.rest[1, :3, 3])
        )


class HoldoutContract(unittest.TestCase):
    def test_refused_clips_and_missed_cycles_stay_in_denominator(self):
        from .evaluate import score

        a = dict(start_s=0, turn_s=1, end_s=2)
        b = dict(start_s=2, turn_s=3, end_s=4)
        scores = score([([a, b], dict(repetitions=[a], summary={"coverage": 0.7})), ([a], None)])
        self.assertEqual(scores["clips"], 2)
        self.assertEqual(scores["exact_count_fraction"], 0)
        self.assertEqual(scores["complete_cycle_recall"], 1 / 3)
        self.assertEqual(scores["no_observations_fraction"], 0.5)
        self.assertEqual(scores["mean_frame_coverage"], 0.35)
        self.assertEqual(scores["matched_cycles"], 1)


class LocalTrackContract(unittest.TestCase):
    def test_float32_joint_tracks_reconstruct_world_pose_across_parent_and_scale(self):
        from .retarget import local_tracks
        from scipy.spatial.transform import Rotation

        parents = np.array([-1, 0, 1, -1])
        world = []
        for i, parent in enumerate(parents):
            local = np.eye(4)
            local[:3, 3] = [0.1 * i, 0.25, 0.0]
            rot = Rotation.from_euler("YXZ", [83 + 35 * i, 19, -70], degrees=True)
            local[:3, :3] = rot.as_matrix() @ np.diag([1.0, 0.42 if i == 3 else 1.0, 1.0])
            world.append(local if parent < 0 else world[parent] @ local)
        encoded = np.asarray(local_tracks(np.array(world), parents), dtype="<f4").tobytes()
        self.assertEqual(len(encoded), 4 * 10 * 4)
        decoded = np.frombuffer(encoded, dtype="<f4").reshape(len(parents), 10)
        restored = []
        for joint, parent in zip(decoded, parents):
            local = np.eye(4)
            local[:3, :3] = Rotation.from_quat(joint[3:7]).as_matrix() @ np.diag(joint[7:])
            local[:3, 3] = joint[:3]
            restored.append(local if parent < 0 else restored[parent] @ local)
        np.testing.assert_allclose(world, restored, atol=2e-7)


class RotatedVideoContract(unittest.TestCase):
    def test_phone_display_matrix_and_sar_are_baked_into_square_pixel_proxy(self):
        import subprocess
        import tempfile
        from pathlib import Path
        from .media import normalize, read_json

        with tempfile.TemporaryDirectory() as directory:
            p = Path(directory)
            subprocess.run(
                [
                    "ffmpeg",
                    "-v",
                    "error",
                    "-f",
                    "lavfi",
                    "-i",
                    "testsrc2=size=64x32:rate=30",
                    "-t",
                    "0.3",
                    "-vf",
                    "setsar=2",
                    "-c:v",
                    "libx264",
                    str(p / "source.mp4"),
                ],
                check=True,
            )
            # Rotate the fixture's ISO-BMFF tkhd display matrix. FFmpeg 5 and 9
            # accept different CLI flags when authoring this phone metadata.
            import struct

            content = bytearray((p / "source.mp4").read_bytes())
            matrix = content.index(b"tkhd") + 4 + 40
            struct.pack_into(">9i", content, matrix, 0, 65536, 0, -65536, 0, 0, 0, 0, 1 << 30)
            (p / "upright.mov").write_bytes(content)
            normalize(p / "upright.mov", p, {})
            timeline = read_json(p / "timeline.json")
            self.assertEqual(abs(timeline["original_rotation_deg"]), 90)
            self.assertEqual(timeline["original_sample_aspect_ratio"], "2:1")
            self.assertAlmostEqual(timeline["width"] / timeline["height"], 0.25)


class ObservationContract(unittest.TestCase):
    def test_missing_visibility_and_3d_estimate_round_trip_to_null(self):
        import json
        from types import SimpleNamespace
        from .tracking import raw_point

        p = SimpleNamespace(x=0.4, y=0.5, visibility=None, presence=1.0)
        w = SimpleNamespace(x=math.nan, y=0.0, z=0.0)
        obs = json.loads(json.dumps(raw_point(p, w, 64, 32), allow_nan=False))
        self.assertIsNone(obs["visibility"])
        self.assertIsNone(obs["world_xyz"])
        self.assertFalse(obs["valid"])
        self.assertEqual(obs["reason"], "low_visibility")
