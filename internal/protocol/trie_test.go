package protocol

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestOrderedRootIndependentEELSVectors(t *testing.T) {
	for _, v := range readReferenceVectors(t).OrderedRoots {
		t.Run(v.Name, func(t *testing.T) {
			values := make([][]byte, len(v.Values))
			for i, s := range v.Values {
				values[i] = decodeHex(t, s)
			}
			got := OrderedRoot(values)
			if got != HexToHash(v.Root) {
				t.Fatalf("got %s want %s", got, v.Root)
			}
			for i, s := range v.Values {
				if hex.EncodeToString(values[i]) != s {
					t.Fatal("input mutated")
				}
			}
		})
	}
	if EmptyRootHash != HexToHash("56e81f171bcc55a6ff8345e692c0f86e5b48e01b996cadc001622fb5e363b421") || EmptyTxsHash != EmptyRootHash {
		t.Fatal("empty root")
	}
	if EmptyUncleHash != HexToHash("1dcc4de8dec75d7aab85b567b6ccd41ad312451b948a7413f0a142fd40d49347") {
		t.Fatal("empty uncle list hash")
	}
}
func fixtureBytes(t *testing.T, s string) []byte {
	t.Helper()
	if strings.HasPrefix(s, "0x") {
		return decodeHex(t, s[2:])
	}
	return []byte(s)
}
func TestOfficialTrieRoots(t *testing.T) {
	for _, name := range []string{"trieanyorder.json", "trietest.json"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile("spec/vectors/ethereum-tests/TrieTests/" + name)
			if err != nil {
				t.Fatal(err)
			}
			var cases map[string]struct {
				In   json.RawMessage
				Root string
			}
			if err := json.Unmarshal(raw, &cases); err != nil {
				t.Fatal(err)
			}
			for name, tc := range cases {
				t.Run(name, func(t *testing.T) {
					values := map[string][]byte{}
					if tc.In[0] == '{' {
						var entries map[string]string
						if err := json.Unmarshal(tc.In, &entries); err != nil {
							t.Fatal(err)
						}
						for k, v := range entries {
							values[string(fixtureBytes(t, k))] = fixtureBytes(t, v)
						}
					} else {
						var changes [][2]*string
						if err := json.Unmarshal(tc.In, &changes); err != nil {
							t.Fatal(err)
						}
						for _, change := range changes {
							k := string(fixtureBytes(t, *change[0]))
							if change[1] == nil {
								delete(values, k)
							} else {
								v := fixtureBytes(t, *change[1])
								if len(v) == 0 {
									delete(values, k)
								} else {
									values[k] = v
								}
							}
						}
					}
					entries := make([]trieEntry, 0, len(values))
					for k, v := range values {
						if len(v) > 0 {
							path := make([]byte, 2*len(k))
							toNibbles(path, []byte(k))
							entries = append(entries, trieEntry{path, v})
						}
					}
					if got := trieRoot(entries); got != HexToHash(tc.Root) {
						t.Fatalf("got %s want %s", got, tc.Root)
					}
				})
			}
		})
	}
}
func TestHexPrefixIndependentExamples(t *testing.T) {
	// Hex-prefix flag examples follow EELS nibble_list_to_compact, not a Go oracle.
	for _, tc := range []struct {
		path []byte
		leaf bool
		want string
	}{{nil, false, "00"}, {nil, true, "20"}, {[]byte{1, 2, 3}, false, "1123"}, {[]byte{1, 2, 3}, true, "3123"}, {[]byte{1, 2, 3, 4}, false, "001234"}, {[]byte{1, 2, 3, 4}, true, "201234"}} {
		if got := compactPath(tc.path, tc.leaf); !bytes.Equal(got, decodeHex(t, tc.want)) {
			t.Fatalf("got %x want %s", got, tc.want)
		}
	}
}

func TestTrieNodeAppendReferencesAndGrowth(t *testing.T) {
	// A leaf at an exhausted path is [0x20, value]. These explicit RLP
	// encodings straddle the inline/hash boundary, including the list prefix.
	leaves := []struct {
		value []byte
		raw   []byte
	}{
		{bytes.Repeat([]byte{'a'}, 28), decodeHex(t, "de209c"+strings.Repeat("61", 28))},
		{bytes.Repeat([]byte{'b'}, 29), decodeHex(t, "df209d"+strings.Repeat("62", 29))},
		{bytes.Repeat([]byte{'c'}, 30), decodeHex(t, "e0209e"+strings.Repeat("63", 30))},
	}
	for left, first := range leaves {
		for right, second := range leaves {
			entries := []trieEntry{{key: []byte{0}, value: first.value}, {key: []byte{1}, value: second.value}}
			var payload []byte
			for _, leaf := range []int{left, right} {
				if leaf == 0 { // Exactly 31 encoded bytes: embed the list.
					payload = append(payload, leaves[leaf].raw...)
				} else { // Exactly 32 or 33 bytes: a 32-byte hash string.
					digest := Keccak(leaves[leaf].raw)
					payload = append(payload, 0xa0)
					payload = append(payload, digest[:]...)
				}
			}
			payload = append(payload, bytes.Repeat([]byte{0x80}, 15)...)
			want := append([]byte{0xf8, byte(len(payload))}, payload...)
			checkTrieAppend(t, entries, want)
		}
	}
	// A terminal value belongs after the sixteen branches, even though its
	// empty key sorts before every child. The child leaf is [0x20, 0x01].
	want := append([]byte{0xd3, 0xc2, 0x20, 0x01}, bytes.Repeat([]byte{0x80}, 15)...)
	want = append(want, 0x7f)
	checkTrieAppend(t, []trieEntry{{key: nil, value: []byte{0x7f}}, {key: []byte{0}, value: []byte{1}}}, want)

	// A compact path larger than the short path scratch exercises its growth.
	// The leaf is [81-byte compact path, 0x01], with an 84-byte list payload.
	path := bytes.Repeat([]byte{1, 2}, 80)
	want = append([]byte{0xf8, 0x54, 0xb8, 0x51, 0x20}, bytes.Repeat([]byte{0x12}, 80)...)
	want = append(want, 0x01)
	checkTrieAppend(t, []trieEntry{{key: path, value: []byte{1}}}, want)
}

func checkTrieAppend(t *testing.T, entries []trieEntry, want []byte) {
	t.Helper()
	if got := encodeTrieNode(entries, 0); !bytes.Equal(got, want) {
		t.Fatalf("node: got %x want %x", got, want)
	}
	for _, capacity := range []int{2, 4096} {
		dst := make([]byte, 2, capacity)
		copy(dst, []byte{0xde, 0xad})
		got := appendTrieNode(dst, entries, 0)
		expected := append([]byte{0xde, 0xad}, want...)
		if !bytes.Equal(got, expected) {
			t.Fatalf("append (cap %d): got %x want %x", capacity, got, expected)
		}
	}
}
