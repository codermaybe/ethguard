"""Regression tests for the bounded encoder and signing compiler."""

import ast
import copy
import json
import re
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import generate


class SemanticTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.manifest = json.loads((generate.SPEC / "manifest.json").read_bytes())
        cls.ir = generate.extract(copy.deepcopy(cls.manifest))

    def extract_mutation(self, mutate):
        original = generate.parse

        def parser(path):
            tree = original(path)
            if path.endswith("prague/transactions.py"):
                mutate(tree)
            return tree

        with patch.object(generate, "parse", parser):
            return generate.extract(copy.deepcopy(self.manifest))

    def reapprove_and_generate(self, ir):
        generate.check_review(ir, {"source_ir_sha256": generate.sha(generate.canon(ir))})
        return generate.generate(copy.deepcopy(self.manifest), ir)["codec.gen.go"]

    def signing(self, expression):
        def mutate(tree):
            fn = generate.node(tree, "signing_hash_1559")
            fn.body[-1].value = ast.parse(expression, mode="eval").body

        return self.extract_mutation(mutate)

    def signing_return(self, code):
        prefix = "func generatedSigningHash1559("
        line = next(line for line in code.splitlines() if line.startswith(prefix))
        return line.split(" return ", 1)[1].removesuffix(" }")

    def test_encoder_decorator_rejected_without_review_gate(self):
        def mutate(tree):
            generate.node(tree, "encode_transaction").decorator_list.append(
                ast.Name(id="changed_encoder", ctx=ast.Load())
            )

        with self.assertRaisesRegex(generate.Refused, "encode.*signature|encode.*decorator"):
            self.extract_mutation(mutate)

    def test_nested_rlp_is_encoded_again_after_reapproval(self):
        ir = self.signing("keccak256(rlp.encode(rlp.encode((tx.nonce,))))")
        code = self.reapprove_and_generate(ir)
        self.assertEqual(
            self.signing_return(code),
            "Keccak(rlp.EncodeBytes(rlp.EncodeList(rlp.EncodeUint64(x.Nonce))))",
        )

    def test_reapproved_nested_rlp_executes_with_the_correct_preimage(self):
        ir = self.signing("keccak256(rlp.encode(rlp.encode((tx.nonce,))))")
        expression = self.signing_return(self.reapprove_and_generate(ir))
        expression = expression.replace("Keccak(", "ethprotocol.Keccak(")
        # nonce=1: the inner list is c101; the outer RLP byte string is 82c101.
        # Run the actual generated expression, not a second Python lowering.
        program = """package main
import (
    "github.com/codermaybe/ethguard/internal/ethprotocol"
    "github.com/codermaybe/ethguard/internal/ethprotocol/rlp"
)
func main() {
    x := &ethprotocol.DynamicFeeTx{Nonce: 1}
    got := EXPRESSION
    want := ethprotocol.Keccak([]byte{0x82, 0xc1, 0x01})
    if got != want { panic("nested RLP lost its outer byte-string encoding") }
}
""".replace("EXPRESSION", expression)
        with tempfile.TemporaryDirectory(prefix=".semantic-", dir=Path(__file__).parent) as directory:
            path = Path(directory) / "main.go"
            path.write_text(program, encoding="utf-8")
            result = subprocess.run(
                ["go", "run", str(path.resolve())], cwd=generate.ROOT,
                env=dict(os.environ, GOTOOLCHAIN="local", GOPROXY="off"),
                capture_output=True, encoding="utf-8", timeout=60,
            )
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_rlp_bytes_items_are_encoded_after_reapproval(self):
        ir = self.signing("keccak256(rlp.encode((b'\\x80',)))")
        self.assertEqual(
            self.signing_return(self.reapprove_and_generate(ir)),
            "Keccak(rlp.EncodeList(rlp.EncodeBytes([]byte{128})))",
        )

    def test_encoder_complete_identity_requires_review(self):
        def mutate(tree):
            fn = generate.node(tree, "encode_transaction")
            fn.body[0].value.value += " Explicitly reviewed documentation change."

        changed = self.extract_mutation(mutate)
        self.assertNotEqual(self.ir["encode_ast_sha256"], changed["encode_ast_sha256"])
        self.assertEqual(self.ir["encode_plan"], changed["encode_plan"])
        with self.assertRaisesRegex(generate.Refused, "AST drift"):
            generate.check_review(changed, {"source_ir_sha256": generate.sha(generate.canon(self.ir))})
        self.assertEqual(self.reapprove_and_generate(changed), self.reapprove_and_generate(self.ir))
        plan = changed["encode_plan"]
        self.assertEqual(plan["signature"], "tx: Transaction")
        self.assertEqual(plan["returns"], "LegacyTransaction | Bytes")
        self.assertEqual(plan["decorators"], [])
        self.assertEqual(plan["bindings"]["rlp"], "ethereum_rlp.rlp")
        self.assertEqual(plan["bindings"]["isinstance"], "builtins.isinstance")
        self.assertEqual([c["tag"] for c in plan["cases"]], [0, 1, 2, 3, 4])
        self.assertIn("Unable to encode", plan["fallback"])

    def test_encoder_signature_variants_are_refused(self):
        headers = [
            "def encode_transaction(other: Transaction) -> LegacyTransaction | Bytes:",
            "def encode_transaction(tx) -> LegacyTransaction | Bytes:",
            "def encode_transaction(tx: Bytes) -> LegacyTransaction | Bytes:",
            "def encode_transaction(tx: Transaction):",
            "def encode_transaction(tx: Transaction) -> Bytes:",
            "def encode_transaction(tx: Transaction = None) -> LegacyTransaction | Bytes:",
            "def encode_transaction(tx: Transaction, /) -> LegacyTransaction | Bytes:",
            "def encode_transaction(*, tx: Transaction) -> LegacyTransaction | Bytes:",
            "def encode_transaction(tx: Transaction, *args) -> LegacyTransaction | Bytes:",
            "def encode_transaction(tx: Transaction, **kwargs) -> LegacyTransaction | Bytes:",
            "def encode_transaction(tx: Transaction, *, flag=True) -> LegacyTransaction | Bytes:",
            "async def encode_transaction(tx: Transaction) -> LegacyTransaction | Bytes:",
        ]
        for header in headers:
            with self.subTest(header=header):
                def mutate(tree):
                    old = generate.node(tree, "encode_transaction")
                    new = ast.parse(header + "\n    pass").body[0]
                    new.body = old.body
                    tree.body[tree.body.index(old)] = new

                with self.assertRaises(generate.Refused):
                    self.extract_mutation(mutate)

    def test_encoder_callable_decorators_are_refused(self):
        for decorator in ("staticmethod", "identity", "cache()", "rlp.encode"):
            with self.subTest(decorator=decorator):
                def mutate(tree):
                    generate.node(tree, "encode_transaction").decorator_list = [
                        ast.parse(decorator, mode="eval").body
                    ]

                with self.assertRaisesRegex(generate.Refused, "encode.*decorators"):
                    self.extract_mutation(mutate)

    def test_encoder_bindings_cannot_be_shadowed(self):
        additions = [
            "from unofficial import rlp",
            "import unofficial as rlp",
            "from unofficial import keccak256",
            "from unofficial import Uint",
            "rlp = replacement",
            "isinstance = replacement",
            "Exception = replacement",
            "type = replacement",
            "__builtins__ = replacement",
            "LegacyTransaction = replacement",
            "Transaction = replacement",
            "rlp.encode = replacement",
            "if True:\n    rlp = replacement",
            "def isinstance(*args):\n    return True",
            "from unofficial import *",
        ]
        for addition in additions:
            with self.subTest(addition=addition):
                with self.assertRaises(generate.Refused):
                    self.extract_mutation(lambda tree: tree.body.extend(ast.parse(addition).body))

    def test_replaced_rlp_and_hash_imports_are_refused(self):
        for module in ("ethereum_rlp", "ethereum.crypto.hash"):
            with self.subTest(module=module):
                def mutate(tree):
                    next(n for n in tree.body if isinstance(n, ast.ImportFrom) and n.module == module).module = "unofficial"

                with self.assertRaises(generate.Refused):
                    self.extract_mutation(mutate)

    def test_encoder_dispatch_mutations_are_refused(self):
        def first(tree):
            return generate.node(tree, "encode_transaction").body[-1]

        def fallback(tree):
            branch = first(tree)
            while isinstance(branch, ast.If):
                branch = branch.orelse[0]
            return branch

        def duplicate(tree):
            branch = first(tree)
            branch.orelse = [copy.deepcopy(branch)]

        mutations = {
            "duplicate case": duplicate,
            "duplicate tag": lambda t: setattr(first(t).orelse[0].orelse[0].body[0].value.left, "value", b"\x01"),
            "zero typed tag": lambda t: setattr(first(t).orelse[0].body[0].value.left, "value", b"\x00"),
            "large typed tag": lambda t: setattr(first(t).orelse[0].body[0].value.left, "value", b"\x80"),
            "typed identity": lambda t: setattr(first(t).orelse[0].body[0], "value", ast.Name(id="tx", ctx=ast.Load())),
            "legacy RLP": lambda t: setattr(first(t).body[0], "value", ast.parse("rlp.encode(tx)", mode="eval").body),
            "new statement": lambda t: generate.node(t, "encode_transaction").body.insert(1, ast.parse("pass").body[0]),
            "branch string": lambda t: first(t).body.insert(0, ast.Expr(value=ast.Constant(value="extra"))),
            "wrong condition": lambda t: setattr(first(t).test.func, "id", "other"),
            "wrong fallback": lambda t: setattr(fallback(t), "exc", ast.parse("RuntimeError('changed')", mode="eval").body),
            "bare raise": lambda t: setattr(fallback(t), "exc", None),
            "raise cause": lambda t: setattr(fallback(t), "cause", ast.Name(id="other", ctx=ast.Load())),
        }
        for label, mutate in mutations.items():
            with self.subTest(label=label):
                with self.assertRaises(generate.Refused):
                    self.extract_mutation(mutate)

    def test_encoder_union_must_cover_dispatch_exactly(self):
        def mutate(tree):
            alias = next(n for n in tree.body if isinstance(n, ast.Assign) and n.targets[0].id == "Transaction")
            alias.value = ast.Name(id="LegacyTransaction", ctx=ast.Load())

        with self.assertRaisesRegex(generate.Refused, "encode transaction coverage"):
            self.extract_mutation(mutate)

    def test_supported_signing_compositions_after_reapproval(self):
        cases = {
            "keccak256(rlp.encode(b''))": "Keccak(rlp.EncodeBytes([]byte{}))",
            "keccak256(rlp.encode((rlp.encode((tx.nonce,)),)))":
                "Keccak(rlp.EncodeList(rlp.EncodeBytes(rlp.EncodeList(rlp.EncodeUint64(x.Nonce)))))",
            "keccak256(rlp.encode(b'a' + rlp.encode((tx.nonce,))))":
                "Keccak(rlp.EncodeBytes(append([]byte{97},rlp.EncodeList(rlp.EncodeUint64(x.Nonce))...)))",
            "keccak256(rlp.encode((18446744073709551615,)))":
                "Keccak(rlp.EncodeList(rlp.EncodeUint64(18446744073709551615)))",
            "keccak256(rlp.encode((tx.nonce, tx.chain_id)))":
                "Keccak(rlp.EncodeList(rlp.EncodeUint64(x.Nonce),rlp.EncodeBig(x.ChainID)))",
        }
        # Nested tuples are RLP lists; prefix bytes stay outside the RLP value.
        cases["keccak256(b'a' + rlp.encode((b'b', (Uint(0),))))"] = (
            "Keccak(append([]byte{97},rlp.EncodeList(rlp.EncodeBytes([]byte{98}),"
            "rlp.EncodeList(rlp.EncodeUint64(0)))...))"
        )
        for source, expected in cases.items():
            with self.subTest(source=source):
                ir = self.signing(source)
                with self.assertRaisesRegex(generate.Refused, "AST drift"):
                    generate.check_review(ir, {"source_ir_sha256": generate.sha(generate.canon(self.ir))})
                self.assertEqual(self.signing_return(self.reapprove_and_generate(ir)), expected)

    def test_invalid_signing_contexts_refused_before_review(self):
        expressions = [
            "keccak256((tx.nonce,))",  # A raw tuple is not a byte preimage.
            "keccak256(tx.data)",  # Raw field byte ownership is outside this grammar.
            "keccak256(b'a' + tx.nonce)",
            "keccak256(rlp.encode((tx.nonce,) + (tx.gas,)))",
            "keccak256(rlp.encode(Uint(b'a')))",
            "keccak256(rlp.encode(Uint(rlp.encode((tx.nonce,)))))",
            "keccak256(rlp.encode(keccak256(b'a')))",
            "keccak256(rlp.encode((18446744073709551616,)))",
            "keccak256(rlp.encode((-1,)))",
            "keccak256(rlp.encode((True,)))",
            "rlp.encode((tx.nonce,))",  # Signing functions must return a hash.
            "keccak256(rlp.encode(tx=tx.nonce))",
        ]
        for source in expressions:
            with self.subTest(source=source):
                with self.assertRaisesRegex(generate.Refused, "signing"):
                    self.signing(source)

    def test_reapproval_cannot_bypass_lowering_context_checks(self):
        ir = copy.deepcopy(self.ir)
        sign = next(s for s in ir["signing"] if s["name"] == "signing_hash_1559")
        sign["expression"] = {"op": "keccak256", "argument": {"op": "tuple", "items": []}}
        with self.assertRaisesRegex(generate.Refused, "tuple in bytes context"):
            self.reapprove_and_generate(ir)

    def test_signing_signature_and_decorator_mutations_refused(self):
        def rename_argument(tree):
            generate.node(tree, "signing_hash_155").args.args[1].arg = "other"

        mutations = [
            rename_argument,
            lambda t: generate.node(t, "signing_hash_1559").decorator_list.append(ast.Name(id="identity", ctx=ast.Load())),
            lambda t: setattr(generate.node(t, "signing_hash_1559"), "returns", ast.Name(id="Bytes", ctx=ast.Load())),
            lambda t: generate.node(t, "signing_hash_1559").args.args.clear(),
            lambda t: generate.node(t, "signing_hash_1559").body.insert(1, ast.Expr(value=ast.Constant(value="extra"))),
        ]
        for mutate in mutations:
            with self.subTest(mutate=mutate):
                with self.assertRaisesRegex(generate.Refused, "signing"):
                    self.extract_mutation(mutate)

    def test_pinned_signers_keep_existing_generated_expressions(self):
        generated = self.reapprove_and_generate(self.ir)
        existing = (generate.OUT / "codec.gen.go").read_text(encoding="utf-8")
        # Whitespace is gofmt's responsibility; only compare the six source
        # signers so concurrent metadata pruning doesn't affect this contract.
        actual = [
            line for line in generated.splitlines()
            if line.startswith("func generatedSigningHash")
        ]
        self.assertEqual(len(actual), 6)
        normalized = re.sub(r"\s+", "", existing)
        for signer in actual:
            self.assertIn(re.sub(r"\s+", "", signer), normalized)

    def test_log_metadata_can_be_absent_or_empty(self):
        outputs = []
        for include_log in (False, True):
            manifest = copy.deepcopy(self.manifest)
            manifest["metadataFields"].pop("Log", None)
            if include_log:
                manifest["metadataFields"]["Log"] = {}
            ir = generate.extract(manifest)
            outputs.append(generate.generate(manifest, ir))
        self.assertEqual(outputs[0], outputs[1])


if __name__ == "__main__":
    unittest.main()
