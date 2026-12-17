package adjudication

import (
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestFreezeBasisCopiesMembersAndRule(t *testing.T) {
	members := []rpc.SourceRef{{Name: "a", ID: "a"}, {Name: "b", ID: "b"}}
	rule := Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}
	basis := FreezeBasis(members, rule)
	rule.Floor = 3
	if basis.Required() != 2 {
		t.Fatalf("frozen basis followed a later rule: %+v", basis)
	}
	members[0].Name = "mutated"
	if basis.Member(0).Name != "a" {
		t.Fatalf("frozen basis shares the caller's member slice: %v", basis.members)
	}
	member := basis.Member(1)
	member.Name = "mutated"
	if basis.Member(1).Name != "b" || member == basis.Member(1) {
		t.Fatalf("member accessor leaked a mutable reference: %v", basis)
	}
}

func TestBasisSizeCountsEveryMember(t *testing.T) {
	basis := FreezeBasis([]rpc.SourceRef{{ID: "a"}, {ID: "b"}, {ID: "c"}}, Corroboration{Mode: rpc.CorroborationMajority, Floor: 2})
	if basis.Size() != 3 {
		t.Fatalf("basis size = %d, want 3", basis.Size())
	}
	// Majority over a three-member basis: two supporters.
	if got, want := basis.Required(), 2; got != want {
		t.Fatalf("basis required = %d, want %d", got, want)
	}
	// The floor is an integrity bound: a five-member basis with H=4 needs four.
	basis = FreezeBasis([]rpc.SourceRef{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}, {ID: "e"}}, Corroboration{Mode: rpc.CorroborationMajority, Floor: 4})
	if got, want := basis.Required(), 4; got != want {
		t.Fatalf("floored basis required = %d, want %d", got, want)
	}
}
