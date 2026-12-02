// Package platform aggregates every cross-cutting primitive the app needs.
package platform

import (
	"errors"
	"io"
	"log/slog"
	"slices"

	"github.com/altalune-id/oidcrp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"altalune.id/yasaku/internal/apperror"
	"altalune.id/yasaku/internal/platform/capabilities"
	"altalune.id/yasaku/internal/platform/db"
	"altalune.id/yasaku/internal/platform/outbox"
	"altalune.id/yasaku/internal/platform/queue"
	"altalune.id/yasaku/internal/platform/ratelimit/memory"
	"altalune.id/yasaku/internal/platform/sealer"
	"altalune.id/yasaku/internal/platform/session"
	"altalune.id/yasaku/internal/platform/tenant"
	"altalune.id/yasaku/internal/platform/tokens"
	"altalune.id/yasaku/mailer"
)

// NanoIDFunc mints a URL-safe nanoid of the requested length.
type NanoIDFunc = func(length int) (string, error)

// Kernel is the platform bag consumed by boot.Server and the composition root.
type Kernel struct {
	Pool     db.Pool
	PgConn   *tenant.PgConn
	Log      *slog.Logger
	Reporter *apperror.Reporter
	Sessions session.Store
	Sealer   sealer.Sealer
	Verifier tokens.Verifier
	Mail     mailer.Mailer
	AltAuth  *oidcrp.Client
	// StateSecret is the resolved http.stateSecret every cookie-signing key derives from.
	StateSecret []byte
	Tracer      trace.Tracer
	Meter       metric.Meter
	Notify      []apperror.ReportSink
	Nano        NanoIDFunc
	Caps        capabilities.Capabilities
	Outbox      outbox.Store
	// Queue is always non-nil: Disabled(log) when queue.enabled is false.
	Queue *queue.Client
	// RateLimit is the in-process store every rate limit counts in; it is also the janitor worker that sweeps it.
	RateLimit *memory.Store
	// AuthFailures counts failed credentials per client IP; it fails open when full, so filling it cannot lock everyone out.
	AuthFailures *memory.Store

	closers []io.Closer
}

// AddCloser registers a resource for reverse-order shutdown by Close.
func (k *Kernel) AddCloser(c io.Closer) {
	if k == nil || c == nil {
		return
	}
	k.closers = append(k.closers, c)
}

// Close closes every registered resource in reverse-creation order and returns errors.Join of anything that failed.
func (k *Kernel) Close() error {
	if k == nil {
		return nil
	}
	var errs []error
	for _, c := range slices.Backward(k.closers) {
		if err := c.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
