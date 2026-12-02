"""Keep upstream packaging evidence separate from installable Python inputs."""

import json
from pathlib import Path
import tomllib
import unittest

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
