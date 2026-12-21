"""Offline bounded official-source compiler for Python 3.11.x only."""

import ast
import provenance
import copy
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys

sys.dont_write_bytecode = True
SPEC = provenance.SPEC
OUT = SPEC.parent
ROOT = OUT.parents[1]

# These modules are manually audited dependencies, not translated Python code.
# Fingerprint each complete AST so source-identity updates cannot bypass review
# of constructors, decorators, or RLP behavior outside the extracted subset.
AUDITED_DEPENDENCIES = (
    "rlp/src/ethereum_rlp/rlp.py",
    "types/ethereum_types/numeric.py",
    "types/ethereum_types/bytes.py",
    "types/ethereum_types/frozen.py",
)


class Refused(ValueError):
    pass


def need(ok, msg):
    if not ok:
        raise Refused(msg)


def require_python():
    need(
        sys.version_info[:2] == (3, 11),
        "Python 3.11.x required for the reviewed AST format; found "
        + ".".join(str(part) for part in sys.version_info[:3]),
    )


def _check_dependency_lock(spec, source):
    """Bind the verified SOURCE selections to EELS without importing the reference."""
    import tomllib  # Only available after the Python 3.11 gate.

    lock = "archives/eels/uv.lock.txt"

    def drift(reason):
        raise provenance.SourceDrift(f"source dependency identity: {lock}: {reason}")

    artifacts = {a["path"]: a for a in source["artifacts"]}
    locks = [
        path for path, a in artifacts.items()
        if isinstance(a.get("url"), str) and a["url"].endswith("/uv.lock")
    ]
    upstream = "https://raw.githubusercontent.com/ethereum/execution-specs/"
    if locks != [lock] or artifacts[lock]["url"] != f"{upstream}{source.get('eels')}/uv.lock":
        drift("expected one lock from the selected EELS revision")

    # Select by the files consumed, not by the presence of optional pin fields.
    pins = {}
    for path in AUDITED_DEPENDENCIES:
        name = "ethereum-" + path.partition("/")[0]
        archive = artifacts.get(path, {}).get("archive")
        if not isinstance(archive, str) or archive not in artifacts:
            drift(f"{path}: missing {name} archive")
        if name in pins and pins[name]["path"] != archive:
            drift(f"{path}: inconsistent {name} archive")
        pins[name] = artifacts[archive]
    wheels = provenance.reference_wheels(source)
    for path in wheels:
        name = Path(path).name.partition("-")[0].replace("_", "-")
        pins[name] = artifacts[path]
    pins["pycryptodome"] = source["oracle_runtime"]

    for name, pin in pins.items():
        label = pin.get("path", "oracle_runtime")
        if pin.get("name") != name:
            drift(f"{label}: expected {name}")
        if (name != "pycryptodome" or "from_lock" in pin) and pin.get("from_lock") != lock:
            drift(f"{label}: incorrect from_lock")
        for field in ("version", "url", "sha256"):
            if not isinstance(pin.get(field), str) or not pin[field]:
                drift(f"{label}: invalid {field}")

    try:
        with (spec / lock).open("rb") as file:
            packages = tomllib.load(file)["package"]
        for package in packages:
            name = package["name"]
            pin = pins.get(name)
            if pin is None or package["version"] != pin["version"]:
                continue
            files = (
                package["wheels"]
                if name == "pycryptodome" or pin["path"] in wheels
                else (package["sdist"],)
            )
            if any(
                dist["url"] == pin["url"] and dist["hash"] == "sha256:" + pin["sha256"]
                for dist in files
            ):
                del pins[name]
    except (OSError, ValueError, KeyError, TypeError) as error:
        raise provenance.SourceDrift(f"source dependency identity: {lock}: {error}") from error
    if pins:
        drift("no matching version, URL and sha256 for " + ", ".join(pins))


def sha(data):
    return hashlib.sha256(data).hexdigest()


def canon(value):
    return (json.dumps(value, sort_keys=True, indent=2) + "\n").encode()


def body(n):
    return [
        x
        for x in n.body
        if not (
            isinstance(x, ast.Expr)
            and isinstance(x.value, ast.Constant)
            and isinstance(x.value.value, str)
        )
    ]


def one(values, label):
    need(len(values) == 1, f"{label}: expected one, got {len(values)}")
    return values[0]


def node(tree, name):
    return one(
        [
            n
            for n in tree.body
            if isinstance(n, (ast.ClassDef, ast.FunctionDef)) and n.name == name
        ],
        name,
    )


def parse(path):
    return ast.parse((SPEC / path).read_text(encoding="utf-8"))


def fingerprint(n):
    return sha(ast.dump(n, include_attributes=False).encode())


def fields(n):
    need(not n.bases and not n.keywords, "unsupported class inheritance " + n.name)
    need(
        [ast.unparse(x) for x in n.decorator_list]
        == ["final", "slotted_freezable", "dataclass"],
        "unsupported decorators " + n.name,
    )
    out = []
    for x in body(n):
        need(
            isinstance(x, ast.AnnAssign)
            and isinstance(x.target, ast.Name)
            and x.value is None
            and x.simple == 1,
            "unsupported class member " + n.name,
        )
        need(x.target.id not in [f["name"] for f in out], "duplicate field")
        out.append(
            {
                "name": x.target.id,
                "annotation": ast.unparse(x.annotation),
                "line": x.lineno,
            }
        )
    return out


def validate_manifest(m):
    expected = {
        "format",
        "policy",
        "roots",
        "names",
        "representations",
        "fieldRepresentations",
        "headerForks",
        "headerHistoricalNames",
        "binaryBigIntBits",
        "compatibility",
        "metadataFields",
        "metadataReason",
        "scalarTypes",
    }
    need(set(m) == expected, "unknown/missing manifest key")
    need(
        m["format"] == 1 and m["policy"] and m["metadataReason"],
        "manifest version/reason",
    )
    need(
        len(m["roots"]) == len({(r["file"], r["symbol"]) for r in m["roots"]}),
        "duplicate root",
    )
    need(len(m["roots"]) == len({r["go"] for r in m["roots"]}), "Go root collision")
    need(
        set(m["scalarTypes"]) == {"Hash", "Address", "Bloom", "BlockNonce"},
        "scalar representation roots",
    )
    for r in m["roots"]:
        need(
            set(r) == {"file", "symbol", "go"}
            and re.fullmatch("[A-Z][A-Za-z0-9]*", r["go"]),
            "invalid root/mapping",
        )
    roots = {r["go"] for r in m["roots"]}
    need(set(m["names"]) <= roots | {"transactions"}, "unused name section")
    need(set(m["fieldRepresentations"]) <= roots, "unused field representation root")
    need(set(m["metadataFields"]) <= roots, "unused metadata root")
    need(
        len(m["headerForks"]) == len(set(m["headerForks"])) and m["headerForks"],
        "duplicate/empty forks",
    )
    need(
        len({v["id"] for v in m["compatibility"]}) == len(m["compatibility"]),
        "duplicate compatibility rule",
    )
    for c in m["compatibility"]:
        need(set(c) == {"id", "reason"} and c["reason"], "compatibility rule shape")
    for name, bits in m["binaryBigIntBits"].items():
        need(
            name in roots and type(bits) is int and bits >= 0,
            "invalid binary width policy",
        )
    supported = {
        "Hash",
        "Address",
        "Bloom",
        "BlockNonce",
        "[]byte",
        "*big.Int",
        "uint64",
        "uint8",
        "*Address",
        "uint",
        "bool",
    }
    for mapping in [
        m["representations"],
        *m["fieldRepresentations"].values(),
        *m["metadataFields"].values(),
    ]:
        need(
            all(value in supported for value in mapping.values()),
            "unsupported Go representation",
        )


class TypeResolver:
    def __init__(self):
        self.facts = {}
        self.loading = set()

    def module_path(self, module):
        if module.startswith("ethereum_types."):
            return "types/ethereum_types/" + module.split(".")[-1] + ".py"
        if module.startswith("ethereum."):
            return "eels/src/" + module.replace(".", "/") + ".py"
        raise Refused("unclosed type module " + module)

    def resolve(self, module, annotation):
        e = ast.parse(annotation, mode="eval").body
        if isinstance(e, ast.BinOp) and isinstance(e.op, ast.BitOr):
            return {
                "kind": "union",
                "variants": [
                    self.resolve(module, ast.unparse(e.left)),
                    self.resolve(module, ast.unparse(e.right)),
                ],
            }
        if isinstance(e, ast.Subscript):
            need(
                ast.unparse(e.value) == "Tuple"
                and isinstance(e.slice, ast.Tuple)
                and len(e.slice.elts) == 2
                and isinstance(e.slice.elts[1], ast.Constant)
                and e.slice.elts[1].value is Ellipsis,
                "unknown annotation syntax " + annotation,
            )
            t = parse(self.module_path(module))
            need(
                any(
                    isinstance(n, ast.ImportFrom)
                    and n.module == "typing"
                    and any(a.name == "Tuple" and a.asname is None for a in n.names)
                    for n in t.body
                ),
                "unbound Tuple",
            )
            return {
                "kind": "sequence",
                "element": self.resolve(module, ast.unparse(e.slice.elts[0])),
            }
        need(isinstance(e, ast.Name), "unknown annotation " + annotation)
        if e.id in ("bool", "bytes"):
            return {"kind": "builtin", "name": e.id}
        path = self.module_path(module)
        tree = parse(path)
        name = e.id
        for n in tree.body:
            if isinstance(n, ast.ImportFrom):
                for a in n.names:
                    if (a.asname or a.name) == name:
                        imported = n.module or ""
                        if n.level:
                            imported = ".".join(module.split(".")[: -n.level]) + (
                                "." + imported if imported else ""
                            )
                        return self.resolve(imported, a.name)
        full = module + "." + name
        if full in self.facts:
            return {"kind": "ref", "name": full}
        need(full not in self.loading, "recursive type " + full)
        self.loading.add(full)
        cls = [n for n in tree.body if isinstance(n, ast.ClassDef) and n.name == name]
        if cls:
            n = one(cls, full)
            bases = [ast.unparse(v) for v in n.bases]
            if not bases:
                fact = {
                    "kind": "record",
                    "fields": [
                        {**f, "type": self.resolve(module, f["annotation"])}
                        for f in fields(n)
                    ],
                }
            elif module == "ethereum_types.bytes" and bases == ["FixedBytes"]:
                values = [
                    x.value
                    for x in n.body
                    if isinstance(x, ast.Assign)
                    and any(
                        isinstance(t, ast.Name) and t.id == "LENGTH" for t in x.targets
                    )
                ]
                value = one(values, full + ".LENGTH")
                need(
                    isinstance(value, ast.Constant) and type(value.value) is int,
                    "unknown byte length",
                )
                fact = {"kind": "fixed_bytes", "length": value.value}
            elif module == "ethereum_types.numeric" and bases == ["FixedUnsigned"]:
                values = [
                    x.value
                    for x in tree.body
                    if isinstance(x, ast.Assign)
                    and len(x.targets) == 1
                    and ast.unparse(x.targets[0]) == name + ".MAX_VALUE"
                ]
                widths = []
                for v in values:
                    need(
                        isinstance(v, ast.Call)
                        and isinstance(v.func, ast.Name)
                        and v.func.id in (name, "_" + name)
                        and len(v.args) == 1
                        and not v.keywords,
                        "unknown maximum constructor",
                    )
                    v = v.args[0]
                    need(
                        isinstance(v, ast.Call)
                        and ast.unparse(v.func) == "_max_value"
                        and len(v.args) == 1
                        and not v.keywords
                        and isinstance(v.args[0], ast.Constant)
                        and type(v.args[0].value) is int,
                        "unknown numeric width",
                    )
                    widths.append(v.args[0].value)
                need(widths and len(set(widths)) == 1, "ambiguous numeric width")
                fact = {"kind": "fixed_uint", "bits": widths[0]}
            elif (
                module == "ethereum_types.numeric"
                and name == "Uint"
                and bases == ["Unsigned"]
            ):
                method = one(
                    [
                        x
                        for x in n.body
                        if isinstance(x, ast.FunctionDef) and x.name == "_in_range"
                    ],
                    "Uint._in_range",
                )
                bb = body(method)
                need(
                    len(bb) == 1
                    and isinstance(bb[0], ast.Return)
                    and ast.unparse(bb[0].value) == "value >= 0",
                    "unknown Uint predicate",
                )
                fact = {"kind": "unsigned_unbounded"}
            else:
                raise Refused("unsupported type class " + full)
        else:
            aliases = [
                n
                for n in tree.body
                if isinstance(n, ast.Assign)
                and len(n.targets) == 1
                and isinstance(n.targets[0], ast.Name)
                and n.targets[0].id == name
            ]
            n = one(aliases, full)
            fact = {
                "kind": "alias",
                "target": self.resolve(module, ast.unparse(n.value)),
            }
        self.facts[full] = {
            **fact,
            "file": path,
            "line": n.lineno,
            "ast_sha256": fingerprint(n),
        }
        self.loading.remove(full)
        return {"kind": "ref", "name": full}


def exact_ast(value, expression, label):
    need(
        isinstance(value, ast.AST)
        and ast.dump(value, include_attributes=False)
        == ast.dump(ast.parse(expression, mode="eval").body, include_attributes=False),
        label,
    )


def function_body(function):
    """Only a leading docstring is inert in the supported function grammar."""
    statements = list(function.body)
    if (
        statements
        and isinstance(statements[0], ast.Expr)
        and isinstance(statements[0].value, ast.Constant)
        and isinstance(statements[0].value.value, str)
    ):
        statements = statements[1:]
    return statements


def plain_signature(function, names, label):
    need(isinstance(function, ast.FunctionDef), label + " definition")
    args = function.args
    need(
        isinstance(function, ast.FunctionDef)
        and not function.decorator_list
        and [a.arg for a in args.args] == names
        and not args.posonlyargs
        and not args.kwonlyargs
        and not args.kwarg
        and not args.vararg
        and not args.defaults
        and not args.kw_defaults
        and function.type_comment is None
        and all(a.type_comment is None for a in args.args),
        label + " signature/decorators",
    )


def transaction_bindings(tree):
    """Close module bindings without executing source or interpreting Python.

    The pinned module has imports, definitions, and name-only union aliases.
    Reject shadowing and executable module statements instead of guessing their
    effects on the dispatchers' global names.
    """
    module = "ethereum.forks.prague.transactions"
    bindings = {}
    builtins = {
        name: "builtins." + name
        for name in ("isinstance", "Exception", "type", "len")
    }

    def bind(name, target):
        need(
            name not in bindings and name not in builtins and name != "__builtins__",
            "transaction binding redefinition " + name,
        )
        bindings[name] = target

    def union_names(value):
        if isinstance(value, ast.Name):
            return
        need(
            isinstance(value, ast.BinOp) and isinstance(value.op, ast.BitOr),
            "unsupported transaction alias",
        )
        union_names(value.left)
        union_names(value.right)

    for statement in tree.body:
        if isinstance(statement, ast.ImportFrom):
            need(
                all(a.name != "*" for a in statement.names),
                "transaction wildcard import",
            )
            source = statement.module or ""
            if statement.level:
                need(
                    statement.level < len(module.split(".")),
                    "transaction relative import",
                )
                source = ".".join(module.split(".")[: -statement.level]) + (
                    "." + source if source else ""
                )
            for alias in statement.names:
                bind(alias.asname or alias.name, source + "." + alias.name)
        elif isinstance(statement, ast.Import):
            for alias in statement.names:
                bind(
                    alias.asname or alias.name.split(".")[0],
                    alias.name if alias.asname else alias.name.split(".")[0],
                )
        elif isinstance(statement, (ast.FunctionDef, ast.ClassDef)):
            bind(statement.name, module + "." + statement.name)
        elif isinstance(statement, ast.Assign):
            need(
                len(statement.targets) == 1
                and isinstance(statement.targets[0], ast.Name),
                "unsupported transaction assignment",
            )
            union_names(statement.value)
            bind(statement.targets[0].id, module + "." + statement.targets[0].id)
        else:
            need(
                isinstance(statement, ast.Expr)
                and isinstance(statement.value, ast.Constant)
                and isinstance(statement.value.value, str),
                "unsupported transaction module statement",
            )
    expected = {
        "rlp": "ethereum_rlp.rlp",
        "Bytes": "ethereum_types.bytes.Bytes",
        "Uint": "ethereum_types.numeric.Uint",
        "U64": "ethereum_types.numeric.U64",
        "Hash32": "ethereum.crypto.hash.Hash32",
        "keccak256": "ethereum.crypto.hash.keccak256",
        "InvalidBlock": "ethereum.exceptions.InvalidBlock",
        "TransactionTypeError": "ethereum.forks.prague.exceptions.TransactionTypeError",
    }
    for name, target in expected.items():
        need(bindings.get(name) == target, "unreviewed transaction binding " + name)
    return {**bindings, **builtins}


def extract_encoder(function, bindings, records, tree):
    plain_signature(function, ["tx"], "encode function")
    exact_ast(function.args.args[0].annotation, "Transaction", "encode input type")
    exact_ast(function.returns, "LegacyTransaction | Bytes", "encode return type")
    branch = one(function_body(function), "encode dispatcher statements")
    need(isinstance(branch, ast.If), "encode dispatcher shape")
    tags, envelopes, cases = {}, {}, []
    selected = {
        r["symbol"] for r in records
        if r["file"].endswith("prague/transactions.py")
    }
    while isinstance(branch, ast.If):
        condition = branch.test
        need(
            isinstance(condition, ast.Call)
            and len(condition.args) == 2
            and not condition.keywords
            and isinstance(condition.args[1], ast.Name),
            "encode dispatch condition",
        )
        exact_ast(condition.func, "isinstance", "encode dispatch binding")
        exact_ast(condition.args[0], "tx", "encode dispatch argument")
        name = condition.args[1].id
        need(name in selected, "unselected encoder type " + name)
        need(name not in tags, "duplicate encoder branch " + name)
        need(
            bindings.get(name) == "ethereum.forks.prague.transactions." + name,
            "encode class binding " + name,
        )
        result = one(branch.body, "encode branch statements")
        need(isinstance(result, ast.Return), "encode branch return")
        value = result.value
        if name == "LegacyTransaction":
            exact_ast(value, "tx", "encode legacy identity")
            tag = 0
        else:
            need(
                isinstance(value, ast.BinOp)
                and isinstance(value.op, ast.Add)
                and isinstance(value.left, ast.Constant)
                and type(value.left.value) is bytes
                and len(value.left.value) == 1
                and 0 < value.left.value[0] < 128,
                "unknown envelope expression",
            )
            exact_ast(value.right, "rlp.encode(tx)", "encode payload expression")
            tag = value.left.value[0]
        need(tag not in tags.values(), "duplicate encoder tag")
        tags[name] = tag
        envelopes[name] = ast.dump(value, include_attributes=False)
        cases.append({
            "target": name,
            "tag": tag,
            "action": "identity" if tag == 0 else "typed_rlp",
        })
        branch = one(branch.orelse, "encode fallthrough shape")
    need("LegacyTransaction" in tags, "encode missing legacy branch")
    need(isinstance(branch, ast.Raise) and branch.cause is None, "encode fallback")
    exact_ast(
        branch.exc,
        'Exception(f"Unable to encode transaction of type {type(tx)}")',
        "encode fallback exception",
    )
    alias = one(
        [
            n for n in tree.body
            if isinstance(n, ast.Assign)
            and isinstance(n.targets[0], ast.Name)
            and n.targets[0].id == "Transaction"
        ],
        "encode Transaction alias",
    )

    def members(value):
        if isinstance(value, ast.Name):
            return [value.id]
        need(
            isinstance(value, ast.BinOp) and isinstance(value.op, ast.BitOr),
            "encode Transaction union",
        )
        return members(value.left) + members(value.right)

    variants = members(alias.value)
    need(
        len(variants) == len(tags) and set(variants) == set(tags),
        "encode transaction coverage",
    )
    names = set(tags) | {
        "Transaction", "Bytes", "rlp", "isinstance", "Exception", "type", function.name
    }
    return tags, envelopes, {
        "signature": ast.unparse(function.args),
        "returns": ast.unparse(function.returns),
        "decorators": [],
        "bindings": {name: bindings[name] for name in sorted(names)},
        "transaction_alias_ast_sha256": fingerprint(alias),
        "cases": cases,
        "fallback": ast.dump(branch, include_attributes=False),
    }


def check_signing_expression(expression, context="hash"):
    """Finite grammar: hash(bytes), bytes concatenation, and RLP values.

    RLP returns bytes, including when nested inside another RLP value. Hashes
    inside values and raw fields in byte contexts need additional type/ownership
    rules and are deliberately outside this compiler's supported grammar.
    """
    op = expression["op"]
    if context == "hash":
        need(op == "keccak256", "signing result must be keccak256(bytes)")
        check_signing_expression(expression["argument"], "bytes")
    elif op == "bytes":
        return
    elif op == "rlp.encode":
        check_signing_expression(expression["argument"], "value")
    elif op == "concat":
        check_signing_expression(expression["left"], "bytes")
        check_signing_expression(expression["right"], "bytes")
    elif context == "value" and op == "tuple":
        for item in expression["items"]:
            check_signing_expression(item, "value")
    elif context == "value" and op in ("field", "argument"):
        return
    elif context == "value" and op == "integer":
        need(
            type(expression["value"]) is int and 0 <= expression["value"] < 2**64,
            "unsupported signing integer",
        )
    elif context == "value" and op == "Uint":
        need(
            expression["argument"]["op"] in ("integer", "argument"),
            "unsupported signing Uint conversion",
        )
        check_signing_expression(expression["argument"], "value")
    else:
        raise Refused("unsupported signing " + op + " in " + context + " context")


def extract_decoder(function, bindings):
    """Compile the complete supported EELS transaction dispatcher structure.

    Only the function docstring is non-executable. Every other statement is
    consumed by this grammar; digest reapproval cannot permit new control flow.
    """
    args = function.args
    need(
        not function.decorator_list
        and len(args.args) == 1
        and args.args[0].arg == "tx"
        and not args.posonlyargs
        and not args.kwonlyargs
        and not args.kwarg
        and not args.vararg
        and not args.defaults
        and not args.kw_defaults,
        "decode function signature",
    )
    exact_ast(args.args[0].annotation, "LegacyTransaction | Bytes", "decode input type")
    exact_ast(function.returns, "Transaction", "decode return type")
    need(bindings.get("Bytes") == "ethereum_types.bytes.Bytes", "decode Bytes binding")
    need(bindings.get("rlp") == "ethereum_rlp.rlp", "decode RLP binding")
    need(
        bindings.get("InvalidBlock") == "ethereum.exceptions.InvalidBlock",
        "decode empty error binding",
    )
    statements = list(function.body)
    if (
        statements
        and isinstance(statements[0], ast.Expr)
        and isinstance(statements[0].value, ast.Constant)
        and isinstance(statements[0].value.value, str)
    ):
        statements = statements[1:]
    outer = one(statements, "decode outer statements")
    need(isinstance(outer, ast.If), "decode outer isinstance guard")
    exact_ast(outer.test, "isinstance(tx, Bytes)", "decode outer isinstance condition")
    fallback = one(outer.orelse, "decode legacy fallback")
    need(isinstance(fallback, ast.Return), "decode legacy fallback statement")
    exact_ast(fallback.value, "tx", "decode legacy fallback value")
    need(len(outer.body) == 2, "decode bytes block statements")
    empty, branch = outer.body
    need(isinstance(empty, ast.If) and not empty.orelse, "decode empty guard shape")
    exact_ast(empty.test, "len(tx) == 0", "decode empty guard condition")
    reject_empty = one(empty.body, "decode empty rejection")
    need(
        isinstance(reject_empty, ast.Raise) and reject_empty.cause is None,
        "decode empty rejection statement",
    )
    exact_ast(
        reject_empty.exc, 'InvalidBlock("empty transaction")', "decode empty exception"
    )
    cases = []
    while isinstance(branch, ast.If):
        condition = branch.test
        need(
            isinstance(condition, ast.Compare)
            and len(condition.ops) == 1
            and isinstance(condition.ops[0], ast.Eq)
            and len(condition.comparators) == 1,
            "decode type condition",
        )
        exact_ast(condition.left, "tx[0]", "decode tag position")
        tag = condition.comparators[0]
        need(
            isinstance(tag, ast.Constant)
            and type(tag.value) is int
            and 0 < tag.value < 128,
            "decode type tag",
        )
        result = one(branch.body, "decode typed branch statements")
        need(isinstance(result, ast.Return), "decode typed return")
        call = result.value
        need(
            isinstance(call, ast.Call)
            and len(call.args) == 2
            and not call.keywords
            and isinstance(call.args[0], ast.Name),
            "decode invocation",
        )
        exact_ast(call.func, "rlp.decode_to", "decode invocation binding")
        exact_ast(call.args[1], "tx[1:]", "decode payload slice")
        cases.append(
            {
                "tag": tag.value,
                "target": call.args[0].id,
                "payload_offset": call.args[1].slice.lower.value,
            }
        )
        branch = one(branch.orelse, "decode typed fallthrough")
    need(
        isinstance(branch, ast.Raise) and branch.cause is None,
        "decode unknown type fallback",
    )
    exact_ast(
        branch.exc, "TransactionTypeError(tx[0])", "decode unknown type exception"
    )
    need(
        len({v["tag"] for v in cases}) == len(cases)
        and len({v["target"] for v in cases}) == len(cases),
        "duplicate decoder branch",
    )
    return {
        "input": "LegacyTransaction | Bytes",
        "empty_bytes": {
            "action": "reject",
            "exception": "ethereum.exceptions.InvalidBlock",
            "message": reject_empty.exc.args[0].value,
        },
        "typed_cases": cases,
        "unknown_tag": {
            "action": "reject",
            "exception": "ethereum.forks.prague.exceptions.TransactionTypeError",
        },
        "non_bytes": {"action": "identity", "target": "LegacyTransaction"},
        "lowering_policy": "Binary native input adds RLP parsing for the legacy object branch; error identity is mapped by the existing object owner. Blob wrappers are the separately extracted EIP network extension.",
    }


def extract(m):
    require_python()
    validate_manifest(m)
    dependencies = {
        path: {
            "source_sha256": sha((SPEC / path).read_bytes()),
            "ast_sha256": fingerprint(parse(path)),
        }
        for path in AUDITED_DEPENDENCIES
    }
    records = []
    seen = {}
    resolver = TypeResolver()
    used_names = {}
    for root in m["roots"]:
        t = parse(root["file"])
        n = node(t, root["symbol"])
        fs = fields(n)
        bindings = {
            a.asname or a.name: (n.module or "") + "." + a.name
            for n in t.body
            if isinstance(n, ast.ImportFrom) and n.level == 0
            for a in n.names
        }
        for local, qualified in {
            "dataclass": "dataclasses.dataclass",
            "final": "typing.final",
            "slotted_freezable": "ethereum_types.frozen.slotted_freezable",
            "rlp": "ethereum_rlp.rlp",
        }.items():
            need(bindings.get(local) == qualified, "unreviewed source binding " + local)
        names = m["names"].get(root["go"], m["names"]["transactions"])
        # A naming entry cannot hide a missing/new source field.
        need(
            set(names) == {f["name"] for f in fs}
            or names is m["names"]["transactions"],
            "field mapping drift " + root["go"],
        )
        mapping = {}
        name_section = root["go"] if root["go"] in m["names"] else "transactions"
        used_names.setdefault(name_section, set())
        for f in fs:
            need(
                f["name"] in names,
                "unmapped source field " + root["go"] + "." + f["name"],
            )
            mapping[f["name"]] = names[f["name"]]
            used_names[name_section].add(f["name"])
            f["resolved_type"] = resolver.resolve(
                root["file"][len("eels/src/") : -3].replace("/", "."), f["annotation"]
            )
        records.append(dict(root, fields=fs, names=mapping, ast_sha256=fingerprint(n)))
        seen[root["symbol"]] = root["go"]
    for section, names in m["names"].items():
        need(
            set(names) == used_names.get(section, set()),
            "unused name mapping " + section,
        )
    for r in records:
        overrides = m["fieldRepresentations"].get(r["go"], {})
        need(
            set(overrides) <= {f["name"] for f in r["fields"]},
            "unused field representation " + r["go"],
        )
        targets = list(r["names"].values()) + list(m["metadataFields"].get(r["go"], {}))
        need(len(targets) == len(set(targets)), "Go field collision " + r["go"])
        need(
            all(re.fullmatch("[A-Z][A-Za-z0-9]*", v) for v in targets),
            "invalid Go field name",
        )
    txfile = "eels/src/ethereum/forks/prague/transactions.py"
    tx = parse(txfile)
    # Inventory all transaction dataclasses: an added transaction requires selection.
    inventory = [
        n.name
        for n in tx.body
        if isinstance(n, ast.ClassDef)
        and any(
            isinstance(d, ast.Name) and d.id == "dataclass" for d in n.decorator_list
        )
    ]
    need(
        set(inventory) - {"IntrinsicGasCost"} == set(seen) & set(inventory),
        "transaction class inventory drift",
    )
    bindings = transaction_bindings(tx)
    enc = node(tx, "encode_transaction")
    tags, envelope, encode_plan = extract_encoder(enc, bindings, records, tx)
    dec = node(tx, "decode_transaction")
    decode_plan = extract_decoder(dec, bindings)
    decode_tags = {item["target"]: item["tag"] for item in decode_plan["typed_cases"]}
    need(
        decode_tags == {k: v for k, v in tags.items() if v},
        "encode/decode tag mismatch",
    )
    # Signing functions are inventoried from source, not a handwritten field table.
    signs = []
    for n in tx.body:
        if not isinstance(n, ast.FunctionDef) or not n.name.startswith("signing_hash_"):
            continue
        bb = function_body(n)
        need(
            len(bb) == 1 and isinstance(bb[0], ast.Return),
            "unknown signing body " + n.name,
        )
        args = n.args
        need(len(args.args) in (1, 2), "unknown signing signature")
        plain_signature(
            n, ["tx", "chain_id"] if len(args.args) == 2 else ["tx"],
            "unknown signing",
        )
        need(isinstance(args.args[0].annotation, ast.Name), "unknown signing input type")
        root = args.args[0].annotation.id
        need(root in tags, "unselected signing root")
        exact_ast(n.returns, "Hash32", "unknown signing return type")
        if len(args.args) == 2:
            need(tags[root] == 0, "unsupported typed signing argument")
            exact_ast(args.args[1].annotation, "U64", "unknown signing chain_id type")
        record = one([r for r in records if r["symbol"] == root], root)

        def expr(e):
            if (
                isinstance(e, ast.Attribute)
                and isinstance(e.value, ast.Name)
                and e.value.id == "tx"
            ):
                need(e.attr in record["names"], "unknown signing field " + e.attr)
                return {"op": "field", "name": e.attr}
            if isinstance(e, ast.Name) and e.id in [a.arg for a in args.args[1:]]:
                return {"op": "argument", "name": e.id}
            if isinstance(e, ast.Constant) and isinstance(e.value, bytes):
                return {"op": "bytes", "hex": e.value.hex()}
            if isinstance(e, ast.Constant) and type(e.value) is int:
                return {"op": "integer", "value": e.value}
            if isinstance(e, ast.Tuple):
                return {"op": "tuple", "items": [expr(x) for x in e.elts]}
            if isinstance(e, ast.BinOp) and isinstance(e.op, ast.Add):
                return {"op": "concat", "left": expr(e.left), "right": expr(e.right)}
            if (
                isinstance(e, ast.Call)
                and len(e.args) == 1
                and not e.keywords
                and ast.unparse(e.func) in ("keccak256", "rlp.encode", "Uint")
            ):
                return {"op": ast.unparse(e.func), "argument": expr(e.args[0])}
            raise Refused("unknown signing expression " + ast.dump(e))

        expression = expr(bb[0].value)
        check_signing_expression(expression)
        signs.append(
            {
                "name": n.name,
                "root": root,
                "arguments": [a.arg for a in args.args[1:]],
                "expression": expression,
                "ast_sha256": fingerprint(n),
            }
        )
    need(len(signs) == len(tags) + 1, "signing coverage drift")
    header_versions = {}
    for fork in m["headerForks"]:
        p = "eels/src/ethereum/forks/" + fork + "/blocks.py"
        n = node(parse(p), "Header")
        header_versions[fork] = {
            "file": p,
            "fields": fields(n),
            "ast_sha256": fingerprint(n),
        }
    latest = one([r for r in records if r["go"] == "Header"], "Header")["fields"]
    historical_used = {
        f["name"] for h in header_versions.values() for f in h["fields"]
    } & set(m["headerHistoricalNames"])
    need(
        historical_used == set(m["headerHistoricalNames"]),
        "unused historical header naming mapping",
    )
    for fork, h in header_versions.items():
        normalized = [
            m["headerHistoricalNames"].get(f["name"], f["name"]) for f in h["fields"]
        ]
        need(
            normalized == [f["name"] for f in latest[: len(normalized)]],
            "header prefix mismatch " + fork,
        )
    receipt_encode = node(
        parse("eels/src/ethereum/forks/prague/blocks.py"), "encode_receipt"
    )
    receipt_tags = {}
    b = one(body(receipt_encode), "receipt dispatch")
    while isinstance(b, ast.If):
        c = b.test
        need(
            isinstance(c, ast.Call)
            and ast.unparse(c.func) == "isinstance"
            and len(c.args) == 2
            and ast.unparse(c.args[0]) == "tx",
            "receipt dispatch condition",
        )
        v = one(body(b), "receipt branch")
        need(isinstance(v, ast.Return), "receipt return")
        e = v.value
        need(
            isinstance(e, ast.BinOp)
            and isinstance(e.op, ast.Add)
            and isinstance(e.left, ast.Constant)
            and isinstance(e.left.value, bytes)
            and len(e.left.value) == 1
            and ast.unparse(e.right) == "rlp.encode(receipt)",
            "receipt envelope expression",
        )
        receipt_tags[ast.unparse(c.args[1])] = e.left.value[0]
        b = one(b.orelse, "receipt else")
    need(
        isinstance(b, ast.Return) and ast.unparse(b.value) == "receipt",
        "receipt legacy fallback",
    )
    need(
        receipt_tags == {k: v for k, v in tags.items() if v},
        "receipt/transaction envelope mismatch",
    )
    historic = node(parse("eels/src/ethereum/forks/frontier/blocks.py"), "Receipt")
    old = fields(historic)
    modern = one([r for r in records if r["go"] == "Receipt"], "Receipt")["fields"]
    need(
        [f["name"] for f in old[1:]] == [f["name"] for f in modern[1:]],
        "receipt historical tail drift",
    )
    # EIP text embeds a Python-shaped RLP expression. Parse that expression, not a field table.
    wrappers = {}
    for eip in ("4844", "7594"):
        text = (SPEC / f"eips/EIPS/eip-{eip}.md").read_text(encoding="utf-8")
        matches = re.findall(r"rlp\(\[tx_payload_body,[^\]]+\]\)", text)
        expression = ast.parse(one(matches, "EIP wrapper " + eip), mode="eval").body
        need(
            isinstance(expression, ast.Call)
            and ast.unparse(expression.func) == "rlp"
            and len(expression.args) == 1
            and isinstance(expression.args[0], ast.List),
            "wrapper shape",
        )
        names = [
            x.id if isinstance(x, ast.Name) else "" for x in expression.args[0].elts
        ]
        need(all(names), "wrapper field syntax")
        wrappers[eip] = {"fields": names, "expression": ast.unparse(expression)}
    # Primitive annotations are resolved to actual pinned source declarations.
    bytes_tree = parse("types/ethereum_types/bytes.py")
    num_tree = parse("types/ethereum_types/numeric.py")
    primitive = {}
    for n in bytes_tree.body:
        if isinstance(n, ast.ClassDef) and [ast.unparse(x) for x in n.bases] == [
            "FixedBytes"
        ]:
            lengths = [
                x.value.value
                for x in n.body
                if isinstance(x, ast.Assign)
                and any(isinstance(t, ast.Name) and t.id == "LENGTH" for t in x.targets)
                and isinstance(x.value, ast.Constant)
            ]
            primitive[n.name] = {
                "length": one(lengths, n.name),
                "ast_sha256": fingerprint(n),
            }
    for n in num_tree.body:
        if (
            isinstance(n, ast.Assign)
            and len(n.targets) == 1
            and isinstance(n.targets[0], ast.Attribute)
            and n.targets[0].attr == "MAX_VALUE"
        ):
            c = n.value
            need(
                isinstance(c, ast.Call)
                and len(c.args) == 1
                and isinstance(c.args[0], ast.Call)
                and ast.unparse(c.args[0].func) == "_max_value"
                and isinstance(c.args[0].args[0], ast.Constant),
                "numeric width expression",
            )
            primitive[ast.unparse(n.targets[0].value)] = {
                "bits": c.args[0].args[0].value
            }
    # Uint and base behavior are immutable source dependencies, not redefined widths.
    primitive["Uint"] = {
        "kind": "unsigned_arbitrary",
        "ast_sha256": fingerprint(node(num_tree, "Uint")),
    }
    eip4844 = (SPEC / "eips/EIPS/eip-4844.md").read_text(encoding="utf-8")

    def table_value(label):
        return one(
            re.findall(
                r"^\| `" + re.escape(label) + r"` \| `([^`]+)` \|", eip4844, re.M
            ),
            label,
        )

    constants = {
        n: int(table_value(n))
        for n in ("BYTES_PER_FIELD_ELEMENT", "FIELD_ELEMENTS_PER_BLOB")
    }
    blob_expr = ast.parse(table_value("Blob"), mode="eval").body
    need(
        isinstance(blob_expr, ast.Subscript)
        and ast.unparse(blob_expr.value) == "ByteVector",
        "blob type expression",
    )

    def constant(e):
        if isinstance(e, ast.Name) and e.id in constants:
            return constants[e.id]
        if isinstance(e, ast.BinOp) and isinstance(e.op, ast.Mult):
            return constant(e.left) * constant(e.right)
        raise Refused("unsupported blob length expression")

    kzg = table_value("KZGCommitment")
    need(table_value("KZGProof") == kzg and kzg in primitive, "KZG width type")
    wrapper_version = one(
        re.findall(
            r"current version, it is set to \*\*`([0-9]+)`\*\*",
            (SPEC / "eips/EIPS/eip-7594.md").read_text(encoding="utf-8"),
        ),
        "wrapper version",
    )
    sidecar_constants = {
        "blob_bytes": constant(blob_expr.slice),
        "kzg_bytes": primitive[kzg]["length"],
        "wrapper_version": int(wrapper_version),
    }
    scalar_widths = {}
    for name, qualified in m["scalarTypes"].items():
        module, symbol = qualified.rsplit(".", 1)
        ref = resolver.resolve(module, symbol)
        while ref["kind"] == "ref":
            fact = resolver.facts[ref["name"]]
            if fact["kind"] == "alias":
                ref = fact["target"]
            else:
                ref = fact
                break
        need(ref["kind"] == "fixed_bytes", "scalar is not fixed bytes " + name)
        scalar_widths[name] = ref["length"]
    return {
        "audited_dependency_fingerprints": dependencies,
        "scalar_widths": scalar_widths,
        "receipt_tags": receipt_tags,
        "receipt_encoder_ast_sha256": fingerprint(receipt_encode),
        "resolved_types": resolver.facts,
        "sidecar_constants": sidecar_constants,
        "records": records,
        "transaction_tags": tags,
        "envelopes": envelope,
        "encode_ast_sha256": fingerprint(enc),
        "encode_plan": encode_plan,
        "decode_ast_sha256": fingerprint(dec),
        "decode_plan": decode_plan,
        "signing": signs,
        "headers": header_versions,
        "historical_receipt": old,
        "wrappers": wrappers,
        "primitive_definitions": primitive,
    }


def generate(m, ir):
    # Lower Go representation on copies; the reviewed source IR stays immutable.
    recs = {r["go"]: copy.deepcopy(r) for r in ir["records"]}
    symbol = {r["symbol"]: r["go"] for r in ir["records"]}
    used_representations = set()

    def typ(annotation):
        if annotation in m["representations"]:
            used_representations.add(annotation)
            return m["representations"][annotation]
        if annotation in symbol:
            return symbol[annotation]
        n = ast.parse(annotation, mode="eval").body
        if (
            isinstance(n, ast.Subscript)
            and ast.unparse(n.value) == "Tuple"
            and isinstance(n.slice, ast.Tuple)
            and len(n.slice.elts) == 2
            and isinstance(n.slice.elts[1], ast.Constant)
            and n.slice.elts[1].value is Ellipsis
        ):
            element = typ(ast.unparse(n.slice.elts[0]))
            return (
                "[]*Log"
                if element == "Log"
                else "AccessList" if element == "AccessTuple" else "[]" + element
            )
        raise Refused("unmapped annotation " + annotation)

    header_min = min(len(h["fields"]) for h in ir["headers"].values())
    for r in recs.values():
        for i, f in enumerate(r["fields"]):
            f["go_name"] = r["names"][f["name"]]
            f["go_type"] = (
                m["fieldRepresentations"]
                .get(r["go"], {})
                .get(f["name"], typ(f["annotation"]))
            )
            f["optional"] = r["go"] == "Header" and i >= header_min
            if f["optional"] and not f["go_type"].startswith("*"):
                f["go_type"] = "*" + f["go_type"]
    need(
        used_representations == set(m["representations"]),
        "unused representation mappings: "
        + str(set(m["representations"]) - used_representations),
    )
    need(
        set(m["binaryBigIntBits"])
        == {
            r["go"]
            for r in recs.values()
            if r["symbol"] in ir["transaction_tags"] or r["symbol"] == "Authorization"
        },
        "unused/missing binary width mapping",
    )
    types = [
        "// Code generated by internal/protocol/gen from pinned official sources. DO NOT EDIT.",
        "package protocol",
        'import "math/big"',
        *[f"type {name} [{width}]byte" for name, width in ir["scalar_widths"].items()],
        "type AccessList []AccessTuple",
        "type Transactions []*Transaction",
    ]
    for r in recs.values():
        types.append("type " + r["go"] + " struct {")
        for f in r["fields"]:
            types.append(f["go_name"] + " " + f["go_type"])
        for name, t in m["metadataFields"].get(r["go"], {}).items():
            types.append(name + " " + t)
        types.append("}")
    types.append("const (")
    for name, tag in ir["transaction_tags"].items():
        types.append(symbol[name] + "Type uint8 = " + str(tag))
    types.append(")")
    codecs = [
        "// Code generated by internal/protocol/gen from pinned official sources. DO NOT EDIT.",
        "package protocol",
        'import ("fmt"; "math/big"; "github.com/codermaybe/ethguard/internal/protocol/rlp")',
    ]

    def encode(t, e):
        if t == "*big.Int":
            return "rlp.EncodeBig(" + e + ")"
        if t == "uint64":
            return "rlp.EncodeUint64(" + e + ")"
        if t == "uint8":
            return "rlp.EncodeUint64(uint64(" + e + "))"
        if t == "*Address":
            return "encodeOptionalAddress(" + e + ")"
        if t in ("Hash", "Address", "Bloom", "BlockNonce"):
            return "rlp.EncodeBytes(" + e + "[:])"
        if t == "[]byte":
            return "rlp.EncodeBytes(" + e + ")"
        if t in ("AccessList", "[]Hash", "[]SetCodeAuthorization", "[]*Log"):
            return (
                {
                    "AccessList": "encodeAccessList",
                    "[]Hash": "encodeHashes",
                    "[]SetCodeAuthorization": "encodeAuthorizations",
                    "[]*Log": "encodeLogs",
                }[t]
                + "("
                + e
                + ")"
            )
        raise Refused("encoder type " + t)

    def decode(t, target, v, bits):
        if t == "*big.Int":
            return target + ", err = " + v + ".BigInt(" + str(bits) + ")"
        if t == "uint64":
            return target + ", err = " + v + ".Uint64()"
        if t == "uint8":
            return target + ", err = decodeByte(" + v + ")"
        if t == "*Address":
            return target + ", err = decodeOptionalAddress(" + v + ")"
        if t in ("Hash", "Address", "Bloom", "BlockNonce"):
            return "err = decodeFixed(" + v + ", " + target + "[:])"
        if t == "[]byte":
            return target + ", err = " + v + ".Bytes()"
        if t in ("AccessList", "[]Hash", "[]SetCodeAuthorization", "[]*Log"):
            return (
                target
                + ", err = "
                + {
                    "AccessList": "decodeAccessList",
                    "[]Hash": "decodeHashes",
                    "[]SetCodeAuthorization": "decodeAuthorizations",
                    "[]*Log": "decodeLogs",
                }[t]
                + "("
                + v
                + ")"
            )
        raise Refused("decoder type " + t)

    for r in recs.values():
        name = r["go"]
        fs = r["fields"]
        codecs.append("func encode" + name + "(x *" + name + ") []byte {")
        codecs.append("items := make([][]byte, 0, " + str(len(fs)) + ")")
        if name == "Header":
            codecs.append("last := " + str(header_min - 1))
            for i, f in enumerate(fs):
                if f["optional"]:
                    codecs.append(
                        "if x." + f["go_name"] + " != nil { last = " + str(i) + " }"
                    )
        for i, f in enumerate(fs):
            e = "x." + f["go_name"]
            t = f["go_type"]
            if name == "Receipt" and i == 0:
                enc = "encodeReceiptState(x.PostState, x.Status)"
            elif f["optional"]:
                inner = encode(
                    t if t == "*big.Int" else t[1:],
                    e if t == "*big.Int" else "(*" + e + ")",
                )
                codecs.append(
                    "if last >= "
                    + str(i)
                    + " { if "
                    + e
                    + " == nil { items = append(items, rlp.EncodeBytes(nil)) } else { items = append(items, "
                    + inner
                    + ") } }"
                )
                continue
            else:
                enc = encode(t, e)
            codecs.append("items = append(items, " + enc + ")")
        codecs.append("return rlp.EncodeList(items...) }")
        # Decoder is generated for all records; native root Header accepts fork prefixes.
        codecs.append(
            "func decode"
            + name
            + "(v rlp.Value) (*"
            + name
            + ", error) { items, err := v.List(); if err != nil { return nil, err };"
        )
        condition = (
            ("len(items) < " + str(header_min) + " || len(items) > " + str(len(fs)))
            if name == "Header"
            else "len(items) != " + str(len(fs))
        )
        codecs.append(
            "if "
            + condition
            + ' { return nil, fmt.Errorf("'
            + name
            + ': invalid field count %d", len(items)) }; x := new('
            + name
            + ");"
        )
        for i, f in enumerate(fs):
            target = "x." + f["go_name"]
            t = f["go_type"]
            v = "items[" + str(i) + "]"
            bits = m["binaryBigIntBits"].get(name, 0)
            if name == "Receipt" and i == 0:
                codecs.append(
                    "x.PostState, x.Status, err = decodeReceiptState(" + v + ")"
                )
            elif f["optional"]:
                codecs.append("if len(items) > " + str(i) + " {")
                if t == "*big.Int":
                    codecs.append(decode(t, target, v, bits))
                else:
                    codecs.append("var value " + t[1:])
                    # Existing optional hash fields may be encoded as empty placeholders.
                    if t[1:] in ("Hash", "Address"):
                        codecs.append(
                            "var raw []byte; raw, err = "
                            + v
                            + ".Bytes(); if err == nil && len(raw) != 0 { err = decodeFixed("
                            + v
                            + ", value[:]); "
                            + target
                            + " = &value }"
                        )
                    else:
                        codecs.append(decode(t[1:], "value", v, bits))
                        codecs.append(target + " = &value")
                codecs.append(
                    'if err != nil { return nil, fmt.Errorf("'
                    + name
                    + "."
                    + f["go_name"]
                    + ': %w", err) }; }'
                )
                continue
            else:
                codecs.append(decode(t, target, v, bits))
            codecs.append(
                'if err != nil { return nil, fmt.Errorf("'
                + name
                + "."
                + f["go_name"]
                + ': %w", err) };'
            )
        codecs.append("return x, nil }")
    # Signing expression compiler consumes only extracted expression IR.
    for sign in ir["signing"]:
        r = recs[symbol[sign["root"]]]
        byname = {f["name"]: f for f in r["fields"]}

        check_signing_expression(sign["expression"])

        def expression(e, context="hash"):
            op = e["op"]
            if context == "hash":
                return "Keccak(" + expression(e["argument"], "bytes") + ")"
            if context == "value":
                if op == "field":
                    f = byname[e["name"]]
                    return encode(f["go_type"], "x." + f["go_name"])
                if op == "argument":
                    need(
                        e["name"] == "chain_id" and sign["arguments"] == ["chain_id"],
                        "unknown signing argument",
                    )
                    return "rlp.EncodeBig(chainID)"
                if op == "integer":
                    return "rlp.EncodeUint64(" + str(e["value"]) + ")"
                if op == "Uint":
                    return expression(e["argument"], "value")
                if op == "tuple":
                    return (
                        "rlp.EncodeList("
                        + ",".join(expression(x, "value") for x in e["items"])
                        + ")"
                    )
                # Byte-producing expressions are values here: add their RLP
                # string prefix even when those bytes are themselves RLP.
                return "rlp.EncodeBytes(" + expression(e, "bytes") + ")"
            if op == "bytes":
                return (
                    "[]byte{" + ",".join(str(x) for x in bytes.fromhex(e["hex"])) + "}"
                )
            if op == "rlp.encode":
                return expression(e["argument"], "value")
            if op == "concat":
                return (
                    "append(" + expression(e["left"], "bytes") + ","
                    + expression(e["right"], "bytes") + "...)"
                )
            raise Refused("uncompiled signing op " + op)

        fn = "generated" + "".join(x.title() for x in sign["name"].split("_"))
        codecs.append(
            "func "
            + fn
            + "(x *"
            + r["go"]
            + (", chainID *big.Int" if sign["arguments"] else "")
            + ") Hash { return "
            + expression(sign["expression"])
            + " }"
        )
    # Transaction interface methods use selected source roots and extracted tags/signers.
    for source, tag in ir["transaction_tags"].items():
        r = recs[symbol[source]]
        name = r["go"]
        fs = r["fields"]
        codecs.append(
            "func (x *" + name + ") txType() uint8 { return " + name + "Type }"
        )
        codecs.append(
            "func (x *"
            + name
            + ") consensusPayload() []byte { return encode"
            + name
            + "(x) }"
        )
        codecs.append(
            "func (x *"
            + name
            + ") signature() (*big.Int,*big.Int,*big.Int) { return copyBig(x.V),copyBig(x.R),copyBig(x.S) }"
        )
        codecs.append(
            "func (x *"
            + name
            + ") chainID() *big.Int { return "
            + ("legacyChainID(x.V)" if tag == 0 else "copyBig(x.ChainID)")
            + " }"
        )
        matches = [v for v in ir["signing"] if v["root"] == source]
        if tag == 0:
            pre = one(
                [v for v in matches if not v["arguments"]], "legacy pre155 signer"
            )
            post = one([v for v in matches if v["arguments"]], "legacy155 signer")
            a = "generated" + "".join(x.title() for x in pre["name"].split("_"))
            b = "generated" + "".join(x.title() for x in post["name"].split("_"))
            codecs.append(
                "func (x *"
                + name
                + ") signingHash() Hash { if legacyProtected(x.V) { return "
                + b
                + "(x, x.chainID()) }; return "
                + a
                + "(x) }"
            )
        else:
            sign = one(matches, "typed signer")
            fn = "generated" + "".join(x.title() for x in sign["name"].split("_"))
            codecs.append(
                "func (x *" + name + ") signingHash() Hash { return " + fn + "(x) }"
            )
        codecs.append("func (x *" + name + ") copyData() TxData { y := *x;")
        for f in fs:
            t = f["go_type"]
            n = f["go_name"]
            if t == "*big.Int":
                codecs.append("y." + n + " = copyBig(x." + n + ")")
            elif t == "*Address":
                codecs.append(
                    "if x." + n + " != nil { a := *x." + n + "; y." + n + " = &a }"
                )
            elif t == "[]byte":
                codecs.append("y." + n + " = append([]byte(nil), x." + n + "...)")
            elif t == "[]Hash":
                codecs.append("y." + n + " = append([]Hash(nil), x." + n + "...)")
            elif t == "AccessList":
                codecs.append("y." + n + " = copyAccessList(x." + n + ")")
            elif t == "[]SetCodeAuthorization":
                codecs.append("y." + n + " = copyAuthorizations(x." + n + ")")
        codecs.append("return &y }")
    codecs.append(
        "func decodeTxPayload(kind uint8, v rlp.Value) (TxData,error) { switch kind {"
    )
    for source in [
        ir["decode_plan"]["non_bytes"]["target"],
        *[item["target"] for item in ir["decode_plan"]["typed_cases"]],
    ]:
        name = symbol[source]
        codecs.append("case " + name + "Type: return decode" + name + "(v)")
    codecs.append(
        'default: return nil, fmt.Errorf("unsupported transaction type %d", kind) } }'
    )
    # Wrapper positions are generated from the EIP's parsed expression.
    for eip, w in ir["wrappers"].items():
        for i, name in enumerate(w["fields"]):
            codecs.append(
                "const wrapper"
                + eip
                + "".join(p.title() for p in name.split("_"))
                + " = "
                + str(i)
            )
        codecs.append("const wrapper" + eip + "FieldCount = " + str(len(w["fields"])))
    codecs.extend(
        [
            "const protocolBlobBytes = " + str(ir["sidecar_constants"]["blob_bytes"]),
            "const protocolKZGBytes = " + str(ir["sidecar_constants"]["kzg_bytes"]),
            "const protocolBlobWrapperVersion = "
            + str(ir["sidecar_constants"]["wrapper_version"]),
        ]
    )
    return {
        "types.gen.go": "\n".join(types) + "\n",
        "codec.gen.go": "\n".join(codecs) + "\n",
    }


def check_review(ir, approved):
    need(
        approved["source_ir_sha256"] == sha(canon(ir)), "unreviewed official AST drift"
    )


def main():
    require_python()
    source = provenance.verify_source(SPEC)
    _check_dependency_lock(SPEC, source)
    m = json.loads((SPEC / "manifest.json").read_bytes())
    ir = extract(m)
    approved = SPEC / "reviewed.json"
    semantic = sha(canon(ir))
    if "--bootstrap" in sys.argv:
        need(not approved.exists(), "review baseline already exists")
        approved.write_bytes(canon({"source_ir_sha256": semantic}))
    check_review(ir, json.loads(approved.read_bytes()))
    vectors = provenance.check_reference_vectors(
        SPEC, Path(__file__).with_name("oracle_vectors.py")
    )
    outputs = generate(m, ir)
    for name, text in outputs.items():
        fmt = subprocess.run(
            ["gofmt"],
            input=text.encode(),
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            check=True,
        )
        outputs[name] = fmt.stdout
    vector_path = SPEC / "vectors/official-python.json"
    audit = {
        "generator_runtime": {
            "python_minor": "3.11",
            "ast_fingerprint": "SHA-256 of Python 3.11 ast.dump(include_attributes=False); other Python minors are refused before reading or writing artifacts.",
        },
        "audited_primitive_semantics": {
            "dependency_review": "The IR contains complete module AST and source-byte fingerprints for ethereum-rlp.rlp and ethereum-types numeric/bytes/frozen. Updating SOURCE alone cannot approve changed primitive semantics: reviewed.json must be explicitly re-audited. Fingerprinting detects changes; it does not translate or prove these dependencies.",
            "dataclass_field_order": "Manually reviewed contract: pinned ethereum-rlp.encode uses dataclasses.astuple; decode uses dataclasses.fields and exact arity. The compiler extracts declarations and emits ordered codecs; it does not translate the Python RLP implementation.",
            "type_implementations": "Pinned ethereum-types base integer/byte constructors, frozen decorators, Python typing, and numeric conversion semantics are audited dependencies. The compiler resolves the supported annotations, aliases and width declarations; it is not a general Python compiler.",
            "runtime_primitives": "RLP is a repository-owned Go byte/list codec, checked against pinned ethereum-rlp and ethereum/tests vectors; no geth package enters the native production graph. Keccak and recovery use fixed mature libraries. Bounded MPT root and Bloom remain explicitly hand-maintained. Source-derived codecs own protocol ordering and signing composition; object policy owns acceptance.",
        },
        "reference_vectors": {
            "path": vector_path.relative_to(ROOT).as_posix(),
            "sha256": sha(vector_path.read_bytes()),
            "identity": vectors["identity"],
        },
        "source": source,
        "manifest_sha256": sha((SPEC / "manifest.json").read_bytes()),
        "compiler_sha256": sha(Path(__file__).read_bytes()),
        "source_ir_sha256": semantic,
        "ir": ir,
        "compatibility": m["compatibility"],
        "generated": {n: sha(t) for n, t in outputs.items()},
    }
    outputs["protocol.audit.json"] = canon(audit)
    for name, data in outputs.items():
        path = OUT / name
        if "--check" in sys.argv:
            need(
                path.exists() and path.read_bytes() == data,
                "stale generated output " + name,
            )
        else:
            path.write_bytes(data)
    print(
        "protocol/gen: "
        + ("checked" if "--check" in sys.argv else "generated")
        + " "
        + str(len(ir["records"]))
        + " roots; "
        + str(len(ir["signing"]))
        + " signing expressions; "
        + str(len(ir["wrappers"]))
        + " sidecar layouts"
    )


if __name__ == "__main__":
    try:
        main()
    except (Refused, provenance.SourceDrift, provenance.StaleReferenceVectors) as e:
        print("protocol/gen: REFUSED: " + str(e), file=sys.stderr)
        raise SystemExit(2)
