package methods

import "github.com/codermaybe/ethguard/internal/rpccall/adjudication"

// MethodGetBlockTransactionCountByHash is the JSON-RPC method spelling this
// file owns. It counts transactions in one immutable block and is distinct
// from eth_getTransactionCount, which returns an account nonce.
const MethodGetBlockTransactionCountByHash = "eth_getBlockTransactionCountByHash"

// blockTransactionCountByHashSpec is the method's execution contract:
// quantity comparison over the strict resolver. No whole-key compatibility
// correction applies to this method.
func blockTransactionCountByHashSpec() adjudication.ReadPlan {
	const allowNull = true
	return adjudication.ReadPlan{
		Method:    MethodGetBlockTransactionCountByHash,
		Workload:  adjudication.WorkloadSmall,
		Engine:    adjudication.NewCheckedStrictEngine(standardNullableQuantityProcessing(MethodGetBlockTransactionCountByHash, allowNull), adjudication.RuleCompareQuantity),
		Normalize: standardNullableQuantityResult(MethodGetBlockTransactionCountByHash, allowNull),
	}
}

func blockTransactionCountByHashDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "TransactionCount",
		Alignment: "v1.17.10",
	}
}
