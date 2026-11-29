package subscription

import (
	"context"
	"time"
)

// Progress is a small observation of work already performed by a subscription.
// It carries no payload, source response, or retained audit. The injected
// observer only updates memory and must not call users, perform I/O, or reenter
// the subscription. It may be invoked while the owner serializes its state.
type Progress struct {
	Stage    string
	At       time.Time
	Block    AnchorNode
	Version  uint64
	Support  int
	Required int
	Basis    int
	Error    error
}

type progressObserver struct {
	id     string
	record func(Progress)
}
type progressContextKey struct{}

// WithProgress attaches an internal observer to setup. The stream retains only
// this small observer, never the construction context's cancellation lifetime.
func WithProgress(ctx context.Context, id string, record func(Progress)) context.Context {
	return context.WithValue(ctx, progressContextKey{}, progressObserver{id, record})
}

func observerFrom(ctx context.Context) progressObserver {
	observer, _ := ctx.Value(progressContextKey{}).(progressObserver)
	return observer
}

func (o progressObserver) report(p Progress) {
	if o.record != nil {
		if p.At.IsZero() {
			p.At = time.Now()
		}
		o.record(p)
	}
}

// ID identifies this logical stream in its owner's status snapshot.
func (s *HeadSubscription) ID() string       { return s.progress.id }
func (s *contentSubscription[E]) ID() string { return s.progress.id }
