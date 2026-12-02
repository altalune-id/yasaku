package boot

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"altalune.id/yasaku/internal/apperror"
	"altalune.id/yasaku/internal/i18n"
	"altalune.id/yasaku/internal/platform"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/ratelimit/memory"
	"altalune.id/yasaku/internal/web"
)

// SECURITY: a valid request the deadline cuts gets its gate token back, so slow valid calls never lock their IP out.
func TestSurfaceChains_DeadlineDoesNotSpendFailedCredentialBudget(t *testing.T) {
	frozen := time.Now()
	cfg := &config.Config{}
	cfg.RateLimit.Enabled = true
	log := slog.New(slog.DiscardHandler)
	kernel := &platform.Kernel{Log: log, AuthFailures: memory.New(0, memory.WithFailOpen(), memory.WithClock(func() time.Time { return frozen }))}
	chains := surfaceChains(cfg, kernel, log, apperror.NewReporter(log, false), nil, i18n.NewEmbeddedBundle(i18n.EnUS), "", new(atomic.Bool))

	slow := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		w.WriteHeader(http.StatusGatewayTimeout)
	})
	for name, chain := range map[string][]web.Middleware{"control": chains.Control, "data": chains.Data, "mcp": chains.MCP} {
		h := http.Handler(slow)
		for _, mw := range slices.Backward(chain) {
			h = mw(h)
		}
		for i := range authFailRule().Burst + 1 {
			req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", nil)
			req.Header.Set("Authorization", "Bearer valid-but-slow")
			req.RemoteAddr = "198.51.100.7:1234"
			rec := httptest.NewRecorder()
			synctest.Test(t, func(*testing.T) { h.ServeHTTP(rec, req) })
			require.NotEqual(t, http.StatusTooManyRequests, rec.Code, "%s request %d", name, i+1)
		}
	}
}
