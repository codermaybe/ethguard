package bridge

import (
	"sync"
	"sync/atomic"
)

// Registry owns the client shutdown barrier for built-in channel delivery.
// Its zero value accepts workers.
type Registry struct {
	mu      sync.Mutex
	workers map[*registration]struct{}
	closed  atomic.Bool
}

type registration struct {
	worker Worker
	done   <-chan struct{}
}

func (r *Registry) Closed() bool { return r.closed.Load() }

// Attach admits a worker before native setup starts. Detach only removes a
// completed worker, so an early call cannot escape the shutdown barrier.
func (r *Registry) Attach(worker Worker) (detach func(), ok bool) {
	entry := &registration{worker: worker, done: worker.Done()}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed.Load() {
		return nil, false
	}
	if r.workers == nil {
		r.workers = make(map[*registration]struct{})
	}
	r.workers[entry] = struct{}{}
	return func() {
		select {
		case <-entry.done:
		default:
			return
		}
		r.mu.Lock()
		delete(r.workers, entry)
		r.mu.Unlock()
	}, true
}

// Seal excludes new workers and captures existing work. The client calls stop
// before closing its pool and wait after. Both callbacks run outside the lock.
func (r *Registry) Seal() (stop, wait func()) {
	r.mu.Lock()
	r.closed.Store(true)
	workers := r.workers
	r.workers = nil
	r.mu.Unlock()
	return func() {
			for entry := range workers {
				entry.worker.Stop()
			}
		}, func() {
			for entry := range workers {
				<-entry.done
			}
		}
}
