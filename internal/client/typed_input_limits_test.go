package client

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

func oversizedTypedInputs() (ethapi.CallMsg, *big.Int) {
	data := ethapi.Data("0x" + strings.Repeat("01", runtime.MaxRequestBytes/2))
	return ethapi.CallMsg{Input: &data}, new(big.Int).Lsh(big.NewInt(1), 4*runtime.MaxRequestBytes)
}

func BenchmarkOversizedTypedInput(b *testing.B) {
	msg, number := oversizedTypedInputs()
	c, err := Open(Config{Endpoints: []string{"http://127.0.0.1:1"}})
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close()
	b.Run("CallContract", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, _, err := c.CallContract(context.Background(), msg, nil); !errors.Is(err, rpc.ErrMemoryBudget) {
				b.Fatal(err)
			}
		}
	})
	b.Run("BalanceAt", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, _, err := c.BalanceAt(context.Background(), "0x0000000000000000000000000000000000000000", number); !errors.Is(err, rpc.ErrMemoryBudget) {
				b.Fatal(err)
			}
		}
	})
}

func TestOversizedTypedInputBeforeConversion(t *testing.T) {
	msg, number := oversizedTypedInputs()
	// A nil runtime makes accidental continuation into execution fail.
	c := &Client{lifeCtx: t.Context()}
	address := ethapi.Address("0x0000000000000000000000000000000000000000")
	check := func(method string, result CallResult, err, want error) {
		t.Helper()
		if !errors.Is(err, want) || !errors.Is(result.Err, err) || result.Decision != nil || len(err.Error()) > 256 {
			t.Fatalf("%s: got %+v, %v, want local %v", method, result, err, want)
		}
	}
	_, result, err := c.CallContract(t.Context(), msg, nil)
	check("CallContract", result, err, rpc.ErrMemoryBudget)
	_, result, err = c.EstimateGas(t.Context(), msg)
	check("EstimateGas", result, err, rpc.ErrMemoryBudget)
	_, result, err = c.BalanceAt(t.Context(), address, number)
	check("BalanceAt", result, err, rpc.ErrMemoryBudget)
	_, result, err = c.BalanceAt(t.Context(), "invalid", number)
	check("BalanceAt address first", result, err, rpc.ErrInvalidRequest)
	_, result, err = c.CallContract(t.Context(), msg, new(big.Int).Neg(number))
	check("CallContract negative block first", result, err, rpc.ErrInvalidRequest)
	_, result, err = c.EstimateGasAtBlockHash(t.Context(), msg, "invalid")
	check("EstimateGasAtBlockHash hash first", result, err, rpc.ErrInvalidRequest)
}

func TestTypedCallAtRequestLimit(t *testing.T) {
	const envelope = `[{"input":"0x"},"pending"]`
	input := ethapi.Data("0x" + strings.Repeat("ab", (runtime.MaxRequestBytes-len(envelope))/2))
	arg, err := toCallArg(ethapi.CallMsg{Input: &input})
	if err != nil || len(arg)+len(`[,"pending"]`) != runtime.MaxRequestBytes {
		t.Fatalf("call argument at limit = %d bytes, %v", len(arg), err)
	}
}

func TestCallContractLocalRejectionPublishesOnce(t *testing.T) {
	client, err := Open(Config{Endpoints: []string{"http://127.0.0.1:1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	msg, _ := oversizedTypedInputs()
	for _, want := range []error{rpc.ErrMemoryBudget, ErrPoolClosed} {
		ctx, capture := WithResult(t.Context())
		_, result, callErr := client.PendingCallContract(ctx, msg)
		snapshot, published, captureErr := capture.Result()
		if !errors.Is(callErr, want) || !errors.Is(result.Err, want) || result.Decision != nil || captureErr != nil || !published || !errors.Is(snapshot.Err, want) || snapshot.Decision != nil {
			t.Fatalf("expected local rejection %v, got %v, result=%+v capture=%+v (%t, %v)", want, callErr, result, snapshot, published, captureErr)
		}
		client.Close()
	}
}
