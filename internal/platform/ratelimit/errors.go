package ratelimit

import (
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"

	apperrorv1 "altalune.id/yasaku/gen/go/apperror/v1"
	"altalune.id/yasaku/internal/apperror"
)

// InvalidRuleError reports a Rule a store cannot count.
type InvalidRuleError struct {
	Rule   string
	Reason string
}

func (e *InvalidRuleError) Error() string {
	return fmt.Sprintf("ratelimit: rule %q: %s", e.Rule, e.Reason)
}

// IsInvalidRuleError reports whether err's tree contains an *InvalidRuleError.
func IsInvalidRuleError(err error) bool {
	_, ok := errors.AsType[*InvalidRuleError](err)
	return ok
}

// LimitedError refuses a call over a rate limit; RetryAfter says when the next call may go.
type LimitedError struct {
	Rule       string
	RetryAfter time.Duration
}

func (e *LimitedError) Error() string {
	return fmt.Sprintf("ratelimit: %s: retry after %s", e.Rule, e.RetryAfter)
}

// RetryAfterSeconds is RetryAfter rounded up to whole seconds, at least 1, for a Retry-After header.
func (e *LimitedError) RetryAfterSeconds() int {
	return max(1, Result{RetryAfter: e.RetryAfter}.RetryAfterSeconds())
}

// ToAppError maps the refusal to RTL001 with ResourceExhausted.
func (e *LimitedError) ToAppError() *apperror.AppError {
	return apperror.New(apperror.CodeRateLimited,
		fmt.Sprintf("Too many requests. Try again in %d seconds.", e.RetryAfterSeconds()),
		codes.ResourceExhausted,
		&apperrorv1.ErrorDetail{Code: apperror.CodeRateLimited},
	).WithCause(e)
}

// AsLimitedError returns the *LimitedError in err's tree, if any.
func AsLimitedError(err error) (*LimitedError, bool) {
	return errors.AsType[*LimitedError](err)
}

// IsLimitedError reports whether err's tree contains a *LimitedError.
func IsLimitedError(err error) bool {
	_, ok := AsLimitedError(err)
	return ok
}
