package ethguard_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/rpctest"
)

// TestAnchorBlockHashForTagKeepsTagLevels pins the D5 adapter seam at the
// root: each moving tag anchors at its own level (observable on the wire as
// the original tag, with per-tag pins), while non-anchorable tags fail
// locally before any upstream contact.
func TestAnchorBlockHashForTagKeepsTagLevels(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	heights := map[string]uint64{"latest": 16, "safe": 32, "finalized": 24}
	pins := map[string]string{}
	for tag, n := range heights {
		pins[tag] = referenceHeader(n, 0).Hash().Hex()
	}
	for _, node := range nodes {
		node.Handle("eth_getBlockByNumber", func(c rpctest.Call) (any, error) {
			var tag string
			if err := json.Unmarshal(c.Params[0], &tag); err != nil {
				return nil, err
			}
			_, ok := pins[tag]
			if !ok {
				return nil, rpctest.RPCError(-32602, "unexpected anchor tag "+tag)
			}
			return wireHeader(referenceHeader(heights[tag], 0)), nil
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for tag, want := range pins {
		got, _, err := client.AnchorBlockHashForTag(ctx, tag)
		if err != nil {
			t.Fatalf("AnchorBlockHashForTag(%q): %v", tag, err)
		}
		if got != want {
			t.Fatalf("AnchorBlockHashForTag(%q) = %s, want %s (level downgraded?)", tag, got, want)
		}
	}
	seen := map[string]bool{}
	for _, node := range nodes {
		for _, c := range node.Calls() {
			if c.Method != "eth_getBlockByNumber" {
				continue
			}
			var tag string
			if err := json.Unmarshal(c.Params[0], &tag); err != nil {
				t.Fatalf("decode recorded request: %v", err)
			}
			seen[tag] = true
		}
	}
	for tag := range pins {
		if !seen[tag] {
			t.Fatalf("no anchor establishment carrying tag %q", tag)
		}
	}

	for _, tag := range []string{"pending", "earliest", "0x10", "nope", ""} {
		if _, _, err := client.AnchorBlockHashForTag(ctx, tag); !errors.Is(err, ethguard.ErrInvalidRequest) {
			t.Fatalf("AnchorBlockHashForTag(%q): got %v, want ErrInvalidRequest", tag, err)
		}
	}
}
