// Package bridge connects the built-in channel adapter to native subscription
// setup, progress, and client shutdown.
package bridge

import "context"

// Worker stops channel delivery and reports when all its work has exited.
type Worker interface {
	Stop()
	Done() <-chan struct{}
}

// Progress records delivery facts for the native stream's status entry.
type Progress interface {
	Pending(int)
	Delivered()
	Stop(coreErr, adapterErr error)
}

// Setup is passed to exactly one native Subscribe call. Bind completes before
// that call returns and before the adapter starts reporting delivery.
type Setup struct {
	worker   Worker
	detach   func()
	progress Progress
}

type setupKey struct{}

func WithSetup(ctx context.Context, worker Worker) (context.Context, *Setup) {
	setup := &Setup{worker: worker}
	return context.WithValue(ctx, setupKey{}, setup), setup
}

func FromContext(ctx context.Context) *Setup {
	setup, _ := ctx.Value(setupKey{}).(*Setup)
	return setup
}

func (s *Setup) Worker() Worker { return s.worker }

func (s *Setup) Bind(detach func(), progress Progress) {
	s.detach, s.progress = detach, progress
}

func (s *Setup) Pending(count int) {
	if s.progress != nil {
		s.progress.Pending(count)
	}
}

func (s *Setup) Delivered() {
	if s.progress != nil {
		s.progress.Delivered()
	}
}

func (s *Setup) Stop(coreErr, adapterErr error) {
	if s.progress != nil {
		s.progress.Stop(coreErr, adapterErr)
	}
}

func (s *Setup) Detach() {
	if s.detach != nil {
		s.detach()
	}
}
