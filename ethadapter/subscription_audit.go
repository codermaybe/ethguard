package ethadapter

import (
	"context"
	"log/slog"
	"time"
)

func (c *Client) observeSubscription(ctx context.Context, method string, started time.Time, detail *SubscriptionAudit, report ConversionReport, coreErr, adapterErr error) {
	defer func() { _ = recover() }()
	duration := time.Since(started)
	// A failed setup has detached and can call the host logger. Close joins
	// established streams, so those workers can only invoke the audit hook.
	logFailure := c.logger != nil && detail.Phase == "setup" && (coreErr != nil || adapterErr != nil)
	basis := detail.Basis
	if c.audit != nil {
		// The hook may mutate the event, including its member slice and phase.
		detail.Basis.Members = append([]string(nil), basis.Members...)
		event := AuditEvent{
			Method: method, Duration: duration, Subscription: detail,
			ConversionReport: ConversionReport{Omissions: append([]ConversionOmission(nil), report.Omissions...)},
			CoreErr:          coreErr, AdapterErr: adapterErr,
		}
		func() { defer func() { _ = recover() }(); c.audit(ctx, event) }()
	}
	if logFailure {
		c.logger.LogAttrs(ctx, slog.LevelWarn, "ethadapter subscription",
			slog.String("method", method), slog.String("phase", "setup"), slog.Duration("duration", duration),
			slog.Int("basis", len(basis.Members)), slog.Int("quorum", basis.Quorum), slog.Any("tier", basis.Tier),
			slog.Any("core_error", coreErr), slog.Any("adapter_error", adapterErr), slog.Int("omissions", len(report.Omissions)),
			slog.Uint64("path_version", 0), slog.Int("appended", 0), slog.Int("retracted", 0))
	}
}
