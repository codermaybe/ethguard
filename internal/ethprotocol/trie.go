package ethprotocol

import (
	"bytes"
	"sort"

	"github.com/codermaybe/ethguard/internal/ethprotocol/rlp"
)

// Audited Go implementation of EELS merkle_patricia_trie.py, commit
// b4520550591e1fdac0d18424f10c7d34e9cb3887 (CC0-1.0): patricialize,
// nibble_list_to_compact, encode_internal_node and root. This is not generated.
// Only immutable root calculation is provided; no state DB/proof validation.
var (
	EmptyRootHash  = Keccak(rlp.EncodeBytes(nil))
	EmptyTxsHash   = EmptyRootHash
	EmptyUncleHash = Keccak(rlp.EncodeList())
)

// OrderedRoot commits to raw protocol values keyed by RLP(index). Typed
// envelope bytes remain intact: the trie does not decode or re-encode values.
// Empty values have the EELS default-value/deletion meaning. Callers supply
// nonempty transaction, receipt or withdrawal encodings.
func OrderedRoot(values [][]byte) Hash {
	entries := make([]trieEntry, 0, len(values))
	for index, value := range values {
		if len(value) == 0 {
			continue
		}
		entries = append(entries, trieEntry{key: toNibbles(rlp.EncodeUint64(uint64(index))), value: value})
	}
	return trieRoot(entries)
}

type trieEntry struct{ key, value []byte }

func trieRoot(entries []trieEntry) Hash {
	if len(entries) == 0 {
		return Keccak(rlp.EncodeBytes(nil))
	}
	// RLP integer order is not lexical byte order (notably index 0 and 128).
	sort.Slice(entries, func(i, j int) bool { return bytes.Compare(entries[i].key, entries[j].key) < 0 })
	return Keccak(encodeTrieNode(entries, 0))
}
func encodeTrieNode(entries []trieEntry, depth int) []byte {
	if len(entries) == 1 {
		return rlp.EncodeList(rlp.EncodeBytes(compactPath(entries[0].key[depth:], true)), rlp.EncodeBytes(entries[0].value))
	}
	first, last := entries[0].key, entries[len(entries)-1].key
	common := depth
	for common < len(first) && common < len(last) && first[common] == last[common] {
		common++
	}
	if common > depth {
		return rlp.EncodeList(rlp.EncodeBytes(compactPath(first[depth:common], false)), trieReference(encodeTrieNode(entries, common)))
	}
	var branches [17][]byte
	for i := range branches {
		branches[i] = rlp.EncodeBytes(nil)
	}
	for start := 0; start < len(entries); {
		if len(entries[start].key) == depth {
			branches[16] = rlp.EncodeBytes(entries[start].value)
			start++
			continue
		}
		nibble := entries[start].key[depth]
		end := start + 1
		for end < len(entries) && len(entries[end].key) > depth && entries[end].key[depth] == nibble {
			end++
		}
		branches[nibble] = trieReference(encodeTrieNode(entries[start:end], depth+1))
		start = end
	}
	return rlp.EncodeList(branches[:]...)
}
func trieReference(encoded []byte) []byte {
	if len(encoded) < 32 {
		return encoded
	} // Embed the child list, not a byte string.
	digest := Keccak(encoded)
	return rlp.EncodeBytes(digest[:])
}
func toNibbles(key []byte) []byte {
	out := make([]byte, len(key)*2)
	for i, b := range key {
		out[2*i], out[2*i+1] = b>>4, b&15
	}
	return out
}
func compactPath(path []byte, leaf bool) []byte {
	flags := byte(0)
	if leaf {
		flags = 2
	}
	odd := len(path) % 2
	out := make([]byte, 1+len(path)/2)
	if odd != 0 {
		out[0] = (flags+1)<<4 | path[0]
		path = path[1:]
	} else {
		out[0] = flags << 4
	}
	for i := 0; i < len(path); i += 2 {
		out[1+i/2] = path[i]<<4 | path[i+1]
	}
	return out
}
