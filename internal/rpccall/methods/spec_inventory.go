package methods

import "github.com/codermaybe/ethguard/internal/rpccall/adjudication"

// readMethods is the single registration inventory. Each entry binds a
// method-owned execution contract to its independent coverage metadata.
// Order is stable for registry diagnostics and coverage tooling.
var readMethods = []struct {
	spec       func() adjudication.ReadPlan
	descriptor func() MethodDescriptor
}{
	{chainIDSpec, chainIDDescriptor},
	{getBlockByHashSpec, getBlockByHashDescriptor},
	{getBlockByNumberSpec, getBlockByNumberDescriptor},
	{getBalanceSpec, getBalanceDescriptor},
	{getTransactionReceiptSpec, getTransactionReceiptDescriptor},
	{transactionByHashSpec, transactionByHashDescriptor},
	{transactionInBlockSpec, transactionInBlockDescriptor},
	{getBlockReceiptsSpec, getBlockReceiptsDescriptor},
	{getTransactionCountSpec, getTransactionCountDescriptor},
	{blockTransactionCountByHashSpec, blockTransactionCountByHashDescriptor},
	{blockTransactionCountByNumberSpec, blockTransactionCountByNumberDescriptor},
	{getStorageAtSpec, getStorageAtDescriptor},
	{getCodeSpec, getCodeDescriptor},
	{callSpec, callDescriptor},
	{simulateV1Spec, simulateV1Descriptor},
	{estimateGasSpec, estimateGasDescriptor},
	{getLogsSpec, getLogsDescriptor},
	{feeHistorySpec, feeHistoryDescriptor},
	{gasPriceSpec, gasPriceDescriptor},
	{maxPriorityFeePerGasSpec, maxPriorityFeePerGasDescriptor},
	{blobBaseFeeSpec, blobBaseFeeDescriptor},
	{blockNumberSpec, blockNumberDescriptor},
	{createAccessListSpec, createAccessListDescriptor},
	{peerCountSpec, peerCountDescriptor},
	{syncingSpec, syncingDescriptor},
	{netVersionSpec, netVersionDescriptor},
	{listeningSpec, listeningDescriptor},
}

// Specs returns the registered method contracts with fresh declaration slices.
func Specs() []adjudication.ReadPlan {
	specs := make([]adjudication.ReadPlan, len(readMethods))
	for i, method := range readMethods {
		specs[i] = method.spec()
	}
	return specs
}
