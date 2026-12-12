package runtime

import (
	"context"
	"runtime"
	"sync"
)

// decodeGate bounds concurrent heavy response decoding.
type decodeGate struct {
	slots chan struct{}
}

func newDecodeGate() *decodeGate {
	n := min(max(runtime.GOMAXPROCS(0), 1), 2)
	return &decodeGate{slots: make(chan struct{}, n)}
}

// Acquire claims one decode slot, returning an idempotent release function.
func (g *decodeGate) Acquire(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case g.slots <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() {
				<-g.slots
			})
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
