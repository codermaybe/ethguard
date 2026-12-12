package runtime

import (
	"context"
	"math/big"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

type writeMemoryHookError struct {
	t                    *testing.T
	gate                 *processingGate
	errors, casts, codes atomic.Int32
}

func (e *writeMemoryHookError) check() {
	select {
	case e.gate.slots <- struct{}{}:
		<-e.gate.slots
	default:
		e.t.Error("write error callback held D")
	}
}
func (e *writeMemoryHookError) Error() string {
	e.check()
	e.errors.Add(1)
	return strings.Repeat("untrusted", 1<<17)
}
func (e *writeMemoryHookError) Is(error) bool { e.check(); return false }
func (e *writeMemoryHookError) As(target any) bool {
	e.check()
	e.casts.Add(1)
	if protocol, ok := target.(*rpc.ProtocolError); ok {
		*protocol = writeMemoryHookProtocol{e}
		return true
	}
	return false
}

type writeMemoryHookProtocol struct{ owner *writeMemoryHookError }

func (p writeMemoryHookProtocol) Error() string { return p.owner.Error() }
func (p writeMemoryHookProtocol) ErrorCode() int {
	p.owner.check()
	p.owner.codes.Add(1)
	return -32000
}

type writeMemoryHookTransport struct{ cause *writeMemoryHookError }

func (d writeMemoryHookTransport) DialContext(context.Context, string) (transport.Transport, error) {
	return d, nil
}
func (writeMemoryHookTransport) SupportsBoundedReads() bool                { return true }
func (writeMemoryHookTransport) Close()                                    {}
func (writeMemoryHookTransport) ChainID(context.Context) (*big.Int, error) { return big.NewInt(1), nil }
func (d writeMemoryHookTransport) ChainIDBounded(ctx context.Context, _ int64) (*big.Int, error) {
	return d.ChainID(ctx)
}
func (d writeMemoryHookTransport) Call(context.Context, string, ...any) rpc.Response {
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerProtocolError, RPCError: &rpc.RPCError{Code: -32000, Message: "rejected"}, Cause: d.cause}}
}
func (d writeMemoryHookTransport) CallBounded(ctx context.Context, _ int64, method string, params ...any) rpc.Response {
	return d.Call(ctx, method, params...)
}

func TestWriteMemoryEvidenceErrorHooksOutsideDAndMetadataBounded(t *testing.T) {
	key, err := crypto.HexToECDSA(strings.Repeat("01", 32))
	if err != nil {
		t.Fatal(err)
	}
	tx := types.NewTransaction(7, common.HexToAddress("0x"+strings.Repeat("bb", 20)), big.NewInt(1), 21000, big.NewInt(1), nil)
	signed, err := types.SignTx(tx, types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := signed.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	cause := &writeMemoryHookError{t: t}
	p, err := pool.NewWithMembers(1, []pool.Member{{Name: "node", URL: "http://write.invalid"}}, pool.WithDialer(writeMemoryHookTransport{cause}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	policy := writeMemoryPolicy(t, 1)
	policy.BaselineBytes = 1 << 20
	policy.EvidenceBytes, err = sourcecapture.ControlledWorksetBytes(sourcecapture.Config{BudgetBytes: 8192})
	if err != nil {
		t.Fatal(err)
	}
	policy.CapacityBytes += policy.BaselineBytes + policy.EvidenceBytes
	r, err := Build(Inputs{Pool: p, CallMemory: &policy, Corroboration: adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 1}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	cause.gate = r.processing.(*processingGate)
	reservation, _, err := r.BeginCall(t.Context(), CallEntryBroadcast, methods.MethodSendRawTransaction)
	if err != nil {
		t.Fatal(err)
	}
	defer reservation.Release()
	sourceCapture, err := reservation.PrepareEvidence(t.Context(), sourcecapture.Config{BudgetBytes: 8192})
	if err != nil {
		t.Fatal(err)
	}
	decision, err := r.Broadcast(sourcecapture.WithCapture(t.Context(), sourceCapture), raw, reservation)
	if err == nil || decision == nil || decision.Status != rpc.WriteUnconfirmed || decision.SubmittedHash != signed.Hash().Hex() || cause.errors.Load() == 0 || cause.casts.Load() == 0 || cause.codes.Load() == 0 || len(cause.gate.slots) != 0 {
		t.Fatal("write callback fixture did not traverse evidence and rejection")
	}
	material := sourceCapture.Snapshot()
	if len(material.Raw) != 1 || len(material.Raw[0].Error) != 4096 || !material.Truncated || material.Bytes > 8192 {
		t.Fatalf("arbitrary error text escaped metadata bound: %+v", material)
	}
	reservation.Release()
	residentAssertIdle(t, r, policy.BaselineBytes+policy.EvidenceBytes)
}

type writeCancelAfterSendTransport struct {
	cancel context.CancelFunc
	hash   string
}

func (d writeCancelAfterSendTransport) DialContext(context.Context, string) (transport.Transport, error) {
	return d, nil
}
func (writeCancelAfterSendTransport) SupportsBoundedReads() bool { return true }
func (writeCancelAfterSendTransport) Close()                     {}
func (writeCancelAfterSendTransport) ChainID(context.Context) (*big.Int, error) {
	return big.NewInt(1), nil
}
func (d writeCancelAfterSendTransport) ChainIDBounded(ctx context.Context, _ int64) (*big.Int, error) {
	return d.ChainID(ctx)
}
func (d writeCancelAfterSendTransport) Call(context.Context, string, ...any) rpc.Response {
	d.cancel()
	return rpc.Response{
		Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
		Answer:   rpc.Answer{Kind: rpc.AnswerResult, Result: []byte(`"` + d.hash + `"`)},
	}
}
func (d writeCancelAfterSendTransport) CallBounded(ctx context.Context, _ int64, method string, params ...any) rpc.Response {
	return d.Call(ctx, method, params...)
}

func TestWriteBroadcastCompletesDeliveryAfterPostSendCancellation(t *testing.T) {
	key, err := crypto.HexToECDSA(strings.Repeat("02", 32))
	if err != nil {
		t.Fatal(err)
	}
	tx := types.NewTransaction(1, common.HexToAddress("0x"+strings.Repeat("cc", 20)), big.NewInt(1), 21000, big.NewInt(1), nil)
	signed, err := types.SignTx(tx, types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := signed.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p, err := pool.NewWithMembers(1, []pool.Member{{Name: "node", URL: "http://write.invalid"}}, pool.WithDialer(writeCancelAfterSendTransport{cancel: cancel, hash: signed.Hash().Hex()}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	policy := writeMemoryPolicy(t, 1)
	policy.BaselineBytes = 1 << 20
	policy.EvidenceBytes, err = sourcecapture.ControlledWorksetBytes(sourcecapture.Config{BudgetBytes: 8192})
	if err != nil {
		t.Fatal(err)
	}
	policy.CapacityBytes += policy.BaselineBytes + policy.EvidenceBytes
	r, err := Build(Inputs{Pool: p, CallMemory: &policy, Corroboration: adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 1}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	reservation, _, err := r.BeginCall(ctx, CallEntryBroadcast, methods.MethodSendRawTransaction)
	if err != nil {
		t.Fatal(err)
	}
	defer reservation.Release()
	sourceCapture, err := reservation.PrepareEvidence(ctx, sourcecapture.Config{BudgetBytes: 8192})
	if err != nil {
		t.Fatal(err)
	}
	decision, err := r.Broadcast(sourcecapture.WithCapture(ctx, sourceCapture), raw, reservation)
	if err != nil {
		t.Fatalf("post-send cancellation lost accepted broadcast: %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("test transport did not cancel context")
	}
	if decision == nil || decision.Status != rpc.WriteAccepted || decision.Hash != signed.Hash().Hex() {
		t.Fatalf("post-send cancellation corrupted propagation facts: %+v", decision)
	}
	if material := sourceCapture.Snapshot(); len(material.Raw) != 1 {
		t.Fatalf("post-send cancellation dropped evidence capture: %+v", material)
	}
	if len(r.processing.(*processingGate).slots) != 0 {
		t.Fatal("post-send delivery leaked processing slot")
	}
	reservation.Release()
	residentAssertIdle(t, r, policy.BaselineBytes+policy.EvidenceBytes)
}
