package subscription

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// Resources connects a stream to its client's ledger without making the
// subscription package depend on runtime or carrying ownership in context.
type Resources interface {
	Prepare(RoundSpec) (PreparedRound, error)
	PrepareInput(life, setup context.Context, input any) (func(), error)
	AcquireResident(ctx context.Context, bytes, maxRound uint64) (func(), error)
}

type RoundKind uint8

const (
	RoundHead RoundKind = iota
	RoundContent
	RoundControl
)

// WorkingBytes preserves the stream's existing conservative processing floor.
// ResponseLimit covers a complete business envelope, including recovery calls.
// Control rounds derive their explicit limits from the client's small workset.
type RoundSpec struct {
	Kind          RoundKind
	WorkingBytes  uint64
	ResponseLimit int64
}

type PreparedRound interface {
	Bytes() uint64
	ControlBytes() uint64
	BeginEntry(life, parent, request context.Context) (Round, error)
}

// Round owns one finite entry and, after admission, its complete working set.
// Processing is borrowed only around pure work, never network or user callbacks.
// Subscribe's later teardown is covered by a separately retained control owner.
type Round interface {
	AwaitAdmission() error
	AcquireProcessing(context.Context) (func(), error)
	Call(context.Context, Source, string, ...any) rpc.Response
	Subscribe(context.Context, Source, transport.NotificationPolicy, string, ...any) (transport.Subscription, error)
	Release()
}

type AdmissionReason uint8

const (
	AdmissionLifecycle AdmissionReason = iota
	AdmissionParent
	AdmissionRequest
	AdmissionResource
)

// AdmissionFailure is committed while admission holds the ledger lock. A later
// context cancellation must not replace this already chosen cause or category.
type AdmissionFailure struct {
	Reason AdmissionReason
	Cause  error
}

func (e *AdmissionFailure) Error() string { return fmt.Sprintf("subscription admission: %v", e.Cause) }
func (e *AdmissionFailure) Unwrap() error { return e.Cause }

func committedResource(err error) bool {
	var failure *AdmissionFailure
	return errors.As(err, &failure) && failure.Reason == AdmissionResource
}

func lifecycleAdmission(err error) bool {
	var failure *AdmissionFailure
	return errors.As(err, &failure) && failure.Reason == AdmissionLifecycle
}

func memoryFailure(err error) bool {
	var failure *AdmissionFailure
	return errors.Is(err, ErrMemoryBudget) || errors.Is(err, rpc.ErrMemoryBudget) || (errors.As(err, &failure) && failure.Reason == AdmissionResource)
}

func awaitRound(prepared PreparedRound, life, parent, request context.Context) (Round, error) {
	round, err := prepared.BeginEntry(life, parent, request)
	if err != nil {
		return nil, err
	}
	if err = round.AwaitAdmission(); err != nil {
		round.Release()
		return nil, err
	}
	return round, nil
}

func subscriptionCancellation(life, parent, request context.Context) error {
	for _, item := range []struct {
		ctx    context.Context
		reason AdmissionReason
	}{{life, AdmissionLifecycle}, {parent, AdmissionParent}, {request, AdmissionRequest}} {
		if item.ctx == nil {
			continue
		}
		err := item.ctx.Err()
		if err == nil {
			if deadline, ok := item.ctx.Deadline(); ok && !time.Now().Before(deadline) {
				err = context.DeadlineExceeded
			}
		}
		if err != nil {
			return &AdmissionFailure{Reason: item.reason, Cause: err}
		}
	}
	return nil
}
