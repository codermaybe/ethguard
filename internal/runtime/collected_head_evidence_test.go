package runtime

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpctest"
)

// Release the deciding head only after the coordinator has settled the third
// member. An HTTP response alone can still be waiting in the fan-out queue.
func waitForThirdHead(t *testing.T, p *pool.Pool, deciding *rpctest.Node, head json.RawMessage, down bool) {
	t.Helper()
	third := p.VotingMembers()[2]
	attempts := uint64(1)
	if down {
		attempts += 2 // two transport retries precede final settlement
	}
	deciding.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			h := third.Health()
			if h.Successes+h.Failures == attempts {
				return head, nil
			}
			select {
			case <-call.Context.Done():
				return nil, call.Context.Err()
			case <-tick.C:
			}
		}
	})
}
