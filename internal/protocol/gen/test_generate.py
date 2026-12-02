"""Compiler contract tests: mutate real source AST in memory, without source-hash gates."""

import ast
import copy
import json
from pathlib import Path
import unittest
from unittest.mock import patch
import generate


class CompilerTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.manifest = json.loads((generate.SPEC / "manifest.json").read_bytes())
        cls.ir = generate.extract(cls.manifest)
        # These unit tests simulate explicit review of an unmodified source IR.
        # The CLI separately checks the on-disk baseline and artifact freshness.
        cls.approved = {"source_ir_sha256": generate.sha(generate.canon(cls.ir))}

    def extract_mutation(self, mutate, suffix="prague/transactions.py"):
        original = generate.parse

        def parser(path):
            tree = original(path)
            if path.endswith(suffix):
                mutate(tree)
            return tree

        with patch.object(generate, "parse", parser):
            return generate.extract(copy.deepcopy(self.manifest))

    def root(self, t):
        return generate.node(t, "FeeMarketTransaction")

    def test_deterministic_extraction(self):
        self.assertEqual(
            generate.canon(self.ir),
            generate.canon(generate.extract(copy.deepcopy(self.manifest))),
        )

    def test_audited_dependency_inventory_and_complete_fingerprints(self):
        expected = {
            "rlp/src/ethereum_rlp/rlp.py",
            "types/ethereum_types/numeric.py",
            "types/ethereum_types/bytes.py",
            "types/ethereum_types/frozen.py",
        }
        dependencies = self.ir["audited_dependency_fingerprints"]
        self.assertEqual(set(dependencies), expected)
        for path, identity in dependencies.items():
            with self.subTest(path=path):
                self.assertEqual(
                    identity["source_sha256"],
                    generate.sha((generate.SPEC / path).read_bytes()),
                )
                self.assertEqual(
                    identity["ast_sha256"],
                    generate.fingerprint(generate.parse(path)),
                )

    def assert_dependency_drift_rejected(self, path, mutate):
        changed = self.extract_mutation(mutate, path)
        before = self.ir["audited_dependency_fingerprints"][path]
        after = changed["audited_dependency_fingerprints"][path]
        # The on-disk bytes are untouched. Only the in-memory module AST changed.
        self.assertEqual(before["source_sha256"], after["source_sha256"])
        self.assertNotEqual(before["ast_sha256"], after["ast_sha256"])
        approved = self.approved
        generate.check_review(self.ir, approved)
        with self.assertRaisesRegex(generate.Refused, "AST drift"):
            generate.check_review(changed, approved)
        # None of the extracted protocol facts changed: the dependency gate alone
        # must detect behavior changes outside the bounded compiler's subset.
        self.assertEqual(
            {
                k: v
                for k, v in changed.items()
                if k != "audited_dependency_fingerprints"
            },
            {
                k: v
                for k, v in self.ir.items()
                if k != "audited_dependency_fingerprints"
            },
        )

    def test_fixed_bytes_constructor_drift_requires_dependency_review(self):
        def mutate(tree):
            method = generate.node(generate.node(tree, "FixedBytes"), "__new__")
            method.body = ast.parse("raise ValueError('changed constructor')").body

        self.assert_dependency_drift_rejected("types/ethereum_types/bytes.py", mutate)

    def test_numeric_base_drift_requires_dependency_review(self):
        def mutate(tree):
            method = generate.node(generate.node(tree, "Unsigned"), "__init__")
            method.body = ast.parse("raise ValueError('changed constructor')").body

        self.assert_dependency_drift_rejected("types/ethereum_types/numeric.py", mutate)

    def test_frozen_decorator_drift_requires_dependency_review(self):
        def mutate(tree):
            generate.node(tree, "slotted_freezable").body = ast.parse("return cls").body

        self.assert_dependency_drift_rejected("types/ethereum_types/frozen.py", mutate)

    def test_rlp_implementation_drift_requires_dependency_review(self):
        def mutate(tree):
            generate.node(tree, "encode").body = ast.parse("return b''").body

        self.assert_dependency_drift_rejected("rlp/src/ethereum_rlp/rlp.py", mutate)

    def test_generation_preserves_reviewed_ir(self):
        ir = copy.deepcopy(self.ir)
        original = generate.canon(ir)
        generate.generate(copy.deepcopy(self.manifest), ir)
        self.assertEqual(generate.canon(ir), original)
        generate.check_review(ir, self.approved)

    def test_unknown_class_statement(self):
        with self.assertRaisesRegex(generate.Refused, "unsupported class member"):
            self.extract_mutation(
                lambda t: self.root(t).body.append(ast.parse("if True:\n pass").body[0])
            )

    def test_new_field_cannot_be_silently_skipped(self):
        with self.assertRaisesRegex(generate.Refused, "unmapped source field"):
            self.extract_mutation(
                lambda t: self.root(t).body.append(ast.parse("new_field: Uint").body[0])
            )

    def test_unknown_type_does_not_inherit_go_override(self):
        def mutate(t):
            next(
                n
                for n in self.root(t).body
                if isinstance(n, ast.AnnAssign) and n.target.id == "nonce"
            ).annotation = ast.Name(id="MysteryUint", ctx=ast.Load())

        with self.assertRaisesRegex(generate.Refused, "MysteryUint"):
            self.extract_mutation(mutate)

    def test_unsupported_signing_expression(self):
        def mutate(t):
            generate.node(t, "signing_hash_1559").body[-1].value.args[0].op = ast.Mult()

        with self.assertRaisesRegex(generate.Refused, "unknown signing expression"):
            self.extract_mutation(mutate)

    def test_unknown_signing_field(self):
        def mutate(t):
            n = generate.node(t, "signing_hash_1559")
            next(
                n
                for n in ast.walk(n)
                if isinstance(n, ast.Attribute) and ast.unparse(n.value) == "tx"
            ).attr = "does_not_exist"

        with self.assertRaisesRegex(generate.Refused, "unknown signing field"):
            self.extract_mutation(mutate)

    def test_supported_semantic_drift_requires_approval(self):
        def mutate(t):
            n = generate.node(t, "signing_hash_1559")
            seq = next(n for n in ast.walk(n) if isinstance(n, ast.Tuple))
            seq.elts[0], seq.elts[1] = seq.elts[1], seq.elts[0]

        changed = self.extract_mutation(mutate)
        approved = self.approved["source_ir_sha256"]
        with self.assertRaisesRegex(generate.Refused, "AST drift"):
            generate.check_review(changed, {"source_ir_sha256": approved})

    def test_known_type_width_drift_changes_review(self):
        def mutate(t):
            next(
                n
                for n in self.root(t).body
                if isinstance(n, ast.AnnAssign) and n.target.id == "chain_id"
            ).annotation = ast.Name(id="U256", ctx=ast.Load())

        changed = self.extract_mutation(mutate)
        with self.assertRaisesRegex(generate.Refused, "AST drift"):
            generate.check_review(
                changed, {"source_ir_sha256": generate.sha(generate.canon(self.ir))}
            )

    def test_import_rebinding_is_rejected(self):
        def mutate(t):
            n = next(
                n
                for n in t.body
                if isinstance(n, ast.ImportFrom)
                and n.module == "ethereum_types.numeric"
            )
            n.module = "unofficial.numeric"

        with self.assertRaisesRegex(generate.Refused, "unclosed type module"):
            self.extract_mutation(mutate)

    def test_alias_source_drift_changes_review(self):
        def mutate(t):
            n = next(
                n
                for n in t.body
                if isinstance(n, ast.Assign)
                and any(
                    isinstance(v, ast.Name) and v.id == "Address" for v in n.targets
                )
            )
            n.value = ast.Name(id="Bytes32", ctx=ast.Load())

        changed = self.extract_mutation(mutate, "ethereum/state.py")
        with self.assertRaisesRegex(generate.Refused, "AST drift"):
            generate.check_review(
                changed, {"source_ir_sha256": generate.sha(generate.canon(self.ir))}
            )

    def test_unused_naming_mapping(self):
        m = copy.deepcopy(self.manifest)
        m["names"]["transactions"]["unused"] = "Unused"
        with self.assertRaisesRegex(generate.Refused, "unused name mapping"):
            generate.extract(m)

    def test_unused_representation_mapping(self):
        m = copy.deepcopy(self.manifest)
        m["representations"]["ImaginaryUint"] = "uint64"
        with self.assertRaisesRegex(generate.Refused, "unused representation"):
            generate.generate(m, generate.extract(m))

    def test_unused_field_override(self):
        m = copy.deepcopy(self.manifest)
        m["fieldRepresentations"]["Header"]["unknown"] = "uint64"
        with self.assertRaisesRegex(generate.Refused, "unused field representation"):
            generate.extract(m)

    def test_unknown_manifest_key(self):
        m = copy.deepcopy(self.manifest)
        m["silentlyIgnore"] = True
        with self.assertRaisesRegex(generate.Refused, "manifest key"):
            generate.extract(m)

    def test_generated_field_collision(self):
        m = copy.deepcopy(self.manifest)
        m["names"]["Header"]["number"] = "Difficulty"
        with self.assertRaisesRegex(generate.Refused, "field collision"):
            generate.extract(m)

    def test_header_reordering_is_rejected(self):
        def mutate(t):
            n = generate.node(t, "Header")
            fs = [i for i, x in enumerate(n.body) if isinstance(x, ast.AnnAssign)]
            n.body[fs[0]], n.body[fs[1]] = n.body[fs[1]], n.body[fs[0]]

        with self.assertRaisesRegex(generate.Refused, "header prefix mismatch"):
            self.extract_mutation(mutate, "london/blocks.py")

    def test_envelope_mismatch(self):
        def mutate(t):
            n = generate.node(t, "decode_transaction")
            conditions = [
                n
                for n in ast.walk(n)
                if isinstance(n, ast.Compare) and ast.unparse(n.left) == "tx[0]"
            ]
            conditions[0].comparators[0] = ast.Constant(value=9)

        with self.assertRaisesRegex(generate.Refused, "tag mismatch"):
            self.extract_mutation(mutate)

    def test_unused_historical_alias(self):
        m = copy.deepcopy(self.manifest)
        m["headerHistoricalNames"]["unseen"] = "prev_randao"
        with self.assertRaisesRegex(generate.Refused, "unused historical"):
            generate.extract(m)

    def test_unknown_go_representation(self):
        m = copy.deepcopy(self.manifest)
        m["fieldRepresentations"]["Header"]["gas_limit"] = "uint128"
        with self.assertRaisesRegex(generate.Refused, "unsupported Go representation"):
            generate.extract(m)

    def test_decoder_inserted_statement_rejected_without_review_gate(self):
        def mutate(tree):
            function = generate.node(tree, "decode_transaction")
            function.body.insert(1, ast.parse("side_effect(tx)").body[0])

        with self.assertRaisesRegex(generate.Refused, "decode outer statements"):
            self.extract_mutation(mutate)

    def test_decoder_branch_statement_rejected(self):
        def mutate(tree):
            function = generate.node(tree, "decode_transaction")
            outer = generate.body(function)[0]
            outer.body[1].body.insert(0, ast.parse("side_effect(tx)").body[0])

        with self.assertRaisesRegex(generate.Refused, "decode typed branch statements"):
            self.extract_mutation(mutate)

    def test_decoder_empty_guard_change_rejected(self):
        def mutate(tree):
            function = generate.node(tree, "decode_transaction")
            outer = generate.body(function)[0]
            outer.body[0].test = ast.parse("len(tx) < 2", mode="eval").body

        with self.assertRaisesRegex(generate.Refused, "decode empty guard condition"):
            self.extract_mutation(mutate)

    def test_decoder_identity_fallback_change_rejected(self):
        def mutate(tree):
            function = generate.node(tree, "decode_transaction")
            outer = generate.body(function)[0]
            outer.orelse[0].value = ast.Constant(value=None)

        with self.assertRaisesRegex(generate.Refused, "decode legacy fallback value"):
            self.extract_mutation(mutate)

    def test_decoder_unknown_tag_fallback_change_rejected(self):
        def mutate(tree):
            function = generate.node(tree, "decode_transaction")
            outer = generate.body(function)[0]
            branch = outer.body[1]
            while isinstance(branch, ast.If):
                branch = branch.orelse[0]
            branch.exc = ast.parse("RuntimeError(tx[0])", mode="eval").body

        with self.assertRaisesRegex(generate.Refused, "decode unknown type exception"):
            self.extract_mutation(mutate)

    def test_duplicate_root(self):
        m = copy.deepcopy(self.manifest)
        m["roots"].append(copy.deepcopy(m["roots"][0]))
        with self.assertRaisesRegex(generate.Refused, "duplicate root"):
            generate.extract(m)


class RuntimeTests(unittest.TestCase):
    def test_python_311_patch_versions_accepted(self):
        for version in ((3, 11, 0), (3, 11, 9), (3, 11, 99)):
            with self.subTest(version=version):
                with patch.object(generate.sys, "version_info", version):
                    generate.require_python()

    def test_other_python_minors_refused_before_artifact_io(self):
        for version in ((3, 10, 16), (3, 12, 0), (3, 13, 0), (4, 0, 0)):
            with self.subTest(version=version):
                with (
                    patch.object(generate.sys, "version_info", version),
                    patch.object(Path, "read_bytes") as read,
                    patch.object(Path, "write_bytes") as write,
                ):
                    with self.assertRaisesRegex(
                        generate.Refused, "Python 3.11.x required"
                    ):
                        generate.main()
                    read.assert_not_called()
                    write.assert_not_called()

    def test_extract_rejects_other_python_minors(self):
        with patch.object(generate.sys, "version_info", (3, 12, 0)):
            with self.assertRaisesRegex(generate.Refused, "Python 3.11.x required"):
                generate.extract({})


if __name__ == "__main__":
    unittest.main()
