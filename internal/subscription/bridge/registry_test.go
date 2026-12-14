package bridge

import (
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

type independentLifecycle struct {
	stopped  chan struct{}
	done     chan struct{}
	onStop   func()
	stopOnce sync.Once
}

func (l *independentLifecycle) Stop() {
	l.stopOnce.Do(func() {
		if l.onStop != nil {
			l.onStop()
		}
		close(l.stopped)
	})
}
func (l *independentLifecycle) Done() <-chan struct{} { return l.done }

type registryOwner struct {
	Registry
	closeOnce sync.Once
}

func (o *registryOwner) close() {
	o.closeOnce.Do(func() {
		stop, wait := o.Seal()
		stop()
		wait()
	})
}

func independentClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	synctest.Wait()
	select {
	case <-ch:
	default:
		t.Fatalf("%s did not complete", what)
	}
}

func TestIndependentSubscriptionLifecycleEarlyDetachCannotEscapeCloseBarrier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		owner := new(registryOwner)
		life := &independentLifecycle{stopped: make(chan struct{}), done: make(chan struct{})}
		finish := sync.OnceFunc(func() { close(life.done) })
		t.Cleanup(finish)
		detach, ok := owner.Attach(life)
		if !ok {
			t.Fatal("open registry rejected worker")
		}
		detach()
		closed := make(chan struct{})
		go func() { owner.close(); close(closed) }()
		independentClosed(t, life.stopped, "registered lifecycle stop")
		select {
		case <-closed:
			t.Fatal("Close returned before native cleanup/delivery completion")
		default:
		}
		finish()
		independentClosed(t, closed, "Close barrier")
		detach()
		detach()
		if _, ok := owner.Attach(&independentLifecycle{stopped: make(chan struct{}), done: make(chan struct{})}); ok {
			t.Fatal("closed owner admitted new work")
		}
	})
}

func TestIndependentSubscriptionLifecycleStopRunsOutsideRegistryLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		owner := new(registryOwner)
		life := &independentLifecycle{stopped: make(chan struct{}), done: make(chan struct{})}
		callback := make(chan bool, 1)
		life.onStop = func() {
			other := &independentLifecycle{stopped: make(chan struct{}), done: make(chan struct{})}
			_, ok := owner.Attach(other)
			callback <- ok
			close(life.done)
		}
		if _, ok := owner.Attach(life); !ok {
			t.Fatal("open registry rejected worker")
		}
		closed := make(chan struct{})
		go func() { owner.close(); close(closed) }()
		synctest.Wait()
		select {
		case ok := <-callback:
			if ok {
				t.Fatal("stop callback observed open registry")
			}
		default:
			t.Fatal("Stop callback did not complete")
		}
		independentClosed(t, closed, "Close with reentrant registry probe")
	})
}

func TestIndependentSubscriptionLifecycleConcurrentAttachAndCloseShareBarrier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for range 20 {
			owner := new(registryOwner)
			start := make(chan struct{})
			var wg sync.WaitGroup
			var accepted atomic.Int32
			var stopped atomic.Int32
			for range 16 {
				wg.Go(func() {
					<-start
					life := &independentLifecycle{stopped: make(chan struct{}), done: make(chan struct{})}
					life.onStop = func() { stopped.Add(1); close(life.done) }
					detach, ok := owner.Attach(life)
					if !ok {
						return
					}
					accepted.Add(1)
					detach() // An early caller detach cannot remove unfinished work.
					<-life.done
					detach()
				})
			}
			for range 4 {
				wg.Go(func() { <-start; owner.close() })
			}
			close(start)
			done := make(chan struct{})
			go func() { wg.Wait(); close(done) }()
			independentClosed(t, done, "concurrent attachment and repeated close")
			if accepted.Load() != stopped.Load() {
				t.Fatalf("accepted=%d stopped=%d", accepted.Load(), stopped.Load())
			}
		}
	})
}
