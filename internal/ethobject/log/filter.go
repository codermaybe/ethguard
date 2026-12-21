package log

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
)

// FreezeFilterQuery gives unary and streaming filters an owned canonical
// model, including the method-level exclusion of hash and range selectors.
func FreezeFilterQuery(q ethapi.FilterQuery) (ethapi.FilterQuery, error) {
	raw, err := json.Marshal(q)
	if err != nil {
		return ethapi.FilterQuery{}, fmt.Errorf("%w: filter query: %v", rpc.ErrInvalidRequest, err)
	}
	raw, err = foldFilterSpelling(raw)
	if err != nil {
		return ethapi.FilterQuery{}, fmt.Errorf("%w: filter query: %v", rpc.ErrInvalidRequest, err)
	}
	checked, err := ethapi.NewFilterQuery(raw)
	if err != nil {
		return ethapi.FilterQuery{}, fmt.Errorf("%w: filter query: %v", rpc.ErrInvalidRequest, err)
	}
	if hash := checked.FilterByBlockHash; hash != nil {
		// The hash schema is open, so this exclusion belongs to the method.
		_, from := hash.AdditionalProperties["fromBlock"]
		_, to := hash.AdditionalProperties["toBlock"]
		if from || to {
			return ethapi.FilterQuery{}, fmt.Errorf("ethguard: cannot specify both block hash and from/to blocks: %w", rpc.ErrInvalidRequest)
		}
	}
	return checked, nil
}

// FilterArgument re-validates the generated filter union and spells the wire
// argument from the constructor's canonical copy: the re-validated model is
// re-marshalled and that frozen canonical spelling is what the request
// carries, so directly constructed values ride the wire canonicalized
// (lowercase addresses and hashes) rather than in their original case.
// Address, topics and open-object extras pass through the canonical bytes
// exactly, never through float64. The range branch keeps the project
// defaults — a missing fromBlock stays "0x0" and a missing toBlock "latest",
// rewrites the earliest tag to the
// explicit 0x0 height, and rejects pending bounds locally. The hash branch
// is an open object, so from/to members cannot be schema-forbidden there;
// the method's own mutual exclusion rejects them as an input error.
func FilterArgument(q ethapi.FilterQuery) (map[string]any, error) {
	checked, err := FreezeFilterQuery(q)
	if err != nil {
		return nil, err
	}
	// Consume the constructor's canonical copy: the original bytes are
	// discarded after validation, so the wire spelling is the audited
	// canonical one.
	canonical, err := json.Marshal(checked)
	if err != nil {
		return nil, fmt.Errorf("%w: filter query: %v", rpc.ErrInvalidRequest, err)
	}
	var members map[string]any
	decoder := json.NewDecoder(bytes.NewReader(canonical))
	decoder.UseNumber()
	if err := decoder.Decode(&members); err != nil {
		return nil, fmt.Errorf("%w: filter query: %v", rpc.ErrInvalidRequest, err)
	}
	// The decoded map is ours. Only range bounds need wire-level changes.
	if checked.FilterByBlockHash != nil {
		return members, nil
	}
	if err := filterBound(members, "fromBlock", "0x0"); err != nil {
		return nil, err
	}
	if err := filterBound(members, "toBlock", "latest"); err != nil {
		return nil, err
	}
	return members, nil
}

// filterBound defaults only absent bounds and rewrites earliest in place.
func filterBound(members map[string]any, key, fallback string) error {
	raw, present := members[key]
	if !present {
		members[key] = fallback
		return nil
	}
	text, ok := raw.(string)
	if !ok {
		return fmt.Errorf("%w: filter block bound must be a string", rpc.ErrInvalidRequest)
	}
	if strings.EqualFold(text, "pending") {
		return fmt.Errorf("ethguard: pending filter bound is not supported: %w", rpc.ErrInvalidRequest)
	}
	if strings.EqualFold(text, "earliest") {
		members[key] = "0x0"
	}
	return nil
}
