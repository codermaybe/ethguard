package ethadapter

import (
	"context"
	"log/slog"
	"time"
)

func (c *Client) observeSubscription(ctx context.Context, method string, started time.Time, detail *SubscriptionAudit, report ConversionReport, coreErr, adapterErr error) {
	if !c.observing() {
		return
	}
	defer func() { _ = recover() }()
	failedSetup := detail.Phase == "setup" && (coreErr != nil || adapterErr != nil)
	event := AuditEvent{Method: method, Duration: time.Since(started), Subscription: detail, ConversionReport: ConversionReport{Omissions: append([]ConversionOmission(nil), report.Omissions...)}, CoreErr: coreErr, AdapterErr: adapterErr}
	attrs := []slog.Attr{slog.String("method", method), slog.String("phase", detail.Phase), slog.Duration("duration", event.Duration), slog.Int("basis", len(detail.Basis.Members)), slog.Int("quorum", detail.Basis.Quorum), slog.Any("tier", detail.Basis.Tier), slog.Any("core_error", coreErr), slog.Any("adapter_error", adapterErr), slog.Int("omissions", len(report.Omissions))}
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
	attrs = append(attrs, slog.Uint64("path_version", version), slog.Int("appended", appended), slog.Int("retracted", retracted))
	level := slog.LevelInfo
	if detail.Phase == "event" {
		level = slog.LevelDebug
	}
	if coreErr != nil || adapterErr != nil {
		level = slog.LevelWarn
	}
	if c.audit != nil {
		func() { defer func() { _ = recover() }(); c.audit(ctx, event) }()
	}
	// Established streams use the core's bounded status logger. In particular,
	// no host log handler runs on a worker whose completion Close must join.
	// Failed setup has already detached its worker and has no running bridge.
	if c.logger == nil || !failedSetup {
		return
	}
	c.logger.LogAttrs(ctx, level, "ethadapter subscription", attrs...)
}
