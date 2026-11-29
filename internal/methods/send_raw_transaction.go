package methods

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codermaybe/ethguard/internal/rpcengine"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodSendRawTransaction is the write-side JSON-RPC method spelling this
// file owns. It has no read-registry spec: the write pipeline owns its
// collection and adjudication (pool.Broadcast + relative-trust resolution),
// and the descriptor below only records that ownership in the inventory.
const MethodSendRawTransaction = "eth_sendRawTransaction"

func sendRawTransactionDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Name:      MethodSendRawTransaction,
		Kind:      WriteMethod,
		Family:    FamilyWrite,
		Coverage:  CoverageRegistered,
		Policy:    "WritePipeline",
		Adapter:   "SendTransaction",
		Alignment: "v1.17.10",
		Notes:     "Root Client.SendRawTransaction; broadcast + relative-trust, no read registry policy.",
	}
}

// InterpretSendRawTransaction classifies the write method without rebuilding protocol errors.
// Its interpretation preserves the original answer and communication facts.
func InterpretSendRawTransaction(source rpc.SourceRef, response *rpc.Response) rpc.SourceAnswer {
	answer := rpc.SourceAnswer{SourceSummary: rpc.SourceSummary{Source: source}}
	if response.CandidateErr(true) == nil {
		if response.Answer.Kind == rpc.AnswerProtocolError {
			answer.Rejection = response.Answer.RPCError.Clone()
			response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
		} else {
			var hash string
			if json.Unmarshal(response.Answer.Result, &hash) != nil || !isWriteHash(hash) {
				response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: fmt.Errorf("write: invalid transaction hash: %w", rpc.ErrMalformedResponse)}
			} else {
				response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
				answer.Hash = strings.ToLower(hash)
			}
		}
	}
	answer.SourceSummary = (rpcengine.SourceVerdict{Source: source, Method: response.Answer.Interpretation, Kind: rpc.VerdictUnusable}).Summary(*response)
	return answer
}

func isWriteHash(value string) bool {
	if strings.HasPrefix(value, "0x") || strings.HasPrefix(value, "0X") {
		value = value[2:]
	}
	var hash [32]byte
	if len(value) != hex.EncodedLen(len(hash)) {
		return false
	}
	_, err := hex.Decode(hash[:], []byte(value))
	return err == nil
}
