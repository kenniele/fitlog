import json
import os
from pathlib import Path
import tempfile
import unittest
import zipfile

from import_kinetic import import_project


class ImportTest(unittest.TestCase):
    def test_invalid_archive_creates_no_fixture(self):
        with tempfile.TemporaryDirectory() as tmp:
            archive = Path(tmp) / "bad.zip"
            with zipfile.ZipFile(archive, "w") as project:
                project.writestr("../outside", "no")
            with self.assertRaises(ValueError):
                import_project(archive, Path(tmp) / "output")
            self.assertFalse((Path(tmp) / "output").exists())

    @unittest.skipUnless(
        os.getenv("KINETIC_ARCHIVE"), "requires the private reference ZIP"
    )
    def test_reference_regression(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / "output"
            import_project(Path(os.environ["KINETIC_ARCHIVE"]), root)
            result = json.loads((root / "reference/result.json").read_text())
            self.assertEqual(len(result["repetitions"]), 10)
            summary = result["summary"]
            for key, expected in [
                ("elapsed_s", 27),
                ("median_pull_s", 1.28333),
                ("median_return_s", 1.3),
                ("median_cycle_s", 2.55),
            ]:
                self.assertAlmostEqual(summary[key], expected, places=4)
            self.assertAlmostEqual(
                result["repetitions"][6]["duration_s"], 2.2, places=4
            )
            self.assertAlmostEqual(
                result["repetitions"][9]["duration_s"], 3.5667, places=4
            )
            self.assertAlmostEqual(result["repetitions"][9]["pull_s"], 1.8333, places=4)
            self.assertAlmostEqual(
                result["repetitions"][9]["return_s"], 1.7333, places=4
            )
            frames = result["frames"]
            self.assertEqual(frames[0]["progress_provenance"], "projected_2d")
            self.assertEqual(frames[-1]["progress_provenance"], "manual")
            self.assertEqual(sum(f["projected_elbow_deg"] is None for f in frames), 118)
            self.assertEqual(sum(f["quality"] == "low" for f in frames), 227)
            for original, rep, phase in [
                (223, 1, "pull"),
                (759, 8, "pull"),
                (798, 8, "return"),
                (1033, 10, "return"),
            ]:
                f = frames[original - 223]
                self.assertEqual(
                    (f["source_frame"], f["rep"], f["phase"]), (original, rep, phase)
                )
                self.assertAlmostEqual(f["t"], (original - 223) / 30, places=4)
            manifest = json.loads((root / "assets/rig-manifest.json").read_text())
            motion = json.loads((root / "reference/motion.json").read_text())
            self.assertEqual(manifest["rig_id"], motion["rig_id"])
            self.assertEqual(
                (root / "reference/rig.bin").stat().st_size,
                len(frames) * len(manifest["joints"]) * 16 * 4,
            )


if __name__ == "__main__":
    unittest.main()
