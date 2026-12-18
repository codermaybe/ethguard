package methods

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// MethodNetVersion is the JSON-RPC method spelling this file owns: the
// decimal network identity behind NetworkID.
const MethodNetVersion = "net_version"

// netVersionSpec is the method's execution contract: decimal identity over
// the strict resolver. No whole-key compatibility correction applies to this
// method.
func netVersionSpec() adjudication.ReadPlan {
	return adjudication.ReadPlan{
		Method:   MethodNetVersion,
		Workload: adjudication.WorkloadSmall, Engine: adjudication.NewCheckedStrictEngine(processNetworkVersion, adjudication.RuleCompareQuantity), Normalize: normalizeNetworkVersion,
	}
}

func netVersionDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "NetworkID",
		Alignment: "v1.17.10",
		Notes:     "Root Client.NetworkID (net_version).",
	}
}
