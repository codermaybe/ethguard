package chainpath

import "testing"

func TestHighestSupportedUsesVerifiedPathsAndFixedVotes(t *testing.T) {
	objects := map[string]PathNode{}
	for h := uint64(1); h <= 120; h++ {
		hash := string(rune(h))
		objects[hash] = PathNode{Number: h, Hash: hash, ParentHash: string(rune(h - 1))}
	}
	for _, tc := range []struct {
		name     string
		tips     []uint64
		required int
		want     uint64
		ok       bool
	}{
		{"ordinary-skew", []uint64{103, 102, 101}, 2, 102, true},
		{"lone-high-cannot-veto", []uint64{120, 100, 100}, 2, 100, true},
		{"missing-quorum", []uint64{103}, 2, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			members := []string{"a", "b", "c", "a"}
			paths := map[string][]PathNode{}
			for i, h := range tc.tips {
				paths[members[i]] = Path(objects[string(rune(h))], objects)
			}
			got, ok := HighestSupported(members, tc.required, func(id string) []PathNode { return paths[id] }, func(n PathNode) (string, uint64) { return n.Hash, n.Number })
			if ok != tc.ok || got.Number != tc.want {
				t.Fatalf("got %v/%v", got, ok)
			}
		})
	}
}

func TestHighestSupportedCountsEachMemberOncePerHash(t *testing.T) {
	parent := PathNode{Number: 8, Hash: "parent"}
	tip := PathNode{Number: 9, Hash: "tip", ParentHash: parent.Hash}
	paths := map[string][]PathNode{
		"a": {tip, parent, tip},
		"b": {parent},
		"":  {tip},
	}
	for _, required := range []int{2, 3} {
		got, ok := HighestSupported([]string{"a", "b", "", "a"}, required,
			func(id string) []PathNode { return paths[id] },
			func(n PathNode) (string, uint64) { return n.Hash, n.Number })
		if required == 2 && (!ok || got != parent) || required == 3 && ok {
			t.Fatalf("required %d: got %+v, found %v", required, got, ok)
		}
	}
}

func TestUnknownOrNonconsecutiveParentNeverGrantsSupport(t *testing.T) {
	tip := PathNode{Number: 5, Hash: "five", ParentHash: "two"}
	if path := Path(tip, map[string]PathNode{"two": {Number: 2, Hash: "two"}}); len(path) != 1 {
		t.Fatalf("invented ancestry: %v", path)
	}
}
