// Package fieldprojection extracts complete unknown members using the same
// generated concrete response shapes that validate and project official data.
package fieldprojection

import (
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// Extract retains independent unknown values only after the source's official
// admission succeeds. The generated reader selects each concrete branch and
// stops at the first unknown member. No secondary schema table is compiled.
func Extract(method string, source rpc.SourceRef, value jsonsafe.Value) (adjudication.ExtensionSample, error) {
	return adjudication.ExtractExtensions(source, value, func(v jsonsafe.Value, visit func([]string, jsonsafe.Value) error) error {
		return response.WalkUnknown(method, v, visit)
	})
}
