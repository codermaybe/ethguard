package ethadapter

import (
	"context"
	"log/slog"
	"time"
)

// Reports and all variable observation preparation are created while the
// corresponding reservation holds D. Calling user observers happens after D.
type preparedSubscriptionObservation struct {
	event AuditEvent
	attrs [12]slog.Attr
	level slog.Level
}

func (c *Client) prepareSubscriptionObservation(method string, detail *SubscriptionAudit, report ConversionReport, coreErr, adapterErr error) preparedSubscriptionObservation {
	var p preparedSubscriptionObservation
	if !c.observing() {
		return p
	}
	// Each observation owns its member backing; callbacks cannot alter the
	// fixed basis retained for later event and terminal observations.
	detail.Basis.Members = append([]string(nil), detail.Basis.Members...)
	p.event = AuditEvent{Method: method, Subscription: detail, ConversionReport: ConversionReport{Omissions: append([]ConversionOmission(nil), report.Omissions...)}, CoreErr: coreErr, AdapterErr: adapterErr}
	p.attrs = [12]slog.Attr{slog.String("method", method), slog.String("phase", detail.Phase), {}, slog.Int("basis", len(detail.Basis.Members)), slog.Int("quorum", detail.Basis.Quorum), slog.Any("tier", detail.Basis.Tier), slog.Any("core_error", coreErr), slog.Any("adapter_error", adapterErr), slog.Int("omissions", len(report.Omissions))}
	var version uint64
	var appended, retracted int
	switch {
	case detail.Head != nil:
		version = detail.Head.Path.NewVersion
		appended = len(detail.Head.Path.Appended)
		retracted = len(detail.Head.Path.Retracted)
	case detail.Logs != nil:
		version = detail.Logs.Path.NewVersion
		appended = len(detail.Logs.Path.Appended)
		retracted = len(detail.Logs.Path.Retracted)
	case detail.Receipts != nil:
		version = detail.Receipts.Path.NewVersion
		appended = len(detail.Receipts.Path.Appended)
		retracted = len(detail.Receipts.Path.Retracted)
	}
	p.attrs[9], p.attrs[10], p.attrs[11] = slog.Uint64("path_version", version), slog.Int("appended", appended), slog.Int("retracted", retracted)
	p.level = slog.LevelInfo
	if detail.Phase == "event" {
		p.level = slog.LevelDebug
	}
	if coreErr != nil || adapterErr != nil {
		p.level = slog.LevelWarn
	}
	return p
}

func (c *Client) observePreparedSubscription(ctx context.Context, started time.Time, p *preparedSubscriptionObservation) {
	if !c.observing() {
		return
	}
	defer func() { _ = recover() }()
	p.event.Duration = time.Since(started)
	p.attrs[2] = slog.Duration("duration", p.event.Duration)
	// Classify before exposing the mutable audit detail to caller code.
	failedSetup := p.event.Subscription.Phase == "setup" && (p.event.CoreErr != nil || p.event.AdapterErr != nil)
	if c.audit != nil {
		func() { defer func() { _ = recover() }(); c.audit(ctx, p.event) }()
	}
	// An established stream is joined by Close, so it cannot run a host log
	// handler. A failed setup has already detached before this call.
	if c.logger != nil && failedSetup {
		c.logger.LogAttrs(ctx, p.level, "ethadapter subscription", p.attrs[:]...)
	}
}

func (c *Client) observeSubscription(ctx context.Context, method string, started time.Time, detail *SubscriptionAudit, report ConversionReport, coreErr, adapterErr error) {
	p := c.prepareSubscriptionObservation(method, detail, report, coreErr, adapterErr)
	c.observePreparedSubscription(ctx, started, &p)
}
