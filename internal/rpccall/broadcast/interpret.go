package broadcast

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// InterpretSendRawTransaction classifies the write method without rebuilding protocol errors.
// Its interpretation preserves the original answer and communication facts.
func InterpretSendRawTransaction(source rpc.SourceRef, response *rpc.Response) rpc.SourceAnswer {
	answer := rpc.SourceAnswer{SourceSummary: (adjudication.SourceVerdict{Source: source,
		Method: response.Answer.Interpretation, Kind: rpc.VerdictUnusable}).Summary(*response)}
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
				if !strings.HasPrefix(answer.Hash, "0x") {
					answer.Hash = "0x" + answer.Hash
				}
			}
		}
	}
	answer.SourceSummary = (adjudication.SourceVerdict{Source: source, Method: response.Answer.Interpretation, Kind: rpc.VerdictUnusable}).Summary(*response)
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
