// Package ethadapter presents EthGuard through go-ethereum business types.
// Its Client shares the supplied core's execution and lifecycle. Conversion
// failures are adapter errors; they do not rewrite the core's recorded result.
package ethadapter

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/rpc"
	ethereum "github.com/ethereum/go-ethereum"
)

// Client is a go-ethereum-shaped view of one EthGuard execution owner.
type Client struct {
	core   *ethguard.Client
	audit  func(context.Context, AuditEvent)
	logger *slog.Logger
}

// Option configures observation, never execution or conversion policy.
type Option func(*Client)

// WithAudit installs a synchronous observer, independently of the shared logger.
// Observers must return promptly and must not call Close or Unsubscribe from a
// subscription callback. Panics are isolated and never change the business result.
func WithAudit(fn func(context.Context, AuditEvent)) Option {
	return func(c *Client) { c.audit = fn }
}

// New shares core's lifecycle. A nil core is rejected by calls before execution.
func New(core *ethguard.Client, opts ...Option) *Client {
	c := &Client{core: core, logger: core.Logger()}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// Open constructs a core and adapter from one configuration.
func Open(cfg ethguard.Config, opts ...Option) (*Client, error) {
	core, err := ethguard.Open(cfg)
	if err != nil {
		return nil, err
	}
	return New(core, opts...), nil
}

// OpenContext checks entry cancellation without binding the client lifetime.
func OpenContext(ctx context.Context, cfg ethguard.Config, opts ...Option) (*Client, error) {
	core, err := ethguard.OpenContext(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return New(core, opts...), nil
}

// Dial constructs a lazy client from one or more immutable endpoints.
func Dial(endpoints ...string) (*Client, error) {
	core, err := ethguard.Dial(endpoints...)
	if err != nil {
		return nil, err
	}
	return New(core), nil
}

// DialContext checks ctx during construction without retaining it as a lifetime.
func DialContext(ctx context.Context, endpoints ...string) (*Client, error) {
	core, err := ethguard.DialContext(ctx, endpoints...)
	if err != nil {
		return nil, err
	}
	return New(core), nil
}

// Core returns the shared execution owner and its full evidence surface.
func (c *Client) Core() *ethguard.Client {
	if c == nil {
		return nil
	}
	return c.core
}

// Status returns the shared execution owner's memory-only status snapshot.
func (c *Client) Status() ethguard.StatusReport {
	return c.Core().Status()
}

// Close closes the shared core and its upstream connections.
func (c *Client) Close() {
	if c != nil && c.core != nil {
		c.core.Close()
	}
}

// AuditEvent separates core execution from adapter conversion. CallResult.Err
// and CoreErr describe the same core call; AdapterErr is never inserted there.
// For a direct *ethguard.RevertError, both fields share the audit snapshot.
// Changes to its Data and DataRaw cannot reach the caller's error.
type AuditEvent struct {
	Subscription     *SubscriptionAudit
	Method           string
	Duration         time.Duration
	CallResult       ethguard.CallResult
	ConversionReport ConversionReport
	CoreErr          error
	AdapterErr       error
	EvidenceScope    EvidenceScope
}

// EvidenceScope describes observed carriers, not proof of absent extensions.
// In particular, Forwarded with ExtensionsObserved=false does not prove that
// a provider supplied no fields outside the public ethapi model.
type EvidenceScope struct {
	Forwarded              bool
	ExtensionsObserved     bool
	SourceEvidenceObserved bool
}

func (c *Client) observing() bool { return c != nil && (c.audit != nil || c.logger != nil) }

func (c *Client) observe(ctx context.Context, method string, started time.Time, result ethguard.CallResult, report ConversionReport, coreErr, adapterErr error) {
	if !c.observing() {
		return
	}
	// Observation is not part of the operation's business conclusion. This also
	// protects successful broadcasts from being made retryable by a bad sink.
	defer func() { _ = recover() }()
	level := slog.LevelDebug
	if coreErr != nil || adapterErr != nil {
		level = slog.LevelWarn
	}
	// An installed audit runs before even consulting the logger: a handler's
	// Enabled method may panic, and must not suppress the independent event.
	if c.audit == nil && !c.logger.Enabled(ctx, level) {
		return
	}
	scope := EvidenceScope{SourceEvidenceObserved: result.SourceEvidence != nil}
	if result.Decision != nil {
		scope.Forwarded = result.Decision.Status == rpc.Forwarded
		scope.ExtensionsObserved = result.Decision.Extensions != nil
		if result.Decision.Extensions != nil && len(result.Decision.Extensions.Fields) != 0 {
			report.add("Decision.Extensions", "provider extensions remain in CallResult and are not embedded in geth objects")
		}
	}
	duration := time.Since(started)
	if c.audit != nil {
		event := AuditEvent{
			Method: method, Duration: duration, CallResult: result.Clone(),
			ConversionReport: ConversionReport{Omissions: append([]ConversionOmission(nil), report.Omissions...)},
			CoreErr:          coreErr, AdapterErr: adapterErr, EvidenceScope: scope,
		}
		if _, ok := coreErr.(*ethguard.RevertError); ok { //nolint:errorlint // CallResult.Clone isolates only direct reverts and preserves wrapped errors.
			event.CoreErr = event.CallResult.Err
		}
		func() { defer func() { _ = recover() }(); c.audit(ctx, event) }()
		if c.logger == nil || !c.logger.Enabled(ctx, level) {
			return
		}
	}
	attrs := []slog.Attr{slog.String("method", method), slog.Duration("duration", duration), slog.Any("core_error", coreErr), slog.Any("adapter_error", adapterErr), slog.Int("omissions", len(report.Omissions)), slog.Any("evidence_scope", scope)}
	if d := result.Decision; d != nil {
		attrs = append(attrs, slog.String("status", d.Status.String()), slog.Int("support", len(d.Support)), slog.Int("basis", d.Adjudication.Basis))
	}
	if d := result.WriteDecision; d != nil {
		support := 0
		for _, source := range d.Sources {
			if d.Hash != "" && source.Hash == d.Hash {
				support++
			}
		}
		attrs = append(attrs, slog.String("write_status", d.Status.String()), slog.Int("support", support), slog.Int("basis", d.Adjudication.Basis), slog.String("transaction_hash", d.Hash))
	}
	c.logger.LogAttrs(ctx, level, "ethadapter call", attrs...)
}

// execute runs input preparation, delegates to the shared core, converts the
// business result, and emits the audit event.
func execute[A, B any](c *Client, ctx context.Context, method string,
	prepare func() (ConversionReport, error),
	invoke func(context.Context, *ethguard.Client) (A, ethguard.CallResult, error),
	convert func(A, ethguard.CallResult) (B, ConversionReport, error),
) (B, error) {
	var zero, out B
	var started time.Time
	if c.observing() {
		started = time.Now()
	}
	report, err := prepare()
	if err == nil && (c == nil || c.core == nil) {
		err = conversionError("Client", "core", "nil execution owner", nil)
	}
	if err != nil {
		c.observe(ctx, method, started, ethguard.CallResult{}, report, nil, err)
		return zero, err
	}
	value, result, coreErr := invoke(ctx, c.core)
	var adapterErr error
	if coreErr == nil {
		var converted ConversionReport
		out, converted, adapterErr = convert(value, result)
		report.merge(converted)
	}
	c.observe(ctx, method, started, result, report, coreErr, adapterErr)
	if coreErr != nil {
		return zero, adapterBusinessError(coreErr)
	}
	if adapterErr != nil {
		return zero, adapterErr
	}
	return out, nil
}

func adapterBusinessError(err error) error {
	if errors.Is(err, ethguard.ErrNotFound) {
		return ethereum.NotFound
	}
	return err
}

func identity[T any](value T, _ ethguard.CallResult) (T, ConversionReport, error) {
	return value, ConversionReport{}, nil
}

// RevertErrorData copies the native error's decoded Data without inventing an
// RPC error code or reinterpreting DataRaw. Non-nil empty Data returns a non-nil
// empty slice and true; nil Data returns nil and false, even if DataRaw is hex.
func RevertErrorData(err error) ([]byte, bool) {
	var revert *ethguard.RevertError
	if !errors.As(err, &revert) || revert == nil {
		return nil, false
	}
	if revert.Data == nil {
		return nil, false
	}
	return bytes.Clone(revert.Data), true
}
