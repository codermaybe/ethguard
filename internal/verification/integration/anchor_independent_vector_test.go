package ethguard_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

func TestAnchorNamedHeaderHasIndependentHashAndRejectsForgery(t *testing.T) {
	// The named frontier Header input and expected hash are fixed by
	// internal/protocol/gen/oracle_vectors.py and internal/protocol/spec/vectors/official-python.json.
	// Build the RPC fields directly: decoding RLP to manufacture this fixture
	// would let matching decoder/encoder mistakes hide an incorrect projection.
	const want = "0x9657bb089eca5bdc675f3eff0994b6dce6be999c6c9de4d88822eeebc56424c6"
	for _, forged := range []bool{false, true} {
		name := "independent commitment"
		if forged {
			name = "forged declaration"
		}
		t.Run(name, func(t *testing.T) {
			input := map[string]string{
				"hash":             want,
				"parentHash":       "0x" + strings.Repeat("02", 32),
				"sha3Uncles":       "0x" + strings.Repeat("03", 32),
				"miner":            "0x" + strings.Repeat("04", 20),
				"stateRoot":        "0x" + strings.Repeat("05", 32),
				"transactionsRoot": "0x" + strings.Repeat("06", 32),
				"receiptsRoot":     "0x" + strings.Repeat("07", 32),
				"logsBloom":        "0x" + strings.Repeat("08", 256),
				"difficulty":       "0x9",
				"number":           "0xa",
				"gasLimit":         "0xb",
				"gasUsed":          "0xc",
				"timestamp":        "0xd",
				"extraData":        "0x" + strings.Repeat("0e", 57),
				"mixHash":          "0x" + strings.Repeat("0f", 32),
				"nonce":            "0x" + strings.Repeat("10", 8),
			}
			if forged {
				input["hash"] = "0x" + strings.Repeat("aa", 32)
			}
			// With two members, the default Q=max(2, floor(N/2)+1) requires
			// both sources, so the transport assertions below cannot race
			// cancellation of an unnecessary third request after a majority.
			client, nodes := fleet(t, 1, 1, 2)
			for _, node := range nodes {
				node.Return(methods.MethodGetBlockByNumber, input)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			got, _, err := client.AnchorBlockHashForTag(ctx, "latest")
			if forged {
				if !errors.Is(err, rpc.ErrMalformedResponse) || got != "" {
					t.Fatalf("unanimous false hash became an anchor: hash %q, error %v", got, err)
				}
			} else if err != nil || got != want {
				t.Fatalf("anchor hash %q, error %v; want %s", got, err, want)
			}
			for i, node := range nodes {
				if countMethod(node.Calls(), methods.MethodGetBlockByNumber) == 0 {
					t.Fatalf("source %d was not queried through the native transport", i)
				}
			}
		})
	}
}
