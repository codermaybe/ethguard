package runtime

import (
	"context"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

func (stage *ReferenceStage) memberRefs() []rpc.SourceRef {
	sources := stage.pool.VotingMembers()
	refs := make([]rpc.SourceRef, len(sources))
	for index, source := range sources {
		refs[index] = source.Ref()
	}
	return refs
}

func facadeInvocation(_ context.Context, refs []rpc.SourceRef, rule adjudication.Corroboration) adjudication.Basis {
	return adjudication.FreezeBasis(refs, rule)
}
