package protocol

import (
	"bytes"
	"math"
	"slices"

	"github.com/codermaybe/ethguard/internal/protocol/rlp"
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
	pathBytes := 0
	for index, value := range values {
		if len(value) == 0 {
			continue
		}
		key := rlp.EncodeUint64(uint64(index))
		pathBytes += 2 * len(key)
		entries = append(entries, trieEntry{key: key, value: value})
	}
	// All paths live until the root is built. Size one buffer from the actual
	// RLP keys, including gaps and changes in index width. Each path uses at
	// most 2*(word size + 1) bytes, less than its input slice header.
	paths := make([]byte, pathBytes)
	for i, entry := range entries {
		n := 2 * len(entry.key)
		toNibbles(paths[:n], entry.key)
		entries[i].key, paths = paths[:n:n], paths[n:]
	}
	return trieRoot(entries)
}

type trieEntry struct{ key, value []byte }

func trieRoot(entries []trieEntry) Hash {
	if len(entries) == 0 {
		return Keccak(rlp.EncodeBytes(nil))
	}
	// RLP integer order is not lexical byte order (notably index 0 and 128).
	slices.SortFunc(entries, func(a, b trieEntry) int { return bytes.Compare(a.key, b.key) })
	return Keccak(encodeTrieNode(entries, 0))
}

func encodeTrieNode(entries []trieEntry, depth int) []byte {
	return appendTrieNode(nil, entries, depth)
}

// Nodes are assembled in one buffer. Only offsets survive recursive appends,
// because growing the buffer can move its backing array. A child is finalized
// and reduced to its reference before the next sibling is appended.
func appendTrieNode(dst []byte, entries []trieEntry, depth int) []byte {
	start := len(dst)
	// Most short nodes need one prefix byte. Extend it after the actual
	// payload is known, so small roots do not pay for a large scratch buffer.
	dst = append(dst, 0)
	var pathBuffer [32]byte
	if len(entries) == 1 {
		path := appendCompactPath(pathBuffer[:0], entries[0].key[depth:], true)
		dst = rlp.AppendBytes(dst, path)
		dst = rlp.AppendBytes(dst, entries[0].value)
		return finishTrieList(dst, start)
	}
	first, last := entries[0].key, entries[len(entries)-1].key
	common := depth
	for common < len(first) && common < len(last) && first[common] == last[common] {
		common++
	}
	if common > depth {
		path := appendCompactPath(pathBuffer[:0], first[depth:common], false)
		dst = rlp.AppendBytes(dst, path)
		dst = appendTrieReference(dst, entries, common)
		return finishTrieList(dst, start)
	}
	// A key ending here sorts before every child but is encoded last.
	var terminal []byte
	for len(entries) != 0 && len(entries[0].key) == depth {
		terminal = entries[0].value
		entries = entries[1:]
	}
	for nibble := range byte(16) {
		n := 0
		for n < len(entries) && entries[n].key[depth] == nibble {
			n++
		}
		if n == 0 {
			dst = append(dst, 0x80)
			continue
		}
		dst = appendTrieReference(dst, entries[:n], depth+1)
		entries = entries[n:]
	}
	dst = rlp.AppendBytes(dst, terminal)
	return finishTrieList(dst, start)
}

func finishTrieList(dst []byte, start int) []byte {
	var header [9]byte
	prefix := rlp.AppendListPrefix(header[:0], len(dst)-start-1)
	if extra := len(prefix) - 1; extra != 0 {
		end := len(dst)
		if extra > math.MaxInt-end {
			panic("rlp: encoded trie node is too large")
		}
		dst = slices.Grow(dst, extra)[:end+extra]
		copy(dst[start+len(prefix):], dst[start+1:end])
	}
	copy(dst[start:], prefix)
	return dst
}

func appendTrieReference(dst []byte, entries []trieEntry, depth int) []byte {
	start := len(dst)
	dst = appendTrieNode(dst, entries, depth)
	if len(dst)-start < 32 {
		return dst // Embed the child list, not a byte string.
	}
	digest := Keccak(dst[start:])
	return rlp.AppendBytes(dst[:start], digest[:])
}

func toNibbles(out, key []byte) {
	for _, b := range key {
		out[0], out[1] = b>>4, b&15
		out = out[2:]
	}
}

func compactPath(path []byte, leaf bool) []byte {
	return appendCompactPath(nil, path, leaf)
}

func appendCompactPath(dst, path []byte, leaf bool) []byte {
	dst = slices.Grow(dst, 1+len(path)/2)
	var first byte
	if leaf {
		first = 0x20
	}
	if len(path)%2 != 0 {
		first |= 0x10 | path[0]
		path = path[1:]
	}
	dst = append(dst, first)
	for len(path) != 0 {
		dst = append(dst, path[0]<<4|path[1])
		path = path[2:]
	}
	return dst
}
