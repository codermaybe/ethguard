"""Build consumer commitment fixtures from the already pinned Python sources.

Run CPython 3.11 with -I -S -B and --runtime pointing to an isolated installation
of PyCryptodome 3.23.0. No geth/Go code is executed. This adapts named fields and
byte-valued unsecured tries; it does not claim execution or chain validity.
"""

import argparse
import ast
import hashlib
import importlib.util
import json
from pathlib import Path
import sys
import types

sys.dont_write_bytecode = True
BASE = Path(__file__).resolve().parent
ROOT = BASE.parents[3]
SPEC = ROOT / "internal/protocol/spec"


def sha(data):
    return hashlib.sha256(data).hexdigest()


def package(name):
    module = types.ModuleType(name)
    module.__path__ = []
    sys.modules[name] = module
    return module


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime", type=Path, required=True)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    assert sys.version_info[:2] == (3, 11), "CPython 3.11 required"
    assert sys.flags.isolated and sys.flags.no_site, "run with -I -S -B"
    runtime = args.runtime.resolve()
    sys.path.insert(0, str(ROOT / "internal/protocol/gen"))
    import oracle_vectors as reference

    source = reference.provenance.verify_source(SPEC)
    reference.verify_import_trees(source)
    reference.PINNED_ARTIFACTS = {a["path"]: a["sha256"] for a in source["artifacts"]}
    sys.path.remove(str(ROOT / "internal/protocol/gen"))
    sys.path[:0] = [str(SPEC / "types"), str(SPEC / "rlp/src")] + [
        str(SPEC / path) for path in reference.provenance.reference_wheels(source)
    ] + [str(runtime)]
    from ethereum_rlp import rlp
    from ethereum_types import bytes as byte_types, numeric, frozen
    import Crypto
    from Crypto.Hash import keccak
    from Crypto.Util import _raw_api

    assert Crypto.__version__ == "3.23.0"
    assert Path(Crypto.__file__).resolve().is_relative_to(runtime)
    assert _raw_api.backend == "ctypes"
    reference.rlp, reference.byte_types, reference.numeric = rlp, byte_types, numeric
    reference.frozen, reference.keccak = frozen, keccak
    mod = reference.environment("consumer_commitment_oracle")
    reference.execute(mod, "eels/src/ethereum/forks/prague/fork_types.py",
                      lambda n: isinstance(n, ast.ClassDef) and n.name == "Authorization")
    reference.execute(mod, "eels/src/ethereum/forks/prague/transactions.py",
                      lambda n: isinstance(n, ast.ClassDef) and n.name != "IntrinsicGasCost")
    mod.Transaction = mod.LegacyTransaction | mod.AccessListTransaction | mod.FeeMarketTransaction
    reference.execute(mod, "eels/src/ethereum/forks/shanghai/blocks.py",
                      lambda n: (isinstance(n, ast.ClassDef) and n.name in ("Header", "Log", "Receipt", "Withdrawal"))
                      or (isinstance(n, ast.FunctionDef) and n.name == "encode_receipt"))

    for name in ("ethereum", "ethereum.crypto", "ethereum.utils"):
        package(name)
    hash_module = load("ethereum.crypto.hash", SPEC / "eels/src/ethereum/crypto/hash.py")
    state = package("ethereum.state")
    state.Account = type("UnusedAccount", (), {})
    state.Address, state.Root = byte_types.Bytes20, byte_types.Bytes32
    package("ethereum.utils.hexadecimal").hex_to_bytes = lambda s: bytes.fromhex(s.removeprefix("0x"))
    trie = load("ethereum.merkle_patricia_trie", SPEC / "eels/src/ethereum/merkle_patricia_trie.py")

    def ordered_root(values):
        tree = trie.Trie(secured=False, default=b"")
        for i, value in enumerate(values):
            trie.trie_set(tree, rlp.encode(numeric.Uint(i)), value)
        return trie.root(tree)

    def data(value):
        return "0x" + bytes(value).hex()

    inputs = {Path(__file__).relative_to(ROOT).as_posix(): sha(Path(__file__).read_bytes())}
    for path in (SPEC / "SOURCE.json", ROOT / "internal/protocol/gen/oracle_vectors.py",
                 ROOT / "internal/protocol/gen/provenance.py", SPEC / "vectors/official-python.json"):
        inputs[path.relative_to(ROOT).as_posix()] = sha(path.read_bytes())
    tx_inputs = [
        ("ttSignature/RightVRSTest.json", mod.LegacyTransaction, 0, 21000),
        ("ttEIP2930/accessListStorage32Bytes.json", mod.AccessListTransaction, 1, 25300),
    ]
    transactions, tx_bytes, receipt_bytes, receipts = [], [], [], []
    cumulative = 0
    for name, cls, kind, gas in tx_inputs:
        path = SPEC / "vectors/ethereum-tests/TransactionTests" / name
        inputs[path.relative_to(ROOT).as_posix()] = sha(path.read_bytes())
        fixture, = json.loads(path.read_bytes()).values()
        raw = bytes.fromhex(fixture["txbytes"].removeprefix("0x"))
        official = fixture["result"]["Shanghai"]
        assert data(hash_module.keccak256(raw)) == official["hash"]
        tx = rlp.decode_to(cls, raw[1:] if kind else raw)
        tx_bytes.append(raw)
        row = {"type": hex(kind), "nonce": hex(tx.nonce), "gasPrice": hex(tx.gas_price),
               "gas": hex(tx.gas), "to": data(tx.to), "value": hex(tx.value),
               "input": data(tx.data), "r": hex(tx.r), "s": hex(tx.s),
               "v": hex(tx.y_parity if kind else tx.v),
               "hash": official["hash"], "from": official["sender"]}
        if kind:
            row.update(chainId=hex(tx.chain_id), yParity=hex(tx.y_parity),
                       accessList=[{"address": data(a.account), "storageKeys": [data(k) for k in a.slots]}
                                   for a in tx.access_list])
        transactions.append(row)
        cumulative += gas
        receipt = mod.Receipt(True, numeric.Uint(cumulative), byte_types.Bytes256(bytes(256)), ())
        encoded = mod.encode_receipt(tx, receipt)
        receipt_bytes.append(encoded if isinstance(encoded, bytes) else rlp.encode(encoded))
        receipts.append({"type": hex(kind), "status": "0x1", "cumulativeGasUsed": hex(cumulative),
                         "gasUsed": hex(gas), "effectiveGasPrice": "0x1", "logsBloom": data(bytes(256)),
                         "logs": [], "transactionHash": official["hash"], "from": official["sender"],
                         "to": data(tx.to), "contractAddress": None})

    withdrawal = mod.Withdrawal(numeric.U64(2), numeric.U64(3), byte_types.Bytes20(bytes([4]) * 20), numeric.U64(5))
    withdrawal_bytes = rlp.encode(withdrawal)
    fixed = json.loads((SPEC / "vectors/official-python.json").read_bytes())
    assert withdrawal_bytes.hex() == next(v["bytes"] for v in fixed["withdrawals"] if v["name"] == "shanghai")
    tx_root, receipt_root, withdrawal_root = (ordered_root(tx_bytes), ordered_root(receipt_bytes), ordered_root([withdrawal_bytes]))
    header = mod.Header(
        parent_hash=byte_types.Bytes32(bytes(32)), ommers_hash=hash_module.keccak256(rlp.encode(())),
        coinbase=byte_types.Bytes20(bytes(20)), state_root=byte_types.Bytes32(bytes(32)),
        transactions_root=tx_root, receipt_root=receipt_root, bloom=byte_types.Bytes256(bytes(256)),
        difficulty=numeric.Uint(0), number=numeric.Uint(42), gas_limit=numeric.Uint(30000000),
        gas_used=numeric.Uint(cumulative), timestamp=numeric.U256(123), extra_data=b"",
        prev_randao=byte_types.Bytes32(bytes(32)), nonce=byte_types.Bytes8(bytes(8)),
        base_fee_per_gas=numeric.Uint(0), withdrawals_root=withdrawal_root,
    )
    header_bytes = rlp.encode(header)
    header_hash = data(hash_module.keccak256(header_bytes))
    for i, (tx, receipt) in enumerate(zip(transactions, receipts)):
        location = {"blockHash": header_hash, "blockNumber": "0x2a", "transactionIndex": hex(i)}
        tx.update(location, blockTimestamp="0x7b")
        receipt.update(location)
    block = {"hash": header_hash, "parentHash": data(header.parent_hash), "sha3Uncles": data(header.ommers_hash),
             "miner": data(header.coinbase), "stateRoot": data(header.state_root), "transactionsRoot": data(tx_root),
             "receiptsRoot": data(receipt_root), "logsBloom": data(header.bloom), "difficulty": "0x0", "number": "0x2a",
             "gasLimit": hex(header.gas_limit), "gasUsed": hex(cumulative), "timestamp": "0x7b", "extraData": "0x",
             "mixHash": data(header.prev_randao), "nonce": data(header.nonce), "baseFeePerGas": "0x0",
             "withdrawalsRoot": data(withdrawal_root), "size": "0x0", "transactions": transactions, "uncles": [],
             "withdrawals": [{"index": "0x2", "validatorIndex": "0x3", "address": data(withdrawal.address), "amount": "0x5"}]}
    result = {"inputs": inputs, "reference": {"eels": "b4520550591e1fdac0d18424f10c7d34e9cb3887",
              "python": list(sys.version_info[:3]), "pycryptodome": Crypto.__version__,
              "crypto_tree_sha256": sha(json.dumps({p.relative_to(runtime).as_posix(): sha(p.read_bytes())
                  for p in sorted((runtime / "Crypto").rglob("*"))
                  if p.is_file() and p.suffix != ".pyc" and "__pycache__" not in p.parts}, sort_keys=True).encode()),
              "scope": "Pinned EELS Header, Receipt, Withdrawal and MPT with Python RLP; synthetic block commitments, no execution-validity claim."},
              "block": block, "receipts": receipts, "header_rlp": data(header_bytes),
              "transaction_bytes": [data(x) for x in tx_bytes], "receipt_bytes": [data(x) for x in receipt_bytes],
              "withdrawal_bytes": data(withdrawal_bytes)}
    encoded = (json.dumps(result, indent=2, sort_keys=True) + "\n").encode()
    target = BASE / "independent-commitments.json"
    if args.check:
        assert target.read_bytes() == encoded, "stale independent commitment vectors"
    else:
        target.write_bytes(encoded)
    print("Checked" if args.check else "Generated", header_hash, "with transaction, receipt and withdrawal roots")


if __name__ == "__main__":
    main()
