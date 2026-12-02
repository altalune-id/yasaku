package ratelimit_test

import (
	"bytes"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"altalune.id/yasaku/internal/apperror"
	"altalune.id/yasaku/internal/platform/ratelimit"
	"altalune.id/yasaku/internal/platform/ratelimit/memory"
	"altalune.id/yasaku/internal/platform/ratelimit/ratelimittest"
)

func TestThrottle_RefusesWithRetryAfterAndLogsTheSubject(t *testing.T) {
	clock := ratelimittest.NewClock()
	var logs bytes.Buffer
	th := ratelimit.NewThrottle(memory.New(0, memory.WithClock(clock.Now)), slog.New(slog.NewTextHandler(&logs, nil)))
	rule := ratelimit.Rule{Name: "send", Rate: 1, Per: time.Minute, Burst: 1}

	require.NoError(t, th.Spend(t.Context(), rule, "key:abc"))
	err := th.Spend(t.Context(), rule, "key:abc")
	le, ok := ratelimit.AsLimitedError(err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, 60, le.RetryAfterSeconds())
	ae, ok := apperror.AsAppError(err)
	require.True(t, ok)
	assert.Equal(t, apperror.CodeRateLimited, ae.Code())
	assert.Contains(t, logs.String(), "subject=key:abc")
	assert.Contains(t, logs.String(), "rule=send")

	require.NoError(t, th.Spend(t.Context(), rule, "key:other"), "another subject has its own budget")
}

func TestThrottle_NilSpendsNothing(t *testing.T) {
	var th *ratelimit.Throttle
	require.NoError(t, th.Spend(t.Context(), ratelimit.Rule{Name: "x", Rate: 1, Per: time.Minute, Burst: 1}, "s"))
}

func TestThrottle_CheckSpendsNothing(t *testing.T) {
	th := ratelimit.NewThrottle(memory.New(0), nil)
	r := ratelimit.Rule{Name: "x", Rate: 1, Per: time.Minute, Burst: 1}
	for range 3 {
		require.NoError(t, th.Check(t.Context(), r, "s"))
	}
	require.NoError(t, th.Spend(t.Context(), r, "s"))
	assert.True(t, ratelimit.IsLimitedError(th.Check(t.Context(), r, "s")))
	var nilThrottle *ratelimit.Throttle
	assert.NoError(t, nilThrottle.Check(t.Context(), r, "s"))
}
