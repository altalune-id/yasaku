package middleware_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"altalune.id/yasaku/internal/web/middleware"
)

func TestDeadline_CutsASlowHandler(t *testing.T) {
	var cause error
	slow := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			cause = r.Context().Err()
		case <-time.After(5 * time.Second):
		}
	})
	start := time.Now()
	middleware.Deadline(50*time.Millisecond)(slow).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Less(t, time.Since(start), 2*time.Second, "the handler ran past its deadline")
	require.True(t, errors.Is(cause, context.DeadlineExceeded), "got %v", cause)
}

func TestDeadline_KeepsAnEarlierCallerDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	want, _ := ctx.Deadline()
	var got time.Time
	h := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got, _ = r.Context().Deadline() })
	middleware.Deadline(time.Hour)(h).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx))
	assert.Equal(t, want, got)
}
