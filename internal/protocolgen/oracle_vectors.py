"""Maintainer-only execution of the pinned official Python reference.

Normal generation/checks use provenance.py and need no reference environment.
Run this builder explicitly to refresh vectors. --download-runtime restores only
its local .oracle-runtime cache from the SOURCE-pinned wheel; no pip/global setup.
The isolated child uses CPython 3.11 stdlib and verified dependencies only.
"""

import argparse
import ast
import dataclasses
import io
import json
from pathlib import Path
import subprocess
import sys
import types
import typing
import urllib.request
import zipfile

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import provenance

ROOT = Path(__file__).resolve().parents[2]
SPEC = ROOT / "internal/protocolspec"
RUNTIME = Path(__file__).with_name(".oracle-runtime")
PINNED_ARTIFACTS = {}
EXECUTED_SOURCES = {}


class ReferenceEnvironmentError(ValueError):
    pass


def prepare_runtime(crypto, runtime, download=False):
    """Authenticate the archive and every extracted byte before any import."""
    runtime = Path(runtime)
    archive = runtime / crypto["url"].rsplit("/", 1)[-1]
    if not archive.exists():
        if not download:
            raise ReferenceEnvironmentError(
                "pinned reference wheel absent; restore explicitly with --download-runtime"
            )
        data = urllib.request.urlopen(crypto["url"], timeout=45).read()
        if provenance.sha(data) != crypto["sha256"]:
            raise ReferenceEnvironmentError("reference wheel digest mismatch")
        runtime.mkdir(parents=True, exist_ok=True)
        archive.write_bytes(data)
    data = archive.read_bytes()
    if provenance.sha(data) != crypto["sha256"]:
        raise ReferenceEnvironmentError(
            "reference wheel digest mismatch: " + archive.name
        )
    files = {}
    with zipfile.ZipFile(io.BytesIO(data)) as wheel:
        for info in wheel.infolist():
            name = info.filename
            if not name.startswith("Crypto/") or info.is_dir():
                continue
            target = (runtime / name).resolve()
            if (
                not target.is_relative_to(runtime.resolve())
                or target.relative_to(runtime.resolve()).as_posix() != name
                or name in files
            ):
                raise ReferenceEnvironmentError("invalid reference wheel path: " + name)
            content = wheel.read(info)
            files[name] = provenance.sha(content)
            if download and (not target.exists() or target.read_bytes() != content):
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(content)
    if {p.name for p in runtime.iterdir()} != {"Crypto", archive.name}:
        raise ReferenceEnvironmentError("untracked reference runtime import files")
    actual = {
        p.relative_to(runtime).as_posix(): provenance.sha(p.read_bytes())
        for p in (runtime / "Crypto").rglob("*")
        if p.is_file()
    }
    if not files or actual != files:
        raise ReferenceEnvironmentError(
            "reference runtime bytes drift; restore the pinned Crypto tree explicitly"
        )
    return files


def verify_import_trees(source):
    # A cached .pyc or an untracked module must never override declared source.
    artifacts = {a["path"] for a in source["artifacts"]}
    for root in ("types", "rlp/src"):
        actual = {
            p.relative_to(SPEC).as_posix()
            for p in (SPEC / root).rglob("*")
            if p.is_file()
        }
        expected = {name for name in artifacts if name.startswith(root + "/")}
        if actual != expected:
            raise ReferenceEnvironmentError("untracked reference import files: " + root)


def loaded_dependencies(source, runtime_files):
    """Record actual import origins; reject ambient or substituted modules."""
    artifacts = {a["path"]: a["sha256"] for a in source["artifacts"]}
    wheels = provenance.reference_wheels(source)
    roots = {"ethereum_rlp", "ethereum_types", "Crypto", *provenance.REFERENCE_PACKAGES}
    modules = {}
    for name, module in sorted(sys.modules.items()):
        if name.split(".")[0] not in roots:
            continue
        origin = Path(module.__file__).resolve()
        archive = getattr(module.__loader__, "archive", None)
        if archive:
            path = Path(archive).resolve().relative_to(SPEC).as_posix()
            if path not in wheels:
                raise ReferenceEnvironmentError("unlocked reference wheel: " + name)
            member = origin.relative_to(Path(archive).resolve()).as_posix()
            with zipfile.ZipFile(archive) as wheel:
                digest = provenance.sha(wheel.read(member))
            modules[name] = {"path": path + "/" + member, "sha256": digest}
        else:
            base, expected = (
                (RUNTIME, runtime_files)
                if name.split(".")[0] == "Crypto"
                else (SPEC, artifacts)
            )
            if not origin.is_relative_to(base.resolve()):
                raise ReferenceEnvironmentError("ambient reference import: " + name)
            path = origin.relative_to(base.resolve()).as_posix()
            digest = provenance.sha(origin.read_bytes())
            if expected.get(path) != digest:
                raise ReferenceEnvironmentError("unlocked reference import: " + name)
            modules[name] = {
                "path": ("runtime/" if base == RUNTIME else "source/") + path,
                "sha256": digest,
            }
    return modules


def k256(b):
    return byte_types.Bytes32(keccak.new(digest_bits=256, data=b).digest())


def environment(name):
    m = types.ModuleType(name)
    sys.modules[name] = m
    m.__dict__.update(vars(typing))
    m.__dict__.update(
        {k: v for k, v in vars(byte_types).items() if not k.startswith("_")}
    )
    m.__dict__.update({k: v for k, v in vars(numeric).items() if not k.startswith("_")})
    m.__dict__.update(
        dataclass=dataclasses.dataclass,
        slotted_freezable=frozen.slotted_freezable,
        rlp=rlp,
        keccak256=k256,
        Hash32=byte_types.Bytes32,
        Root=byte_types.Bytes32,
        Address=byte_types.Bytes20,
        Bloom=byte_types.Bytes256,
        VersionedHash=byte_types.Bytes32,
    )
    return m


def execute(m, path, predicate):
    data = (SPEC / path).read_bytes()
    digest = provenance.sha(data)
    if PINNED_ARTIFACTS.get(path) != digest:
        raise ReferenceEnvironmentError("unlocked official source: " + path)
    EXECUTED_SOURCES[path] = digest
    t = ast.parse(data, filename=path)
    nodes = [n for n in t.body if predicate(n)]
    exec(compile(ast.Module(body=nodes, type_ignores=[]), path, "exec"), m.__dict__)


def sample(t, seed=1):
    if dataclasses.is_dataclass(t):
        hints = typing.get_type_hints(t)
        return t(
            **{
                f.name: sample(hints[f.name], seed + i + 1)
                for i, f in enumerate(dataclasses.fields(t))
            }
        )
    origin = typing.get_origin(t)
    if origin in (typing.Union, types.UnionType):
        return sample(typing.get_args(t)[-1], seed)
    if origin is tuple:
        return (sample(typing.get_args(t)[0], seed + 1),)
    if t is bool:
        return True
    if t is bytes:
        return bytes([seed % 127]) * 57
    if isinstance(t, type) and issubclass(t, byte_types.FixedBytes):
        return t(bytes([seed % 127]) * t.LENGTH)
    if isinstance(t, type) and issubclass(t, numeric.Unsigned):
        return t(seed)
    raise TypeError(str(t))


def build_vectors():
    m = environment("official_transaction_vector_oracle")
    execute(
        m,
        "eels/src/ethereum/forks/prague/fork_types.py",
        lambda n: isinstance(n, ast.ClassDef) and n.name == "Authorization",
    )
    execute(
        m,
        "eels/src/ethereum/forks/prague/transactions.py",
        lambda n: isinstance(n, ast.ClassDef) and n.name != "IntrinsicGasCost",
    )
    # Type annotations on the two dispatch functions reference the complete union.
    m.Transaction = (
        m.LegacyTransaction
        | m.AccessListTransaction
        | m.FeeMarketTransaction
        | m.BlobTransaction
        | m.SetCodeTransaction
    )
    execute(
        m,
        "eels/src/ethereum/forks/prague/transactions.py",
        lambda n: isinstance(n, ast.FunctionDef)
        and (n.name == "encode_transaction" or n.name.startswith("signing_hash_")),
    )
    tx_vectors = []
    for name in (
        "LegacyTransaction",
        "AccessListTransaction",
        "FeeMarketTransaction",
        "BlobTransaction",
        "SetCodeTransaction",
    ):
        tx = sample(getattr(m, name))
        raw = m.encode_transaction(tx)
        raw = rlp.encode(raw) if not isinstance(raw, bytes) else raw
        sign = next(
            fn
            for fn in vars(m).values()
            if callable(fn)
            and getattr(fn, "__name__", "").startswith("signing_hash_")
            and typing.get_type_hints(fn).get("tx") is type(tx)
        )
        if name == "LegacyTransaction":
            # Both legacy digest domains have separate vectors. v is changed via official dataclass construction.
            values = {f.name: getattr(tx, f.name) for f in dataclasses.fields(tx)}
            for parity, signer, extra in (
                (27, m.signing_hash_pre155, ()),
                (37, m.signing_hash_155, (numeric.U64(1),)),
            ):
                values["v"] = numeric.U256(parity)
                obj = m.LegacyTransaction(**values)
                b = rlp.encode(obj)
                tx_vectors.append(
                    {
                        "name": name + str(parity),
                        "bytes": b.hex(),
                        "hash": k256(b).hex(),
                        "signing_hash": signer(obj, *extra).hex(),
                    }
                )
        else:
            tx_vectors.append(
                {
                    "name": name,
                    "bytes": raw.hex(),
                    "hash": k256(raw).hex(),
                    "signing_hash": sign(tx).hex(),
                }
            )
    headers = []
    receipts = []
    withdrawals = []
    for fork in (
        "frontier",
        "byzantium",
        "london",
        "paris",
        "shanghai",
        "cancun",
        "prague",
        "osaka",
        "amsterdam",
    ):
        mod = environment("official_" + fork + "_oracle")
        execute(
            mod,
            "eels/src/ethereum/forks/" + fork + "/blocks.py",
            lambda n: isinstance(n, ast.ClassDef)
            and n.name in ("Header", "Log", "Receipt", "Withdrawal"),
        )
        for cls, dest in [
            ("Header", headers),
            ("Receipt", receipts),
            ("Withdrawal", withdrawals),
        ]:
            if hasattr(mod, cls):
                value = sample(getattr(mod, cls))
                raw = rlp.encode(value)
                dest.append({"name": fork, "bytes": raw.hex(), "hash": k256(raw).hex()})
    return {
        "transactions": tx_vectors,
        "headers": headers,
        "receipts": receipts,
        "withdrawals": withdrawals,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--download-runtime", action="store_true")
    args = parser.parse_args()
    if not (sys.flags.isolated and sys.flags.no_site):
        return subprocess.run(
            [
                sys.executable,
                "-I",
                "-S",
                "-B",
                str(Path(__file__).resolve()),
                *sys.argv[1:],
            ],
            check=False,
        ).returncode
    if sys.implementation.name != "cpython" or sys.version_info[:2] != (3, 11):
        raise ReferenceEnvironmentError(
            "CPython 3.11.x required for reference execution"
        )
    global PINNED_ARTIFACTS, EXECUTED_SOURCES
    inputs = provenance.input_identity(SPEC, Path(__file__))
    source = provenance.verify_source(SPEC)
    PINNED_ARTIFACTS = {a["path"]: a["sha256"] for a in source["artifacts"]}
    EXECUTED_SOURCES = {}
    runtime_files = prepare_runtime(
        source["oracle_runtime"], RUNTIME, args.download_runtime
    )
    verify_import_trees(source)
    # -I -S removes PYTHONPATH, user/site packages and startup hooks. Removing
    # our helper directory also prevents local cffi or dependency shadowing.
    sys.path.remove(str(Path(__file__).resolve().parent))
    sys.path[:0] = [str(RUNTIME), str(SPEC / "types"), str(SPEC / "rlp/src")] + [
        str(SPEC / path) for path in provenance.reference_wheels(source)
    ]
    global rlp, byte_types, numeric, frozen, keccak
    from ethereum_rlp import rlp
    from ethereum_types import bytes as byte_types, numeric, frozen
    from Crypto.Hash import keccak
    from Crypto.Util import _raw_api

    if _raw_api.backend != "ctypes":
        raise ReferenceEnvironmentError("unlocked Crypto backend: " + _raw_api.backend)
    result = build_vectors()
    execution = {
        "python": {
            "implementation": sys.implementation.name,
            "version": list(sys.version_info[:3]),
            "build": sys.version,
        },
        "platform": sys.platform,
        "crypto_backend": _raw_api.backend,
        "crypto_archive_sha256": source["oracle_runtime"]["sha256"],
        "crypto_tree_sha256": provenance.sha(provenance.canonical(runtime_files)),
        "modules": loaded_dependencies(source, runtime_files),
        "sources": dict(sorted(EXECUTED_SOURCES.items())),
    }
    # Do not attach fresh identities to results from earlier, changed inputs.
    if inputs != provenance.input_identity(SPEC, Path(__file__)):
        raise ReferenceEnvironmentError("reference inputs changed during execution")
    prepare_runtime(source["oracle_runtime"], RUNTIME)
    result["identity"] = dict(
        inputs,
        execution=execution,
        payload_sha256=provenance.sha(provenance.canonical(result)),
        scope="Official Python encoder and signing-function execution over synthetic structural values; no execution/signature validity claim. Independent of protocolgen IR and Go implementation.",
    )
    dest = SPEC / "vectors/official-python.json"
    dest.write_bytes(provenance.canonical(result))
    print(
        "official Python vectors:",
        ", ".join(
            str(len(result[key])) + " " + key
            for key in ("transactions", "headers", "receipts", "withdrawals")
        ),
    )
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (ReferenceEnvironmentError, provenance.SourceDrift) as error:
        print("oracle_vectors: REFUSED: " + str(error), file=sys.stderr)
        raise SystemExit(2)
