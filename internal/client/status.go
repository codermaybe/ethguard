package client

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/codermaybe/ethguard/internal/runtime"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

const statusTextLimit = 512

// StatusReport is a memory-only observation. Its slices belong to the caller.
// Mode describes the configured rule, not the evidence of a previous call.
type StatusReport struct {
	Memory        MemoryStatus
	At            time.Time
	Mode          rpc.CorroborationMode
	Closed        bool
	Sources       []SourceStatus
	Subscriptions []SubscriptionStatus
}

// MemoryStatus reports live concurrency and subscription accounting, not measured heap/RSS.
type MemoryStatus = runtime.MemorySnapshot

// SourceStatus reuses existing health counters without retaining error chains.
// Health.LastError is nil; LastError contains the bounded diagnostic text.
type SourceStatus struct {
	Source rpc.SourceRef
	// Activity summarizes historical request health, not connection readiness.
	Activity  string
	Health    observe.HealthSnapshot
	LastError string
}

// ErrorSummary is the bounded diagnostic description of a terminal cause.
type ErrorSummary = sub.ErrorSummary

// StallStatus describes the stage where a stream stopped making progress.
type StallStatus = sub.StallStatus

// SubscriptionStatus describes one native stream and its optional adapter.
type SubscriptionStatus = sub.SubscriptionStatus

// Status reads cached health and stream progress. It never dials, probes,
// reconnects, or reads any payload from a subscription.
func (c *Client) Status() StatusReport {
	if c == nil {
		return StatusReport{At: time.Now(), Closed: true}
	}
	report := StatusReport{At: time.Now(), Mode: c.Mode(), Closed: c.isClosed()}
	if c.runtime != nil {
		report.Memory = c.runtime.MemoryStatus()
		for _, source := range c.Sources() {
			health := source.Health
			lastError := statusError(health.LastError).Message
			health.LastError = nil
			state := "idle"
			if health.Successes != 0 || health.Failures != 0 {
				state = "observed"
				if health.LastFailure.After(health.LastSuccess) {
					state = "degraded"
				}
			}
			report.Sources = append(report.Sources, SourceStatus{Source: source.Source, Activity: state, Health: health, LastError: lastError})
		}
	}
	if c.subscriptionStatus != nil {
		report.Subscriptions = c.subscriptionStatus.Snapshot(report.At)
	}
	return report
}

func statusError(err error) (out ErrorSummary) {
	if err == nil {
		return out
	}
	out.Code = "error"
	defer func() {
		if recover() != nil {
			out.Message = "error text unavailable"
		}
	}()
	switch {
	case errors.Is(err, ErrReorgDetected):
		out.Code = "reorg"
	case errors.Is(err, sub.ErrMemoryBudget), errors.Is(err, rpc.ErrMemoryBudget):
		out.Code = "memory_budget"
	case errors.Is(err, ErrPoolClosed):
		out.Code = "pool_closed"
	case errors.Is(err, context.Canceled):
		out.Code = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		out.Code = "deadline"
	case errors.Is(err, sub.ErrRecoveryExhausted):
		out.Code = "recovery_exhausted"
	}
	message := err.Error()
	if len(message) > statusTextLimit {
		message = message[:statusTextLimit]
	}
	out.Message = strings.Clone(message)
	return out
}
