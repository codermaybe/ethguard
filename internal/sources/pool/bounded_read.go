package pool

import (
	"context"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// CheckBoundedRead checks the fixed fleet without dialing or filtering it.
// Both ceilings must be positive, even when chain identity is unconstrained.
func (p *Pool) CheckBoundedRead(responseLimit, identityResponseLimit int64) error {
	if err := validateReadLimits(responseLimit, identityResponseLimit); err != nil {
		return err
	}
	if responseLimit == 0 || identityResponseLimit == 0 {
		return fmt.Errorf("pool: bounded read requires two positive response limits: %w", rpc.ErrInvalidRequest)
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closeDone != nil {
		return ErrClosed
	}
	return checkBoundedReadMembers(p.sources, responseLimit, identityResponseLimit)
}

// Check the captured basis before scheduling can hide a gated member or
// Forward can dial its first source. A business-only limit requires no
// identity capability declaration.
func (p *Pool) preflightRead(ctx context.Context, opts CollectOptions) error {
	if opts.ResponseLimit == 0 && opts.IdentityResponseLimit == 0 {
		return nil
	}
	if err := ContextError(ctx); err != nil {
		return err
	}
	if opts.IdentityResponseLimit == 0 {
		return validateReadLimits(opts.ResponseLimit, 0)
	}
	if opts.Sources == nil && opts.SourceIDs == nil {
		return p.CheckBoundedRead(opts.ResponseLimit, opts.IdentityResponseLimit)
	}
	if err := validateReadLimits(opts.ResponseLimit, opts.IdentityResponseLimit); err != nil {
		return err
	}
	members := opts.Sources
	if members == nil {
		var err error
		members, err = p.sourcesByIDs(opts.SourceIDs)
		if err != nil {
			return err
		}
	}
	return checkBoundedReadMembers(members, opts.ResponseLimit, opts.IdentityResponseLimit)
}

func validateReadLimits(responseLimit, identityResponseLimit int64) error {
	if responseLimit < 0 || responseLimit > jsonsafe.MaxBodyBytes || identityResponseLimit < 0 || identityResponseLimit > jsonsafe.MaxBodyBytes {
		return fmt.Errorf("pool: response limits must be within 0..%d: %w", jsonsafe.MaxBodyBytes, rpc.ErrInvalidRequest)
	}
	if identityResponseLimit > 0 && responseLimit == 0 {
		return fmt.Errorf("pool: bounded identity requires a positive business response limit: %w", rpc.ErrInvalidRequest)
	}
	return nil
}

func checkBoundedReadMembers(members []*Source, responseLimit, identityResponseLimit int64) error {
	if len(members) == 0 {
		return ErrNoEligibleSource
	}
	for i, src := range members {
		if src == nil {
			return fmt.Errorf("pool: nil bounded-read member at index %d: %w", i, rpc.ErrInvalidRequest)
		}
		if !src.supportsBoundedReads {
			return fmt.Errorf("pool: member at index %d: %w", i, upstream.ErrBoundedReadUnsupported)
		}
		if src.connectionReadLimit > 0 {
			for _, limit := range [...]int64{responseLimit, identityResponseLimit} {
				if limit > src.connectionReadLimit {
					return fmt.Errorf("pool: response limit %d exceeds member %d connection ceiling %d: %w: %w", limit, i, src.connectionReadLimit, upstream.ErrBoundedReadUnsupported, rpc.ErrInvalidRequest)
				}
			}
		}
	}
	return nil
}

func checkBoundedReadTransport(client upstream.Transport) error {
	if _, ok := client.(upstream.BoundedCaller); !ok {
		return fmt.Errorf("pool: declared adapter has no bounded business call: %w", upstream.ErrBoundedReadUnsupported)
	}
	if _, ok := client.(upstream.BoundedIdentityProber); !ok {
		return fmt.Errorf("pool: declared adapter has no bounded identity probe: %w", upstream.ErrBoundedReadUnsupported)
	}
	return nil
}
