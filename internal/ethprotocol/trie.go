package ethprotocol

import (
	"bytes"
	"slices"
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
	index := 0
	var terminal []byte
	for index < len(entries) && len(entries[index].key) == depth {
		terminal = entries[index].value
		index++
	}
	for nibble := byte(0); nibble < 16; nibble++ {
		if index == len(entries) || entries[index].key[depth] != nibble {
			dst = append(dst, 0x80)
			continue
		}
		end := index + 1
		for end < len(entries) && len(entries[end].key) > depth && entries[end].key[depth] == nibble {
			end++
		}
		dst = appendTrieReference(dst, entries[index:end], depth+1)
		index = end
	}
	dst = rlp.AppendBytes(dst, terminal)
	return finishTrieList(dst, start)
}

func finishTrieList(dst []byte, start int) []byte {
	var header [9]byte
	prefix := rlp.AppendListPrefix(header[:0], len(dst)-start-1)
	if extra := len(prefix) - 1; extra != 0 {
		end := len(dst)
		if extra > int(^uint(0)>>1)-end {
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
func toNibbles(key []byte) []byte {
	out := make([]byte, len(key)*2)
	for i, b := range key {
		out[2*i], out[2*i+1] = b>>4, b&15
	}
	return out
}
func compactPath(path []byte, leaf bool) []byte {
	return appendCompactPath(nil, path, leaf)
}

func appendCompactPath(dst, path []byte, leaf bool) []byte {
	flags := byte(0)
	if leaf {
		flags = 2
	}
	odd := len(path) % 2
	start, length := len(dst), 1+len(path)/2
	dst = slices.Grow(dst, length)[:start+length]
	out := dst[start:]
	if odd != 0 {
		out[0] = (flags+1)<<4 | path[0]
		path = path[1:]
	} else {
		out[0] = flags << 4
	}
	for i := 0; i < len(path); i += 2 {
		out[1+i/2] = path[i]<<4 | path[i+1]
	}
	return dst
}
