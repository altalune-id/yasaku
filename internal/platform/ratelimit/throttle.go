package ratelimit

import (
	"context"
	"log/slog"
)

// Throttle spends rate-limit budget and logs every refusal; a nil Throttle spends nothing.
type Throttle struct {
	lim Limiter
	log *slog.Logger
}

// NewThrottle wraps lim, logging refusals to log.
func NewThrottle(lim Limiter, log *slog.Logger) *Throttle {
	if log == nil {
		log = slog.Default()
	}
	return &Throttle{lim: lim, log: log}
}

// Spend counts one call of r for subject and returns *LimitedError once the budget is gone.
func (t *Throttle) Spend(ctx context.Context, r Rule, subject string) error {
	if t == nil {
		return nil
	}
	res, err := t.lim.Allow(ctx, Key(r, subject), r)
	if err != nil {
		return err
	}
	if res.Allowed {
		return nil
	}
	t.log.WarnContext(ctx, "ratelimit: refused", "rule", r.Name, "subject", subject, "retry_after", res.RetryAfter.String())
	return &LimitedError{Rule: r.Name, RetryAfter: res.RetryAfter}
}

// Check returns *LimitedError when subject's budget under r is gone, without counting a call.
func (t *Throttle) Check(ctx context.Context, r Rule, subject string) error {
	if t == nil {
		return nil
	}
	res, err := t.lim.Peek(ctx, Key(r, subject), r)
	if err != nil {
		return err
	}
	if res.Allowed {
		return nil
	}
	t.log.WarnContext(ctx, "ratelimit: refused", "rule", r.Name, "subject", subject, "retry_after", res.RetryAfter.String())
	return &LimitedError{Rule: r.Name, RetryAfter: res.RetryAfter}
}
