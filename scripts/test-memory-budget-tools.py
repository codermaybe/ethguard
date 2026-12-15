"""Offline integrity checks for memory comparisons and historical baselines."""

import importlib.util
import io
import json
from pathlib import Path
import runpy
import subprocess
import tempfile
import unittest
from unittest.mock import patch
import zipfile


ROOT = Path(__file__).resolve().parent


def module(name):
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), ROOT / (name + ".py"))
    value = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(value)
    return value


inputs = module("memory-budget-inputs")


class MeasurementPreflightTests(unittest.TestCase):
    def test_both_binaries_must_list_the_selected_test_before_sampling(self):
        for shape, mode, test in (("feehistory", "source1", "TestAdmissionMemory"),
                                  ("fullblock-delivery", "native", "TestDeliveryMemory")):
            for missing in (None, "baseline", "current"):
                with self.subTest(shape=shape, missing=missing), tempfile.TemporaryDirectory() as tmp:
                    output = Path(tmp) / "report"
                    script = str(ROOT / "admission-memory-measure.py")
                    argv = [script, "--baseline-binary", "baseline", "--current-binary", "current",
                            "--output", str(output), "--shapes", shape, "--modes", mode]
                    calls = []

                    def run(cmd, **kwargs):
                        binary = Path(cmd[0]).name
                        calls.append((binary, cmd[1]))
                        self.assertEqual(cmd[2], f"^{test}$")
                        if cmd[1] == "-test.list":
                            text = f"{test}Extra\n" if binary == missing else f"{test}\n"
                        else:
                            text = 'ADMISSION_MEASUREMENT {}\n'
                        return subprocess.CompletedProcess(cmd, 0, stdout=text)

                    expected = [("baseline", "-test.list"), ("current", "-test.list")]
                    with patch("sys.argv", argv), patch("subprocess.run", run), patch("sys.stdout", io.StringIO()):
                        if missing:
                            with self.assertRaisesRegex(SystemExit, f"{missing} binary .* did not list {test}"):
                                runpy.run_path(script)
                            self.assertFalse(output.exists())
                            self.assertEqual(calls, expected[:1] if missing == "baseline" else expected)
                        else:
                            runpy.run_path(script)
                            self.assertEqual(calls, expected + [("baseline", "-test.run"), ("current", "-test.run")])
                            rows = json.loads((output / "measurements.json").read_text())
                            self.assertEqual([row["Version"] for row in rows], ["baseline", "current"])


class HistoricalIdentityTests(unittest.TestCase):
    def test_historical_missing_resolves_import_and_keeps_history(self):
        imported = inputs.HISTORICAL_IDENTITIES[inputs.BASELINE]
        objects = {(imported, "commit"): imported, (imported, "tree"): "tree-a"}
        with patch.object(inputs, "git_object", side_effect=lambda _, name, kind: objects.get((name, kind))):
            identity = inputs.resolve_identity(ROOT, "3853cbe")
        self.assertEqual(identity["historical_commit"], inputs.BASELINE)
        self.assertEqual(identity["resolved_commit"], imported)
        self.assertFalse(identity["both_trees_verified_equal"])

    def test_same_tree_accepted_different_tree_refused(self):
        history, imported = "ce8c48b", inputs.HISTORICAL_IDENTITIES["ce8c48b"]
        objects = {(history, "commit"): "old-full", (imported, "commit"): imported,
                   ("old-full", "tree"): "tree-a", (imported, "tree"): "tree-a"}
        with patch.object(inputs, "git_object", side_effect=lambda _, name, kind: objects.get((name, kind))):
            self.assertTrue(inputs.resolve_identity(ROOT, history)["both_trees_verified_equal"])
            objects[(imported, "tree")] = "different-tree"
            with self.assertRaisesRegex(ValueError, "different trees"):
                inputs.resolve_identity(ROOT, history)

    def test_old_and_new_zip_comments_preserve_exact_tree_verification(self):
        identity = {"historical_commit": inputs.BASELINE, "historical_resolved_commit": None,
                    "mapped_commit": "new-full", "resolved_commit": "new-full"}
        expected = {"fixture.txt": inputs.digest(b"actual tree bytes")}
        for comment in (inputs.BASELINE, "new-full", "foreign"):
            data = io.BytesIO()
            with zipfile.ZipFile(data, "w") as archive:
                archive.comment = comment.encode()
                archive.writestr("fixture.txt", b"actual tree bytes")
            data.seek(0)
            with patch.object(inputs, "resolved_archive_manifest", return_value=expected):
                if comment == "foreign":
                    with self.assertRaisesRegex(ValueError, "comment"):
                        inputs.verify_archive(ROOT, data, identity)
                else:
                    manifest, observed = inputs.verify_archive(ROOT, data, identity)
                    self.assertEqual((manifest, observed), (expected, comment))
        data.seek(0)
        with zipfile.ZipFile(data, "a") as archive:
            archive.comment = inputs.BASELINE.encode()
        data.seek(0)
        with patch.object(inputs, "resolved_archive_manifest", return_value={"fixture.txt": "wrong"}):
            with self.assertRaisesRegex(ValueError, "resolved baseline tree"):
                inputs.verify_archive(ROOT, data, identity)


if __name__ == "__main__":
    unittest.main()
