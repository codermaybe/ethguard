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
	answer, _ := InterpretSendRawTransactionWithScope(source, response, nil)
	return answer
}

// InterpretSendRawTransactionWithScope keeps payload processing under the
// caller's permit while response validation may invoke arbitrary error hooks.
// Its error reports a processing interruption; method refusals stay on Answer.
func InterpretSendRawTransactionWithScope(source rpc.SourceRef, response *rpc.Response, scope *adjudication.ProcessingScope) (rpc.SourceAnswer, error) {
	answer := rpc.SourceAnswer{SourceSummary: (adjudication.SourceVerdict{Source: source,
		Method: response.Answer.Interpretation, Kind: rpc.VerdictUnusable}).Summary(*response)}
	if err := scope.Resume(); err != nil {
		return answer, err
	}
	var candidateErr error
	if err := scope.Outside(func() error { candidateErr = response.CandidateErr(true); return nil }); err != nil {
		return answer, err
	}
	if candidateErr == nil {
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
	answer.SourceSummary = (adjudication.SourceVerdict{Source: source, Method: response.Answer.Interpretation, Kind: rpc.VerdictUnusable}).Summary(*response)
	return answer, nil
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
