"""Offline integrity checks for the memory runners; never compiles or runs Go."""

import importlib.util
import io
import json
from pathlib import Path
import os
import sys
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
measure = module("memory-budget-measure")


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


class MeasurementRunnerTests(unittest.TestCase):
    def report(self):
        memory = {key: 0 for key in measure.RETIREMENT_FIELDS}
        memory["Closed"] = True
        memory.update({"PeakTotalBytes": 4096, "EverOverflow": False, "CurrentOverflow": False})
        return {"case": measure.CASES[0], "input_manifest_sha256": "frozen", "passed": True,
                "fixture_sha256": "a" * 64, "parameters": {"expected_outcomes": {"success": 2}},
                "outcomes": {"success": 2}, "operation_count": 2,
                "final": {"memory": memory}, "sample_count": 3, "rss_peak": 4096, "heap_alloc_peak": 2048}

    def test_rejection_is_not_load_success_and_retirement_is_required(self):
        report = self.report()
        self.assertEqual(measure.validate_report(report, measure.CASES[0], "frozen"), [])
        report["outcomes"] = {"resource-rejection": 2}
        self.assertIn("actual outcomes differ from expected outcomes", measure.validate_report(report, measure.CASES[0], "frozen"))
        report = self.report()
        report["final"]["memory"]["ResidentOwners"] = 1
        self.assertIn("actual dynamic ownership did not retire", measure.validate_report(report, measure.CASES[0], "frozen"))

    def test_heap_coverage_and_accounting_overflow_are_required(self):
        report = self.report()
        report["heap_alloc_peak"] = 4097
        self.assertIn("nominal peak does not cover sampled HeapAlloc", measure.validate_report(report, measure.CASES[0], "frozen"))
        report = self.report()
        report["final"]["memory"]["EverOverflow"] = True
        self.assertIn("nominal memory accounting overflowed", measure.validate_report(report, measure.CASES[0], "frozen"))

    def test_explicit_go_registry_matches_runner(self):
        source = (ROOT.parent / "internal/verification/facade/memory_measurement_test.go").read_text()
        registry = source.split("var measurementCases = []string{", 1)[1].split("}", 1)[0]
        names = tuple(json.loads(line.strip().rstrip(",")) for line in registry.splitlines() if line.strip())
        self.assertEqual(names, measure.CASES)

    def test_manifest_detects_changed_inputs_and_excludes_run_evidence(self):
        with tempfile.TemporaryDirectory() as directory:
            repo = Path(directory)
            output = repo / "out"
            output.mkdir()
            (repo / "source.go").write_text("first")
            (repo / "repo.bundle").write_text("unrelated bundle")
            (output / "run.json").write_text("evidence")
            names = b"source.go\0repo.bundle\0out/run.json\0"
            with patch.object(measure, "git", return_value=names):
                frozen = measure.input_manifest(repo, output)
                self.assertEqual(set(frozen), {"source.go"})
                measure.check_frozen(repo, output, frozen)
                (repo / "source.go").write_text("changed")
                with self.assertRaisesRegex(RuntimeError, "source.go"):
                    measure.check_frozen(repo, output, frozen)

    def test_failed_and_timed_out_processes_keep_logs(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            log = root / "failure.log"
            run = measure.run_process([sys.executable, "-c", "print('retained failure'); raise SystemExit(7)"],
                                      root, dict(os.environ), 5, log)
            self.assertEqual(run["exit_code"], 7)
            self.assertIn("retained failure", log.read_text())
            run = measure.run_process([sys.executable, "-c", "import time; time.sleep(30)"],
                                      root, dict(os.environ), 0.05, root / "timeout.log")
            self.assertTrue(run["timed_out"])
            self.assertIn("partial evidence retained", (root / "timeout.log").read_text())


if __name__ == "__main__":
    unittest.main()
