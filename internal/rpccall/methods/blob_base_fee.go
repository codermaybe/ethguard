package methods

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// MethodBlobBaseFee is the JSON-RPC method spelling this file owns: the
// blob base-fee estimate.
const MethodBlobBaseFee = "eth_blobBaseFee"

// blobBaseFeeSpec is the method's execution contract: quantity sampling over
// the median resolver; the median resolver pins its comparison-key class
// internally. No whole-key compatibility correction applies to this method.
func blobBaseFeeSpec() adjudication.ReadPlan {
	return adjudication.ReadPlan{
		Method:    MethodBlobBaseFee,
		Workload:  adjudication.WorkloadSmall,
		Engine:    adjudication.NewCheckedMedianEngine(medianQuantityProcessing(MethodBlobBaseFee)),
		Normalize: standardQuantityResult(MethodBlobBaseFee),
	}
}

func blobBaseFeeDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Alignment: "v1.17.10",
	}
}
