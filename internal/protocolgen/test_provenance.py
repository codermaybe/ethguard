"""Independent provenance tests; no compiler, semantic tests, or Go execution."""

import copy
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import zipfile

import provenance
import oracle_vectors


class ProvenanceTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.spec = self.root / "protocolspec"
        self.spec.mkdir()
        self.builder = self.root / "oracle_vectors.py"
        self.builder.write_bytes(b"# independently executed reference builder\n")
        self.source = {
            "eels": "a" * 40,
            "oracle_runtime": {
                "name": "pycryptodome",
                "version": "3.23.0",
                "url": "https://invalid.test/crypto.whl",
                "sha256": "b" * 64,
            },
            "artifacts": [],
        }
        self.add_artifact("eels/transactions.py", b"class Transaction: pass\n")
        self.add_artifact("types/ethereum_types/bytes.py", b"class Bytes: pass\n")
        self.add_artifact(
            "archives/mypy_extensions-1.1.0-py3-none-any.whl", b"pinned mypy"
        )
        self.add_artifact(
            "archives/typing_extensions-4.15.0-py3-none-any.whl", b"pinned typing"
        )
        self.save_source()
        self.vector_path = self.spec / "vectors/official-python.json"
        self.vector_path.parent.mkdir()
        payload = {"transactions": [{"bytes": "c0", "hash": "reference result"}]}
        payload["identity"] = dict(
            provenance.input_identity(self.spec, self.builder),
            payload_sha256=provenance.sha(provenance.canonical(payload)),
            execution={
                "python": {"implementation": "cpython", "version": [3, 11, 9]},
                "crypto_backend": "ctypes",
                "crypto_archive_sha256": "b" * 64,
            },
        )
        self.vectors = payload
        self.save_vectors()

    def add_artifact(self, name, data):
        target = self.spec / name
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)
        self.source["artifacts"].append({"path": name, "sha256": provenance.sha(data)})

    def save_source(self):
        (self.spec / "SOURCE.json").write_bytes(provenance.canonical(self.source))

    def save_vectors(self):
        self.vector_path.write_bytes(provenance.canonical(self.vectors))

    def check(self):
        return provenance.check_reference_vectors(self.spec, self.builder)

    def update_locked_artifact(self, name):
        target = self.spec / name
        target.write_bytes(target.read_bytes() + b"# changed reference behavior\n")
        for artifact in self.source["artifacts"]:
            if artifact["path"] == name:
                artifact["sha256"] = provenance.sha(target.read_bytes())
        self.save_source()

    def test_check_is_offline_read_only_and_needs_no_runtime(self):
        with (
            patch("urllib.request.urlopen", side_effect=AssertionError("network")),
            patch("subprocess.run", side_effect=AssertionError("execution")),
            patch.object(Path, "write_bytes", side_effect=AssertionError("write")),
            patch.object(Path, "write_text", side_effect=AssertionError("write")),
            patch.object(Path, "mkdir", side_effect=AssertionError("mkdir")),
        ):
            self.assertEqual(self.check(), self.vectors)
            self.assertEqual(self.check(), self.vectors)
        self.assertFalse((self.root / ".oracle-runtime").exists())

    def test_unlocked_source_change_is_source_drift_not_stale_vectors(self):
        (self.spec / "eels/transactions.py").write_bytes(b"changed")
        with self.assertRaisesRegex(provenance.SourceDrift, "source bytes drift"):
            self.check()

    def test_source_update_and_reaudit_cannot_approve_old_vectors(self):
        before = self.vector_path.read_bytes()
        self.update_locked_artifact("eels/transactions.py")
        with self.assertRaisesRegex(
            provenance.StaleReferenceVectors, "source_lock_sha256"
        ):
            self.check()
        # A new source IR review must not erase evidence of the older execution.
        (self.spec / "reviewed.json").write_bytes(
            provenance.canonical({"source_ir_sha256": "newly re-audited semantics"})
        )
        with self.assertRaisesRegex(
            provenance.StaleReferenceVectors, "source_lock_sha256"
        ):
            self.check()
        self.assertEqual(before, self.vector_path.read_bytes())

    def test_reference_dependency_update_and_reaudit_still_refuse(self):
        for name in (
            "types/ethereum_types/bytes.py",
            "archives/mypy_extensions-1.1.0-py3-none-any.whl",
            "archives/typing_extensions-4.15.0-py3-none-any.whl",
        ):
            with self.subTest(name=name):
                self.update_locked_artifact(name)
                (self.spec / "reviewed.json").write_bytes(
                    b'{"source_ir_sha256":"approved"}'
                )
                with self.assertRaises(provenance.StaleReferenceVectors):
                    self.check()

    def test_runtime_pin_change_refuses_old_vectors(self):
        self.source["oracle_runtime"]["sha256"] = "c" * 64
        self.save_source()
        with self.assertRaises(provenance.StaleReferenceVectors):
            self.check()

    def test_source_metadata_change_refuses_even_with_identical_artifacts(self):
        self.source["eels"] = "d" * 40
        self.save_source()
        with self.assertRaises(provenance.StaleReferenceVectors):
            self.check()

    def test_new_artifact_invalidates_old_vectors(self):
        self.add_artifact("eels/bloom.py", b"new single-owner source")
        self.save_source()
        with self.assertRaises(provenance.StaleReferenceVectors):
            self.check()

    def test_builder_change_requires_reference_execution(self):
        self.builder.write_bytes(b"# new builder")
        with self.assertRaisesRegex(provenance.StaleReferenceVectors, "builder_sha256"):
            self.check()

    def test_helper_change_requires_reference_execution(self):
        helper = self.root / "provenance.py"
        helper.write_bytes(b"# new identity rules")
        with patch.object(provenance, "__file__", str(helper)):
            with self.assertRaisesRegex(
                provenance.StaleReferenceVectors, "provenance_sha256"
            ):
                self.check()

    def test_builder_only_identity_is_insufficient(self):
        self.vectors["identity"] = {
            "builder_sha256": provenance.sha(self.builder.read_bytes())
        }
        self.save_vectors()
        with self.assertRaisesRegex(provenance.StaleReferenceVectors, "schema_version"):
            self.check()

    def test_payload_change_cannot_keep_identity(self):
        self.vectors["transactions"][0]["hash"] = "edited expected bytes"
        self.save_vectors()
        with self.assertRaisesRegex(
            provenance.StaleReferenceVectors, "payload changed"
        ):
            self.check()

    def test_missing_vectors_have_distinct_error(self):
        self.vector_path.unlink()
        with self.assertRaisesRegex(provenance.StaleReferenceVectors, "stale official"):
            self.check()

    def test_incompatible_execution_is_not_accepted(self):
        self.vectors["identity"]["execution"]["crypto_backend"] = "ambient cffi"
        self.save_vectors()
        with self.assertRaisesRegex(
            provenance.StaleReferenceVectors, "execution identity"
        ):
            self.check()

    def test_lock_formatting_is_not_source_identity(self):
        (self.spec / "SOURCE.json").write_text(
            json.dumps(self.source), encoding="utf-8"
        )
        self.assertEqual(self.check(), self.vectors)

    def test_duplicate_source_artifact_is_refused(self):
        self.source["artifacts"].append(copy.deepcopy(self.source["artifacts"][0]))
        self.save_source()
        with self.assertRaisesRegex(provenance.SourceDrift, "duplicate artifact"):
            self.check()

    def test_paths_cannot_escape_source_owner(self):
        self.source["artifacts"][0]["path"] = "../oracle_vectors.py"
        self.save_source()
        with self.assertRaisesRegex(provenance.SourceDrift, "invalid or duplicate"):
            self.check()


class RuntimeProvenanceTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.runtime = self.root / ".oracle-runtime"
        stream = io.BytesIO()
        with zipfile.ZipFile(stream, "w") as wheel:
            wheel.writestr("Crypto/__init__.py", b"# pinned package")
            wheel.writestr("Crypto/Hash/keccak.py", b"# pinned hash implementation")
            wheel.writestr("Crypto/Hash/_keccak.pyd", b"pinned native backend")
        self.archive = stream.getvalue()
        self.crypto = {
            "url": "https://invalid.test/crypto.whl",
            "sha256": provenance.sha(self.archive),
        }

    def restore(self):
        with patch("urllib.request.urlopen") as fetch:
            fetch.return_value.read.return_value = self.archive
            files = oracle_vectors.prepare_runtime(
                self.crypto, self.runtime, download=True
            )
            fetch.assert_called_once()
            return files

    def test_absent_runtime_never_implicitly_downloads_or_creates_directories(self):
        with patch("urllib.request.urlopen", side_effect=AssertionError("network")):
            with self.assertRaisesRegex(
                oracle_vectors.ReferenceEnvironmentError, "restore explicitly"
            ):
                oracle_vectors.prepare_runtime(self.crypto, self.runtime)
        self.assertFalse(self.runtime.exists())

    def test_existing_directory_is_not_proof_of_pinned_archive(self):
        (self.runtime / "Crypto").mkdir(parents=True)
        with self.assertRaisesRegex(
            oracle_vectors.ReferenceEnvironmentError, "wheel absent"
        ):
            oracle_vectors.prepare_runtime(self.crypto, self.runtime)

    def test_explicit_restore_authenticates_archive_and_then_works_offline(self):
        expected = self.restore()
        with patch("urllib.request.urlopen", side_effect=AssertionError("network")):
            self.assertEqual(
                oracle_vectors.prepare_runtime(self.crypto, self.runtime), expected
            )

    def test_corrupt_download_never_installs(self):
        with patch("urllib.request.urlopen") as fetch:
            fetch.return_value.read.return_value = b"not the pinned archive"
            with self.assertRaisesRegex(
                oracle_vectors.ReferenceEnvironmentError, "digest mismatch"
            ):
                oracle_vectors.prepare_runtime(self.crypto, self.runtime, download=True)
        self.assertFalse(self.runtime.exists())

    def test_corrupt_cached_archive_is_refused(self):
        self.restore()
        (self.runtime / "crypto.whl").write_bytes(b"changed archive")
        with self.assertRaisesRegex(
            oracle_vectors.ReferenceEnvironmentError, "digest mismatch"
        ):
            oracle_vectors.prepare_runtime(self.crypto, self.runtime)

    def test_changed_native_dependency_is_refused_before_execution(self):
        self.restore()
        (self.runtime / "Crypto/Hash/_keccak.pyd").write_bytes(
            b"substituted native code"
        )
        with self.assertRaisesRegex(
            oracle_vectors.ReferenceEnvironmentError, "runtime bytes drift"
        ):
            oracle_vectors.prepare_runtime(self.crypto, self.runtime)

    def test_extra_import_or_cached_bytecode_is_refused(self):
        self.restore()
        (self.runtime / "Crypto/Hash/keccak.pyc").write_bytes(b"unlocked cached code")
        with self.assertRaisesRegex(
            oracle_vectors.ReferenceEnvironmentError, "runtime bytes drift"
        ):
            oracle_vectors.prepare_runtime(self.crypto, self.runtime)

    def test_runtime_root_cannot_supply_ambient_dependencies(self):
        self.restore()
        (self.runtime / "cffi.py").write_bytes(b"# ambient replacement")
        with self.assertRaisesRegex(
            oracle_vectors.ReferenceEnvironmentError, "untracked reference"
        ):
            oracle_vectors.prepare_runtime(self.crypto, self.runtime)

    def test_explicit_restore_repairs_changed_extracted_bytes(self):
        expected = self.restore()
        (self.runtime / "Crypto/Hash/_keccak.pyd").write_bytes(b"modified")
        with patch(
            "urllib.request.urlopen",
            side_effect=AssertionError("cached archive exists"),
        ):
            self.assertEqual(
                oracle_vectors.prepare_runtime(
                    self.crypto, self.runtime, download=True
                ),
                expected,
            )

    def test_executed_official_file_must_be_locked(self):
        target = self.root / "transactions.py"
        target.write_bytes(b"VALUE = 123\n")
        namespace = oracle_vectors.types.ModuleType("test_official_reference")
        with (
            patch.object(oracle_vectors, "SPEC", self.root),
            patch.object(oracle_vectors, "PINNED_ARTIFACTS", {}),
            patch.object(oracle_vectors, "EXECUTED_SOURCES", {}),
        ):
            with self.assertRaisesRegex(
                oracle_vectors.ReferenceEnvironmentError, "unlocked official source"
            ):
                oracle_vectors.execute(namespace, "transactions.py", lambda node: True)
            self.assertNotIn("VALUE", namespace.__dict__)
            digest = provenance.sha(target.read_bytes())
            oracle_vectors.PINNED_ARTIFACTS["transactions.py"] = digest
            oracle_vectors.execute(namespace, "transactions.py", lambda node: True)
            self.assertEqual(namespace.VALUE, 123)
            self.assertEqual(
                oracle_vectors.EXECUTED_SOURCES, {"transactions.py": digest}
            )

    def test_untracked_source_modules_are_refused(self):
        spec = self.root / "protocolspec"
        source = {"artifacts": []}
        for root in ("types/ethereum_types", "rlp/src/ethereum_rlp"):
            target = spec / root / "__init__.py"
            target.parent.mkdir(parents=True)
            target.write_bytes(b"# pinned module")
            source["artifacts"].append({"path": target.relative_to(spec).as_posix()})
        with patch.object(oracle_vectors, "SPEC", spec):
            oracle_vectors.verify_import_trees(source)
            (spec / "types/ethereum_types/extra.py").write_bytes(b"untracked import")
            with self.assertRaisesRegex(
                oracle_vectors.ReferenceEnvironmentError, "untracked reference"
            ):
                oracle_vectors.verify_import_trees(source)


if __name__ == "__main__":
    unittest.main()
