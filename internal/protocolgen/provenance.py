"""Offline identity gate for official Python vectors; never imports their builder.

Integration order: verify_source -> extract/check_review -> check_reference_vectors
-> generate/check outputs. Re-auditing semantics never refreshes vector identity.
Only oracle_vectors.py executes the reference and writes a new identity.
"""

import hashlib
import json
from pathlib import Path

SPEC = Path(__file__).resolve().parents[1] / "protocolspec"
BUILDER = Path(__file__).with_name("oracle_vectors.py")
REFERENCE_PACKAGES = ("mypy_extensions", "typing_extensions")
PYTHON_CONTRACT = {
    "implementation": "cpython",
    "minor": [3, 11],
    "crypto_backend": "ctypes",
}


class SourceDrift(ValueError):
    """Source bytes no longer match the declared SOURCE snapshot."""


class StaleReferenceVectors(ValueError):
    """Reference execution must be repeated for the current inputs."""


def sha(data):
    return hashlib.sha256(data).hexdigest()


def canonical(value):
    return (json.dumps(value, sort_keys=True, indent=2) + "\n").encode()


def verify_source(spec=SPEC):
    """Verify every declared artifact, including reference dependency archives."""
    spec = Path(spec).resolve()
    try:
        source = json.loads((spec / "SOURCE.json").read_bytes())
        seen = set()
        for artifact in source["artifacts"]:
            name = artifact["path"]
            path = (spec / name).resolve()
            if (
                name in seen
                or not path.is_relative_to(spec)
                or path.relative_to(spec).as_posix() != name
            ):
                raise ValueError("invalid or duplicate artifact " + name)
            seen.add(name)
            if sha(path.read_bytes()) != artifact["sha256"]:
                raise ValueError(name)
        runtime = source["oracle_runtime"]
        if not all(
            isinstance(runtime[key], str) and runtime[key]
            for key in ("name", "version", "url", "sha256")
        ):
            raise ValueError("invalid reference runtime identity")
        return source
    except (OSError, ValueError, KeyError, TypeError) as error:
        raise SourceDrift("source bytes drift: " + str(error)) from error


def reference_wheels(source):
    """Only the two explicitly supported dependencies may enter sys.path."""
    wheels = {}
    for package in REFERENCE_PACKAGES:
        matches = [
            a
            for a in source["artifacts"]
            if a["path"].startswith("archives/" + package + "-")
            and a["path"].endswith(".whl")
        ]
        if len(matches) != 1:
            raise SourceDrift(
                "source dependency identity: expected one wheel for " + package
            )
        wheels[matches[0]["path"]] = matches[0]["sha256"]
    return dict(sorted(wheels.items()))


def input_identity(spec=SPEC, builder=BUILDER):
    """Compute expected inputs from verified bytes, without a reference runtime.

    The complete SOURCE declaration is bound, not only EELS's commit label.
    Thus a dependency pin or source hash update invalidates old vectors even
    when the IR is unchanged or reviewed.json has been re-approved.
    """
    source = verify_source(spec)
    artifacts = {a["path"]: a["sha256"] for a in source["artifacts"]}
    return {
        "schema_version": 1,
        "builder_sha256": sha(Path(builder).read_bytes()),
        "provenance_sha256": sha(Path(__file__).read_bytes()),
        "source_lock_sha256": sha(canonical(source)),
        "source_artifacts_sha256": sha(canonical(artifacts)),
        "reference_wheels": reference_wheels(source),
        "crypto": source["oracle_runtime"],
        "python_contract": PYTHON_CONTRACT,
    }


def check_reference_vectors(spec=SPEC, builder=BUILDER):
    """Return checked vectors or a stage-specific exception. Read-only/offline.

    Deliberately independent of reviewed.json, generated outputs, installed
    packages, and .oracle-runtime. Ordinary checks must not repair anything.
    """
    expected = input_identity(spec, builder)
    try:
        vectors = json.loads((Path(spec) / "vectors/official-python.json").read_bytes())
        identity = vectors["identity"]
        for field, value in expected.items():
            if identity.get(field) != value:
                raise ValueError(field + " changed")
        payload = {key: value for key, value in vectors.items() if key != "identity"}
        if identity.get("payload_sha256") != sha(canonical(payload)):
            raise ValueError("reference payload changed")
        execution = identity["execution"]
        if (
            execution["python"]["implementation"] != PYTHON_CONTRACT["implementation"]
            or execution["python"]["version"][:2] != PYTHON_CONTRACT["minor"]
            or execution["crypto_backend"] != PYTHON_CONTRACT["crypto_backend"]
            or execution["crypto_archive_sha256"] != expected["crypto"]["sha256"]
        ):
            raise ValueError("reference execution identity changed")
        return vectors
    except (OSError, ValueError, KeyError, TypeError, AttributeError) as error:
        raise StaleReferenceVectors(
            "stale official Python reference vectors: "
            + str(error)
            + "; rerun internal/protocolgen/oracle_vectors.py explicitly"
        ) from error
