package adjudication

import (
	"context"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/rpc"
)

// ProcessingGate is a shared leaf-processing permit, never a byte lease. A
// caller releases it before network waits, dependencies or arbitrary user code.
type ProcessingGate interface {
	Acquire(context.Context) (func(), error)
}

// ProcessingScope belongs to one synchronous processing segment. Suspend is
// resumable; Close is terminal and cannot resurrect a permit. Nil is ordinary
// execution: it adds neither an allocation nor a context check.
type ProcessingScope struct {
	ctx     context.Context
	gate    ProcessingGate
	release func()
	closed  bool
}

func BeginProcessing(ctx context.Context, gate ProcessingGate) (*ProcessingScope, error) {
	if gate == nil {
		return nil, nil
	}
	scope := &ProcessingScope{ctx: ctx, gate: gate}
	if err := scope.Resume(); err != nil {
		return nil, err
	}
	return scope, nil
}
func (s *ProcessingScope) Suspend() {
	if s == nil {
		return
	}
	if s.release != nil {
		release := s.release
		s.release = nil
		release()
	}
}
func (s *ProcessingScope) Resume() error {
	if s == nil {
		return nil
	}
	if s.closed {
		return fmt.Errorf("closed processing scope: %w", rpc.ErrInvalidOutcome)
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.release != nil {
		return nil
	}
	release, err := s.gate.Acquire(s.ctx)
	if err != nil {
		return err
	}
	if err := s.ctx.Err(); err != nil {
		if release != nil {
			release()
		}
		return err
	}
	s.release = release
	return nil
}
func (s *ProcessingScope) Close() {
	if s == nil || s.closed {
		return
	}
	s.closed = true
	s.Suspend()
}

// Outside releases the leaf permit for the whole callback, including network
// retries and pacing. The same context controls re-entry. A callback panic
// leaves the permit released for the root's ordinary deferred cleanup.
func (s *ProcessingScope) Outside(callback func() error) error {
	if s == nil {
		return callback()
	}
	s.Suspend()
	err := callback()
	if resumeErr := s.Resume(); resumeErr != nil {
		if err != nil {
			return errors.Join(err, resumeErr)
		}
		return resumeErr
	}
	return err
}
