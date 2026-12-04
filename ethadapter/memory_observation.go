package ethadapter

import (
	"context"
	"log/slog"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/rpc"
)

// The fixed array also supports pre-admission failure observation without
// allocating report/result copies outside an admitted processing phase.
type preparedObservation struct {
	event        AuditEvent
	attrs        [13]slog.Attr
	n            int
	writeSupport int
}

// prepareObservation runs under D. The result is only borrowed here: the owner
// supplies the final independent audit result after its cancellation commit.
func (c *Client) prepareObservation(method string, result ethguard.CallResult, report ConversionReport) preparedObservation {
	var p preparedObservation
	if !c.observing() {
		return p
	}
	if d := result.Decision; d != nil && d.Extensions != nil && len(d.Extensions.Fields) != 0 {
		report.add("Decision.Extensions", "provider extensions remain in CallResult and are not embedded in geth objects")
	}
	p.event.Method = method
	p.event.ConversionReport.Omissions = append([]ConversionOmission(nil), report.Omissions...)
	p.n = 6
	if d := result.Decision; d != nil {
		p.attrs[p.n] = slog.String("status", d.Status.String())
		p.n++
		p.attrs[p.n] = slog.Int("support", len(d.Support))
		p.n++
		p.attrs[p.n] = slog.Int("basis", d.Adjudication.Basis)
		p.n++
	}
	if d := result.WriteDecision; d != nil {
		support := 0
		for _, source := range d.Sources {
			if d.Hash != "" && source.Hash == d.Hash {
				support++
			}
		}
		p.writeSupport = support
		p.attrs[p.n] = slog.String("write_status", d.Status.String())
		p.n++
		p.attrs[p.n] = slog.Int("support", support)
		p.n++
		p.attrs[p.n] = slog.Int("basis", d.Adjudication.Basis)
		p.n++
		p.attrs[p.n] = slog.String("transaction_hash", d.Hash)
		p.n++
	}
	return p
}

func (c *Client) observePrepared(ctx context.Context, method string, started time.Time, p *preparedObservation, result ethguard.CallResult, outcome adapterbridge.Outcome) {
	if !c.observing() {
		return
	}
	defer func() { _ = recover() }()
	p.event.Method = method
	p.event.Duration = time.Since(started)
	p.event.CallResult = result
	p.event.CoreErr = outcome.CoreErr
	p.event.AdapterErr = outcome.AdapterErr
	p.event.EvidenceScope = EvidenceScope{SourceEvidenceObserved: result.SourceEvidence != nil}
	if d := result.Decision; d != nil {
		p.event.EvidenceScope.Forwarded = d.Status == rpc.Forwarded
		p.event.EvidenceScope.ExtensionsObserved = d.Extensions != nil
	}
	p.attrs[0] = slog.String("method", method)
	p.attrs[1] = slog.Duration("duration", p.event.Duration)
	p.attrs[2] = slog.Any("core_error", outcome.CoreErr)
	p.attrs[3] = slog.Any("adapter_error", outcome.AdapterErr)
	p.attrs[4] = slog.Int("omissions", len(p.event.ConversionReport.Omissions))
	p.attrs[5] = slog.Any("evidence_scope", &p.event.EvidenceScope)
	p.n = 6
	// Commit may change statuses after preparation. These are fixed slots and
	// scalar projections of the owner's final audit result, never a new clone.
	if d := result.Decision; d != nil {
		p.attrs[p.n] = slog.String("status", d.Status.String())
		p.n++
		p.attrs[p.n] = slog.Int("support", len(d.Support))
		p.n++
		p.attrs[p.n] = slog.Int("basis", d.Adjudication.Basis)
		p.n++
	}
	if d := result.WriteDecision; d != nil {
		p.attrs[p.n] = slog.String("write_status", d.Status.String())
		p.n++
		p.attrs[p.n] = slog.Int("support", p.writeSupport)
		p.n++
		p.attrs[p.n] = slog.Int("basis", d.Adjudication.Basis)
		p.n++
		p.attrs[p.n] = slog.String("transaction_hash", d.Hash)
		p.n++
	}
	if c.audit != nil {
		func() { defer func() { _ = recover() }(); c.audit(ctx, p.event) }()
	}
	if c.logger != nil {
		level := slog.LevelDebug
		if outcome.CoreErr != nil || outcome.AdapterErr != nil {
			level = slog.LevelWarn
		}
		c.logger.LogAttrs(ctx, level, "ethadapter call", p.attrs[:p.n]...)
	}
}
