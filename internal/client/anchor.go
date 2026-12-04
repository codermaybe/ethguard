package client

import (
	"context"
	"fmt"
	"strings"

	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

// anchorResult assembles the standalone anchor operation's completion: the
// top-level decision states the query itself — a corroborated establishment
// reads Corroborated with the evidence as its reference, a failed
// establishment reads Unknown with whatever evidence formed — and no value
// is claimed. The establishment's supporters live on the Reference; the
// decision does not duplicate the adjudication chain.
func anchorResult(ref rpc.ReferenceEvidence, err error) CallResult {
	evidence := ref.Clone()
	status := rpc.Unknown
	if err == nil {
		status = ref.Status
	}
	return CallResult{Decision: &rpc.Decision{
		Status:    status,
		Reference: &evidence,
	}}
}

// AnchorBlockHash returns a newly established corroborated block reference
// behind moving-tag reads through the library-owned anchor strategy.
func (c *Client) AnchorBlockHash(ctx context.Context) (string, CallResult, error) {
	ref, result, err := c.anchorOperation(ctx, "", false)
	if err != nil {
		return "", result, err
	}
	return ref.Hash, result, nil
}

// AnchorBlockHashForTag establishes a fixed-majority reference for the
// requested moving tag without changing its finality semantics. The returned
// evidence is provider-backed agreement, not independent consensus proof.
func (c *Client) AnchorBlockHashForTag(ctx context.Context, tag string) (string, CallResult, error) {
	ref, result, err := c.anchorOperation(ctx, tag, true)
	if err != nil {
		return "", result, err
	}
	return ref.Hash, result, nil
}

// AnchorBlockHeight returns the height of the currently corroborated block
// reference. It rides the same establishment as AnchorBlockHash — the
// response carries number and hash together, so no extra fan-out is
// needed.
func (c *Client) AnchorBlockHeight(ctx context.Context) (uint64, CallResult, error) {
	ref, result, err := c.anchorOperation(ctx, "", false)
	if err != nil {
		return 0, result, err
	}
	return ref.Height, result, nil
}

func (c *Client) anchorOperation(ctx context.Context, tag string, tagged bool) (rpc.ReferenceEvidence, CallResult, error) {
	return executeOperation(c, ctx, runtime.CallEntryAnchor, "", func(e *execution) (rpc.ReferenceEvidence, CallResult, error) {
		// The root binds capture and admits A before any lowercase or clone.
		release, err := e.reservation.AcquireProcessing(e.ctx)
		if err != nil {
			return rpc.ReferenceEvidence{}, CallResult{}, err
		}
		lowered, checked, err := func() (string, rpc.Decision, error) {
			defer release()
			decision, err := e.reservation.CheckInput("", []any{tag})
			if err != nil {
				return "", decision, err
			}
			if !tagged {
				return "", rpc.Decision{}, nil
			}
			lowered := strings.ToLower(tag)
			switch lowered {
			case "latest", "safe", "finalized":
				return lowered, rpc.Decision{}, nil
			default:
				return "", rpc.Decision{Status: rpc.Unknown}, fmt.Errorf("ethguard: anchor tag %q is not an anchorable moving tag: %w", tag, rpc.ErrInvalidRequest)
			}
		}()
		if err != nil {
			return rpc.ReferenceEvidence{}, CallResult{Decision: decisionOf(checked)}, err
		}
		ref, err := c.establishAnchor(e.ctx, lowered, e.reservation)
		if tagged {
			ref.Tag = lowered
		}
		// Partial reference facts must still be copied after cancellation.
		release, gateErr := e.reservation.AcquireProcessing(context.WithoutCancel(e.ctx))
		if gateErr != nil {
			panic(gateErr) // a live root must retain its delivery ownership
		}
		defer release()
		return ref, anchorResult(ref, err), err
	})
}
