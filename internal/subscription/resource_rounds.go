package subscription

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sync"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// Head and content streams prepare complete rounds before production starts.
// Resident ownership spans retained products; each round lends processing only
// around pure work and retires after its products have transferred to residency.

func prepareHeadResources(owner, setup context.Context, policy HeadSubscriptionPolicy, sources int, resources Resources) (*AtomicMemoryBudget, PreparedRound, PreparedRound, []func(), error) {
	budget := NewMemoryBudget(policy.MemoryBytes)
	if resources == nil {
		return budget, nil, nil, nil, nil
	}
	if err := owner.Err(); err != nil {
		return nil, nil, nil, nil, err
	}
	if policy.MaxMessageBytes > math.MaxInt64 || policy.MaxMessageBytes > (math.MaxUint64-16384)/256 {
		return nil, nil, nil, nil, ErrMemoryBudget
	}
	work, err := resources.Prepare(RoundSpec{Kind: RoundHead, WorkingBytes: policy.MaxMessageBytes*256 + 16384, ResponseLimit: int64(policy.MaxMessageBytes)})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	control, err := resources.Prepare(RoundSpec{Kind: RoundControl})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if work == nil || control == nil || work.Bytes() == 0 || control.Bytes() == 0 || control.ControlBytes() < control.Bytes() {
		return nil, nil, nil, nil, fmt.Errorf("subscription: invalid prepared resource amounts: %w", rpc.ErrInvalidRequest)
	}
	if uint64(sources) > math.MaxUint64/control.ControlBytes() || uint64(sources)*control.ControlBytes() > policy.MemoryBytes {
		return nil, nil, nil, nil, ErrMemoryBudget
	}
	maxRound := max(work.Bytes(), control.Bytes())
	release, err := resources.AcquireResident(setup, policy.MemoryBytes, maxRound)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	budget.onDrained = release
	controls := make([]func(), 0, sources)
	for range sources {
		held, err := budget.Reserve(control.ControlBytes())
		if err != nil {
			for _, release := range controls {
				release()
			}
			budget.retire()
			return nil, nil, nil, nil, err
		}
		controls = append(controls, held)
	}
	return budget, work, control, controls, nil
}

// ContentSpecs is shared by runtime setup and the content owner. Each amount
// is a complete round, not an increment to a live reservation.
type ContentSpecs struct{ Head, Fetch, Header, Resolve RoundSpec }

// ContentResourceSpecs keeps the existing 256x processing and 64x retained
// allowances. The resolve round also covers all candidate/resolver copies and
// the independent typed winner. It performs no allocation proportional to input.
func ContentResourceSpecs(headMaxMessageBytes, maxResponseBytes uint64, sources int) (ContentSpecs, error) {
	if headMaxMessageBytes == 0 || headMaxMessageBytes > math.MaxInt64 || maxResponseBytes == 0 || maxResponseBytes > math.MaxInt64 || sources <= 0 {
		return ContentSpecs{}, ErrMemoryBudget
	}
	var failed bool
	add := func(a, b uint64) uint64 {
		if b > math.MaxUint64-a {
			failed = true
			return 0
		}
		return a + b
	}
	mul := func(a, b uint64) uint64 {
		if b != 0 && a > math.MaxUint64/b {
			failed = true
			return 0
		}
		return a * b
	}
	h := add(mul(256, headMaxMessageBytes), 16384)
	f := add(mul(256, maxResponseBytes), 16384)
	j := mul(256, add(headMaxMessageBytes, uint64(unsafe.Sizeof(ethapi.Header{}))+8192))
	n := uint64(sources)
	p := add(f, mul(n, add(mul(64, maxResponseBytes), 4096)))
	p = add(p, add(mul(n, 2048), 1024))
	p = add(p, add(add(mul(64, maxResponseBytes), mul(n, 256)), 4096))
	if failed {
		return ContentSpecs{}, ErrMemoryBudget
	}
	return ContentSpecs{
		Head:    RoundSpec{Kind: RoundHead, WorkingBytes: h, ResponseLimit: int64(headMaxMessageBytes)},
		Fetch:   RoundSpec{Kind: RoundContent, WorkingBytes: f, ResponseLimit: int64(maxResponseBytes)},
		Header:  RoundSpec{Kind: RoundContent, WorkingBytes: j, ResponseLimit: int64(headMaxMessageBytes)},
		Resolve: RoundSpec{Kind: RoundContent, WorkingBytes: p, ResponseLimit: int64(maxResponseBytes)},
	}, nil
}

type contentRounds struct {
	fetch, header, resolve PreparedRound
	response               uint64
}

// A composite stream registers one resident owner. Its two local budgets keep
// that owner until both real producers and every retained delivery have drained.
type preparedHeadResources struct {
	Resources
	head, control PreparedRound
	release       func()
	claimed       bool
}

func (r *preparedHeadResources) Prepare(spec RoundSpec) (PreparedRound, error) {
	if spec.Kind == RoundHead {
		return r.head, nil
	}
	if spec.Kind == RoundControl {
		return r.control, nil
	}
	return nil, rpc.ErrInvalidRequest
}

func (r *preparedHeadResources) AcquireResident(context.Context, uint64, uint64) (func(), error) {
	if r.claimed {
		return nil, rpc.ErrInvalidRequest
	}
	r.claimed = true
	return r.release, nil
}

func prepareContentResources(setup context.Context, headPolicy HeadSubscriptionPolicy, contentMemory, response uint64, sources int, budget *AtomicMemoryBudget, resources Resources) (*contentRounds, Resources, func(), error) {
	if resources == nil {
		return nil, nil, func() {}, nil
	}
	specs, err := ContentResourceSpecs(headPolicy.MaxMessageBytes, response, sources)
	if err != nil {
		return nil, nil, nil, err
	}
	prepared := make([]PreparedRound, 0, 5)
	maxRound := uint64(0)
	for _, spec := range []RoundSpec{specs.Head, specs.Fetch, specs.Header, specs.Resolve, {Kind: RoundControl}} {
		item, err := resources.Prepare(spec)
		if err != nil {
			return nil, nil, nil, err
		}
		if item == nil || item.Bytes() == 0 {
			return nil, nil, nil, rpc.ErrInvalidRequest
		}
		prepared = append(prepared, item)
		maxRound = max(maxRound, item.Bytes())
	}
	control := prepared[4]
	if control.ControlBytes() < control.Bytes() || uint64(sources) > math.MaxUint64/control.ControlBytes() || uint64(sources)*control.ControlBytes() > headPolicy.MemoryBytes || contentMemory > math.MaxUint64-headPolicy.MemoryBytes {
		return nil, nil, nil, ErrMemoryBudget
	}
	release, err := resources.AcquireResident(setup, headPolicy.MemoryBytes+contentMemory, maxRound)
	if err != nil {
		return nil, nil, nil, err
	}
	owner := &contentOwnership{refs: 2, release: release}
	budget.onDrained = sync.OnceFunc(owner.drop)
	head := &preparedHeadResources{Resources: resources, head: prepared[0], control: control, release: sync.OnceFunc(owner.drop)}
	rollbackHead := func() {
		if !head.claimed {
			head.release()
		}
	}
	return &contentRounds{fetch: prepared[1], header: prepared[2], resolve: prepared[3], response: response}, head, rollbackHead, nil
}

type roundProcessingGate struct{ round Round }

func (g roundProcessingGate) Acquire(ctx context.Context) (func(), error) {
	return g.round.AcquireProcessing(ctx)
}

type contentWork struct {
	round       Round
	scope       *adjudication.ProcessingScope
	observation MemoryObservation
	ctx         context.Context
}

func (s *contentSubscription[E]) beginWork(parent, request context.Context, prepared PreparedRound) (*contentWork, error) {
	work := &contentWork{ctx: request, observation: s.observation.activity()}
	if prepared == nil {
		return work, nil
	}
	round, err := awaitRound(prepared, s.life, parent, request)
	if err != nil {
		releaseObservation(work.observation)
		return nil, err
	}
	work.round = round
	return work, nil
}

func (s *contentSubscription[E]) pureContent(prepared PreparedRound, callback func() error) error {
	work, err := s.beginWork(s.life, s.life, prepared)
	if err != nil {
		return err
	}
	defer work.close()
	if err := work.processing(); err != nil {
		return err
	}
	return callback()
}

func (s *contentSubscription[E]) reserveContent(parent, request context.Context, bytes uint64) (func(), error) {
	if s.rounds == nil {
		return s.budget.Reserve(bytes)
	}
	return s.budget.reserveSubscription(s.life, parent, request, bytes)
}

// Head transfers also commit local admission before reporting a destination
// failure. Ordinary caller budgets retain their existing Reserve behavior.
type contentResidentBudget struct {
	budget *AtomicMemoryBudget
	life   context.Context
}

func (b contentResidentBudget) Reserve(bytes uint64) (func(), error) {
	return b.budget.reserveSubscription(b.life, b.life, b.life, bytes)
}

func (s *contentSubscription[E]) headTransferBudget() MemoryBudget {
	if s.rounds == nil {
		return s.budget
	}
	return contentResidentBudget{budget: s.budget, life: s.life}
}

func (w *contentWork) processing() error {
	if w.round == nil {
		return nil
	}
	if w.scope != nil {
		return w.scope.Resume()
	}
	scope, err := adjudication.BeginProcessing(w.ctx, roundProcessingGate{w.round})
	w.scope = scope
	return err
}

func (w *contentWork) close() {
	defer releaseObservation(w.observation)
	w.scope.Close()
	if w.round != nil {
		w.round.Release()
		w.round = nil
	}
}

func (w *contentWork) call(source Source, method string, args ...any) rpc.Response {
	var response rpc.Response
	err := w.scope.Outside(func() error {
		response = w.round.Call(w.ctx, source, method, args...)
		return response.Err()
	})
	if err != nil && response.Err() == nil {
		response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationUnassessed, Cause: err}
	}
	return response
}

func (w *contentWork) caller(source Source) rpc.AdmissionCaller {
	return func(ctx context.Context, method string, args []any) (json.RawMessage, error) {
		var response rpc.Response
		err := w.scope.Outside(func() error { response = w.round.Call(ctx, source, method, args...); return response.Err() })
		if err != nil {
			return nil, err
		}
		return response.Answer.Result, nil
	}
}

func contentRequestContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout > 0 {
		return context.WithTimeout(parent, timeout)
	}
	return parent, func() {}
}

// Transactions become resident before this round ends. Dependency calls reuse
// its A and suspend D through ProcessingScope.Outside.
func (s *contentSubscription[E]) controlledTransactions(parent, ctx context.Context, source Source, head *protocol.Header, reason *ContentReason) (protocol.Transactions, *contentOwnership, error) {
	*reason = ContentRequestFailure
	work, err := s.beginWork(parent, ctx, s.rounds.fetch)
	if err != nil {
		return nil, nil, err
	}
	defer work.close()
	response := work.call(source, "eth_getBlockByHash", head.Hash().Hex(), true)
	if err := response.Err(); err != nil {
		return nil, nil, err
	}
	if uint64(len(response.Answer.Result)) > s.rounds.response {
		return nil, nil, transport.ErrBodyTooLarge
	}
	if err := work.processing(); err != nil {
		return nil, nil, err
	}
	*reason = ContentInvalid
	raw := response.Answer.Result
	txs, err := verifyBlockTransactions(ctx, head, raw, work.caller(source))
	if err != nil {
		return nil, nil, err
	}
	if uint64(len(raw)) > (math.MaxUint64-16384)/64 {
		return nil, nil, ErrMemoryBudget
	}
	held, err := s.reserveContent(parent, ctx, uint64(len(raw))*64+16384)
	if err != nil {
		return nil, nil, err
	}
	return txs, &contentOwnership{refs: 1, release: held}, nil
}

func boundedCanonical(raw json.RawMessage, limit uint64) error {
	if uint64(len(raw)) > limit {
		return fmt.Errorf("subscription: canonical content exceeds round bound: %w", rpc.ErrMemoryBudget)
	}
	return nil
}
