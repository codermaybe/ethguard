"""Keep upstream packaging evidence separate from installable Python inputs."""

import json
from pathlib import Path
import tomllib
import unittest

import generate
import provenance

SPEC = Path(__file__).resolve().parents[1] / "spec"


class DependencyEvidenceTests(unittest.TestCase):
    def test_reference_snapshot_has_no_installable_project_manifests(self):
        for filename in ("uv.lock", "pyproject.toml"):
            with self.subTest(filename=filename):
                self.assertEqual(list(SPEC.rglob(filename)), [])

    def test_reference_distributions_match_the_upstream_lock(self):
        source = json.loads((SPEC / "SOURCE.json").read_bytes())
        [lock_artifact] = [
            artifact for artifact in source["artifacts"]
            if artifact.get("url", "").endswith("/uv.lock")
        ]
        with (SPEC / lock_artifact["path"]).open("rb") as file:
            packages = tomllib.load(file)["package"]
        locked_files = {
            (package["name"], package["version"], dist["url"], dist["hash"])
            for package in packages
            for dist in [*package.get("wheels", []), package.get("sdist")]
            if dist is not None and "url" in dist
        }
        archives = [a for a in source["artifacts"] if "name" in a and "version" in a]
        for archive in archives:
            with self.subTest(archive=archive["path"]):
                self.assertEqual(archive["from_lock"], lock_artifact["path"])
        for pin in [*archives, source["oracle_runtime"]]:
            with self.subTest(package=pin["name"]):
                expected = (pin["name"], pin["version"], pin["url"], "sha256:" + pin["sha256"])
                self.assertIn(expected, locked_files)

    def test_missing_archive_or_pin_fields_cannot_skip_a_dependency(self):
        source = provenance.verify_source(SPEC)
        artifacts = source["artifacts"]
        rlp = next(a for a in artifacts if a.get("name") == "ethereum-rlp")
        wheel = next(a for a in artifacts if a.get("name") == "typing-extensions")
        artifacts.remove(rlp)
        with self.assertRaisesRegex(provenance.SourceDrift, "ethereum-rlp"):
            generate._check_dependency_lock(SPEC, source)
        artifacts.append(rlp)
        del wheel["name"]
        with self.assertRaisesRegex(provenance.SourceDrift, "typing-extensions"):
            generate._check_dependency_lock(SPEC, source)

    def test_locked_files_cannot_substitute_for_another_selection(self):
        source = provenance.verify_source(SPEC)
        artifacts = source["artifacts"]
        types = next(a for a in artifacts if a.get("name") == "ethereum-types")
        runtime = source["oracle_runtime"]
        source["oracle_runtime"] = types
        with self.assertRaisesRegex(provenance.SourceDrift, "pycryptodome"):
            generate._check_dependency_lock(SPEC, source)
        source["oracle_runtime"] = runtime
        types["from_lock"] = "another/uv.lock.txt"
        with self.assertRaisesRegex(provenance.SourceDrift, "from_lock"):
            generate._check_dependency_lock(SPEC, source)

    def test_runtime_hash_must_belong_to_the_selected_wheel_url(self):
        source = provenance.verify_source(SPEC)
        runtime = source["oracle_runtime"]
        runtime["sha256"] = "0" * 64
        with self.assertRaisesRegex(provenance.SourceDrift, "pycryptodome"):
            generate._check_dependency_lock(SPEC, source)
