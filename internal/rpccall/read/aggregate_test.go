package read

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
)

func testInvocation(snap adjudication.Corroboration, members []*pool.Source) adjudication.Basis {
	return FreezeBasis(members, snap)
}
