package adjudication

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

type countingCapture struct {
	mu      sync.Mutex
	records int
}

func (c *countingCapture) Record(stage, method string, source rpc.SourceRef, value []byte, errText string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records++
}

func TestInvocationSharesOneIDAndFrozenBasis(t *testing.T) {
	basis := FreezeBasis([]rpc.SourceRef{{ID: "a"}}, Corroboration{Mode: rpc.CorroborationMajority, Floor: 2})
	in := NewInvocation(NewInvocationID(), basis, WithRequiredCorroboration())
	if in.ID() == "" {
		t.Fatal("invocation id is empty")
	}
	if !in.RequireCorroboration() {
		t.Fatal("required-corroboration option was dropped")
	}
	if got, want := in.Basis().Size(), 1; got != want {
		t.Fatalf("invocation basis size = %d, want %d", got, want)
	}
}

func TestInvocationConcurrentBasisAndCapture(t *testing.T) {
	capture := &countingCapture{}
	in := NewInvocation(NewInvocationID(), FreezeBasis([]rpc.SourceRef{{ID: "a"}, {ID: "b"}},
		Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}), WithInvocationCapture(capture))
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Fan-out branches copy the invocation by value and read it
			// concurrently; the capture is shared and records from every
			// branch.
			in.Capture().Record("response", "eth_test", rpc.SourceRef{ID: "a"}, json.RawMessage("null"), "")
			if in.Basis().Size() != 2 {
				t.Error("concurrent reader saw a mutated basis")
			}
		}()
	}
	wg.Wait()
	if capture.records != 16 {
		t.Fatalf("capture lost records: %d", capture.records)
	}
}

func TestInvocationIDGenerationIsUnique(t *testing.T) {
	seen := make(map[InvocationID]struct{})
	for i := 0; i < 100; i++ {
		id := NewInvocationID()
		if id == "" {
			t.Fatal("generated invocation id is empty")
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("invocation id %s generated twice", id)
		}
		seen[id] = struct{}{}
	}
}

// Basis hands out a private copy: mutating the returned members must never
// reach the invocation's internal slice — the accessor closes the S0
// immutability contract that FreezeBasis alone does not.
func TestInvocationBasisAccessorDoesNotShareMembers(t *testing.T) {
	in := NewInvocation(NewInvocationID(), FreezeBasis([]rpc.SourceRef{{ID: "a"}, {ID: "b"}},
		Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}))
	basis := in.Basis()
	basis.Members[0] = rpc.SourceRef{ID: "mutated"}
	basis.Members[1].Name = "mutated"
	again := in.Basis()
	if again.Members[0].ID != "a" || again.Members[1].Name != "" {
		t.Fatalf("Basis() leaked the internal member slice: %+v", again.Members)
	}
	if got := again.Size(); got != 2 {
		t.Fatalf("basis size = %d, want 2", got)
	}
}
