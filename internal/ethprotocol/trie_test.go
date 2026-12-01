package ethprotocol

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
			raw, err := os.ReadFile("../protocolspec/vectors/ethereum-tests/TrieTests/" + name)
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
							entries = append(entries, trieEntry{toNibbles([]byte(k)), v})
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
