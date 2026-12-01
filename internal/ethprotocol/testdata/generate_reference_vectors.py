"""Generate independent fixed vectors from unmodified pinned EELS functions.

Run from the repo after installing the exact requirements in reference-requirements.txt
into testdata/.reference-env (or an external virtualenv). No geth or Go implementation
is used. Only import-only account/log containers are supplied below; no trie, bloom,
RLP or hashing algorithm is reimplemented. This adapter exercises byte-valued,
unsecured tries only, not account state or execution validation.
"""
import dataclasses
import hashlib
import importlib.util
import json
import pathlib
import re
import sys
import types

BASE = pathlib.Path(__file__).resolve().parent
SPEC = BASE.parents[1] / 'protocolspec'
sys.dont_write_bytecode = True
sys.path.insert(0, str(BASE / '.reference-env'))
sys.path.insert(0, str(SPEC / 'types'))
sys.path.insert(0, str(SPEC / 'rlp/src'))
import ethereum_rlp
import ethereum_types
from ethereum_rlp import rlp
from ethereum_types.bytes import Bytes20, Bytes32, Bytes256
from ethereum_types.numeric import Uint
import Crypto
import spec256k1
assert ethereum_rlp.__version__ == '0.1.6'
assert ethereum_types.__version__ == '0.4.1'
assert Crypto.__version__ == '3.23.0'
assert pathlib.Path(rlp.__file__).resolve().is_relative_to(SPEC / 'rlp/src')
assert pathlib.Path(ethereum_types.__file__).resolve().is_relative_to(SPEC / 'types')

# Official source has one owner. Independent recovery-backend provenance stays
# beside the primitive vectors; no second EELS/RLP upgrade inventory is kept.
manifest = json.loads((SPEC / 'SOURCE.json').read_text(encoding='utf-8'))
for item in manifest['artifacts']:
    assert hashlib.sha256((SPEC / item['path']).read_bytes()).hexdigest() == item['sha256']
recovery_manifest = json.loads((BASE / 'libsecp256k1/SOURCE.json').read_text())
for item in recovery_manifest['files']:
    assert hashlib.sha256((BASE / 'libsecp256k1' / item['path']).read_bytes()).hexdigest() == item['sha256']


def package(name):
    m = types.ModuleType(name)
    m.__path__ = []
    sys.modules[name] = m
    return m


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


for name in ['ethereum', 'ethereum.crypto', 'ethereum.utils', 'ethereum.forks', 'ethereum.forks.prague']:
    package(name)
hash_module = load('ethereum.crypto.hash', SPEC / 'eels/src/ethereum/crypto/hash.py')
state = package('ethereum.state')
# Account is never instantiated in these byte-valued fixtures.
state.Account = type('UnusedAccount', (), {})
state.Address, state.Root = Bytes20, Bytes32
hexadecimal = package('ethereum.utils.hexadecimal')
hexadecimal.hex_to_bytes = lambda value: bytes.fromhex(value.removeprefix('0x'))
trie = load('ethereum.merkle_patricia_trie', SPEC / 'eels/src/ethereum/merkle_patricia_trie.py')
blocks = package('ethereum.forks.prague.blocks')
@dataclasses.dataclass
class Log:
    address: bytes
    topics: tuple
    data: bytes = b''
blocks.Log = Log
fork_types = package('ethereum.forks.prague.fork_types')
fork_types.Bloom = Bytes256
bloom = load('ethereum.forks.prague.bloom', SPEC / 'eels/src/ethereum/forks/prague/bloom.py')

ordered = []
inputs = [
    ('empty', []),
    ('one_byte', [bytes.fromhex('01')]),
    ('raw_typed_envelopes', [bytes.fromhex('02c0'), bytes.fromhex('03c0'), bytes.fromhex('04c0')]),
    ('empty_values_are_absent', [b'', b'\x01', b'', b'\x02']),
    ('child_encoding_31', [b'a' * 28, b'b' * 28]),
    ('child_encoding_32', [b'a' * 29, b'b' * 29]),
    ('child_encoding_33', [b'a' * 30, b'b' * 30]),
]
for size in [16, 127, 128, 129, 256, 257, 1024]:
    inputs.append((f'index_boundary_{size}', [bytes([i % 256]) * (1 + i % 70) for i in range(size)]))
for name, values in inputs:
    t = trie.Trie(secured=False, default=b'')
    for index, value in enumerate(values):
        trie.trie_set(t, rlp.encode(Uint(index)), value)
    ordered.append({'name': name, 'values': [v.hex() for v in values], 'root': trie.root(t).hex()})

blooms = []
for name, logs in [
    ('empty', []),
    ('zero_address', [Log(bytes(20), ())]),
    ('one_log_four_topics', [Log(bytes.fromhex('1234567890abcdef1234567890abcdef12345678'), tuple(bytes([x])*32 for x in [0,1,128,255]))]),
    ('multiple_logs', [Log(bytes([x])*20, (bytes([x+1])*32, bytes([255-x])*32)) for x in range(7)]),
]:
    blooms.append({'name': name, 'logs': [{'address': x.address.hex(), 'topics': [t.hex() for t in x.topics]} for x in logs], 'bloom': bloom.logs_bloom(tuple(logs)).hex()})

hashes = [{'name':name,'input':data.hex(),'hash':hash_module.keccak256(data).hex()} for name,data in [('empty',b''),('abc',b'abc'),('rate_minus_1',bytes(range(135))),('rate',bytes(range(136))),('rate_plus_1',bytes(range(137))),('many_blocks',bytes(range(256))*4)]]
eip = (SPEC/'eips/EIPS/eip-155.md').read_text()
eip_bytes = re.findall(r'```\s*0x([0-9a-f]+)\s*```',eip)
hashes.append({'name':'EIP155_explicit_signing_hash','input':eip_bytes[0],'hash':eip_bytes[1]})
assert hash_module.keccak256(bytes.fromhex(eip_bytes[0])).hex() == eip_bytes[1]

recovery_source = (BASE/'libsecp256k1/src/modules/recovery/tests_impl.h').read_text()
section = recovery_source[recovery_source.index('static void test_ecdsa_recovery_edge_cases'):]
sig = re.search(r'const unsigned char sig64\[64\] = \{(.*?)\};',section,re.S).group(1)
sig = ''.join(re.findall(r'0x([0-9A-Fa-f]{2})',sig)).lower()
# Official EIP-155 fixed signature, recovered by EELS' independently supplied
# spec256k1 backend. The low/high-S pair must recover the same sender when the
# parity is flipped; low-S policy is a separate caller decision.
r_value = 18515461264373351373200002665853028612451056578545711640558177340181847433846
s_value = 46948507304638947509940763649030358759909902576025900602547168820602576006531
signature = r_value.to_bytes(32, 'big') + s_value.to_bytes(32, 'big') + b'\x00'
pubkey = spec256k1.PublicKey.from_signature_and_message(signature, bytes.fromhex(eip_bytes[1])).format(compressed=False)[1:]
sender = hash_module.keccak256(pubkey)[12:].hex()
result = {
    'provenance': {'source_manifest_sha256': hashlib.sha256((SPEC/'SOURCE.json').read_bytes()).hexdigest(), 'builder_sha256': hashlib.sha256(pathlib.Path(__file__).read_bytes()).hexdigest(), 'requirements_sha256': hashlib.sha256((BASE/'reference-requirements.txt').read_bytes()).hexdigest(), 'recovery_source_sha256': hashlib.sha256((BASE/'libsecp256k1/SOURCE.json').read_bytes()).hexdigest(), 'recovery_backend_sha256': hashlib.sha256((BASE/'spec256k1-source.json').read_bytes()).hexdigest(), 'eels':'b4520550591e1fdac0d18424f10c7d34e9cb3887','ethereum_rlp':'0.1.6','ethereum_types':'0.4.1','pycryptodome':'3.23.0','spec256k1':'0.2.3','hash_backend':'hashlib' if hash_module._USE_HASHLIB else 'pycryptodome'},
    'eip155_recovery': {'hash':eip_bytes[1], 'r':format(r_value,'064x'), 's':format(s_value,'064x'), 'v':0, 'sender':sender, 'public_key':pubkey.hex()},
    'ordered_roots': ordered, 'blooms':blooms, 'hashes':hashes,
    'recovery':{'hash':b'This is a very secret message...'.hex(),'r':sig[:64],'s':sig[64:],'recoverable':[False,True,False,False]},
}
(BASE/'reference-vectors.json').write_bytes((json.dumps(result,indent=2)+'\n').encode('utf-8'))
print('Generated',len(ordered),'ordered roots,',len(blooms),'blooms,',len(hashes),'hashes and libsecp recovery edges; backend:', result['provenance']['hash_backend'])
