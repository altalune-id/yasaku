package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"altalune.id/yasaku/internal/platform/ratelimit"
	"altalune.id/yasaku/internal/platform/ratelimit/memory"
	"altalune.id/yasaku/internal/web/middleware"
)

func gated(t *testing.T, status *int, calls *int) http.Handler {
	t.Helper()
	gate := middleware.CredentialGate{
		Limiter: memory.New(0),
		Rule:    ratelimit.Rule{Name: "auth-fail-ip", Rate: 2, Per: time.Minute, Burst: 2},
		Code:    "resource_exhausted",
	}
	return gate.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		if *status == http.StatusUnauthorized {
			ratelimit.NoteFailedCredential(r.Context())
		}
		w.WriteHeader(*status)
	}))
}

func call(h http.Handler, ip, auth string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/x", strings.NewReader("{}"))
	req.RemoteAddr = ip + ":1234"
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// SECURITY: forged credentials stop at the gate once an IP has failed too often, so they never reach the issuer's introspection.
func TestCredentialGate_RefusesAnIPAfterRepeatedFailures(t *testing.T) {
	status, calls := http.StatusUnauthorized, 0
	h := gated(t, &status, &calls)
	for range 2 {
		require.Equal(t, http.StatusUnauthorized, call(h, "192.0.2.1", "Bearer forged").Code)
	}
	rec := call(h, "192.0.2.1", "Bearer forged")
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))
	assert.Contains(t, rec.Body.String(), `"code":"resource_exhausted"`)
	assert.Equal(t, 2, calls, "the refused request never reached authentication")

	assert.Equal(t, http.StatusUnauthorized, call(h, "192.0.2.2", "Bearer forged").Code, "another IP has its own budget")
}

func TestCredentialGate_SuccessesSpendNothing(t *testing.T) {
	status, calls := http.StatusOK, 0
	h := gated(t, &status, &calls)
	for range 10 {
		require.Equal(t, http.StatusOK, call(h, "192.0.2.3", "Bearer good").Code)
	}
}

func TestCredentialGate_NoCredentialPassesThrough(t *testing.T) {
	status, calls := http.StatusUnauthorized, 0
	h := gated(t, &status, &calls)
	for range 5 {
		require.Equal(t, http.StatusUnauthorized, call(h, "192.0.2.4", "").Code)
	}
}

// SECURITY: a configured client-IP header keys the bucket ahead of X-Forwarded-For.
func TestCredentialGate_ClientIPHeaderKeysBucket(t *testing.T) {
	h := middleware.CredentialGate{
		Limiter:        memory.New(0),
		Rule:           ratelimit.Rule{Name: "auth-fail-ip", Rate: 1, Per: time.Minute, Burst: 1},
		ClientIPHeader: "X-Real-Ip",
		Hops:           1,
		Code:           "rate_limited",
	}.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ratelimit.NoteFailedCredential(r.Context())
		w.WriteHeader(http.StatusUnauthorized)
	}))
	byRealIP := func(ip string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
		req.RemoteAddr = "10.0.0.1:443"
		req.Header.Set("Authorization", "Bearer forged")
		req.Header.Set("X-Forwarded-For", "203.0.113.1")
		req.Header.Set("X-Real-Ip", ip)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusUnauthorized, byRealIP("198.51.100.1"))
	require.Equal(t, http.StatusTooManyRequests, byRealIP("198.51.100.1"))
	require.Equal(t, http.StatusUnauthorized, byRealIP("198.51.100.2"), "another client behind the same proxy keeps its budget")
}

// SECURITY: behind one trusted proxy the forwarded client IP keys the bucket, so tenants behind the proxy do not share one.
func TestRateLimit_DistinctClientIPsSeparateBuckets(t *testing.T) {
	calls := 0
	h := middleware.CredentialGate{
		Limiter: memory.New(0),
		Rule:    ratelimit.Rule{Name: "auth-fail-ip", Rate: 1, Per: time.Minute, Burst: 1},
		Hops:    1,
		Code:    "rate_limited",
	}.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		ratelimit.NoteFailedCredential(r.Context())
		w.WriteHeader(http.StatusUnauthorized)
	}))
	forwarded := func(xff string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
		req.RemoteAddr = "10.0.0.1:443"
		req.Header.Set("Authorization", "Bearer forged")
		req.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusUnauthorized, forwarded("203.0.113.1"))
	assert.Equal(t, http.StatusTooManyRequests, forwarded("203.0.113.1"), "the same client is refused")
	assert.Equal(t, http.StatusUnauthorized, forwarded("203.0.113.2"), "another client behind the same proxy has its own bucket")
	assert.Equal(t, 2, calls)
}

// SECURITY: a surface that masks a bad credential as another status notes the failure, and the gate counts it.
func TestCredentialGate_CountsANotedFailure(t *testing.T) {
	calls := 0
	h := middleware.CredentialGate{
		Limiter: memory.New(0),
		Rule:    ratelimit.Rule{Name: "auth-fail-ip", Rate: 1, Per: time.Minute, Burst: 1},
		Body: func(le *ratelimit.LimitedError) any {
			return map[string]any{"error": map[string]string{"code": le.ToAppError().Code()}}
		},
	}.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		ratelimit.NoteFailedCredential(r.Context())
		w.WriteHeader(http.StatusNotFound)
	}))
	require.Equal(t, http.StatusNotFound, call(h, "192.0.2.9", "Bearer osk_forged").Code)
	rec := call(h, "192.0.2.9", "Bearer osk_forged")
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Contains(t, rec.Body.String(), `{"error":{"code":"RTL001"}}`)
	assert.Equal(t, 1, calls)
}

func TestCredentialGate_UnnotedNotFoundSpendsNothing(t *testing.T) {
	status, calls := http.StatusNotFound, 0
	h := gated(t, &status, &calls)
	for range 5 {
		require.Equal(t, http.StatusNotFound, call(h, "192.0.2.10", "osk_valid").Code)
	}
}

// SECURITY: a key sent in X-API-Key is a credential too, so guessing through that header is counted.
func TestCredentialGate_CountsXAPIKeyFailures(t *testing.T) {
	status, calls := http.StatusUnauthorized, 0
	h := gated(t, &status, &calls)
	send := func() int {
		req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
		req.RemoteAddr = "192.0.2.11:1234"
		req.Header.Set("X-API-Key", "osk_forged")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for range 2 {
		require.Equal(t, http.StatusUnauthorized, send())
	}
	assert.Equal(t, http.StatusTooManyRequests, send())
}

// SECURITY: a 401 is not the signal; gRPC and gRPC-Web answer a bad credential with 200, so only authn's note counts.
func TestCredentialGate_StatusAloneSpendsNothing(t *testing.T) {
	gate := middleware.CredentialGate{
		Limiter: memory.New(0),
		Rule:    ratelimit.Rule{Name: "auth-fail-ip", Rate: 1, Per: time.Minute, Burst: 1},
	}
	h := gate.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	for range 5 {
		require.Equal(t, http.StatusUnauthorized, call(h, "192.0.2.12", "Bearer x").Code)
	}
}

// SECURITY: each request holds a token while in flight, so parallel guesses cannot overshoot the budget before any failure is counted.
func TestCredentialGate_InFlightRequestsHoldTheirToken(t *testing.T) {
	var h http.Handler
	var nested []int
	depth := 0
	h = middleware.CredentialGate{
		Limiter: memory.New(0),
		Rule:    ratelimit.Rule{Name: "auth-fail-ip", Rate: 2, Per: time.Minute, Burst: 2},
	}.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		depth++
		if depth < 3 {
			code := call(h, "192.0.2.13", "Bearer x").Code
			nested = append([]int{code}, nested...)
		}
		w.WriteHeader(http.StatusOK)
	}))
	require.Equal(t, http.StatusOK, call(h, "192.0.2.13", "Bearer x").Code)
	assert.Equal(t, []int{http.StatusOK, http.StatusTooManyRequests}, nested, "a third request while two are in flight is refused")
	depth = 3
	for range 5 {
		assert.Equal(t, http.StatusOK, call(h, "192.0.2.13", "Bearer x").Code, "finished successes are refunded")
	}
}

// SECURITY: a caller that hangs up mid-authentication keeps its token, because detached introspection still spends the issuer's shared budget.
func TestCredentialGate_DisconnectedCallerIsNotRefunded(t *testing.T) {
	calls := 0
	ctx, cancel := context.WithCancel(t.Context())
	h := middleware.CredentialGate{
		Limiter: memory.New(0),
		Rule:    ratelimit.Rule{Name: "auth-fail-ip", Rate: 1, Per: time.Minute, Burst: 1},
	}.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		cancel()
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/x", nil).WithContext(ctx)
	req.RemoteAddr = "192.0.2.14:1234"
	req.Header.Set("Authorization", "Bearer x")
	h.ServeHTTP(httptest.NewRecorder(), req)

	assert.Equal(t, http.StatusTooManyRequests, call(h, "192.0.2.14", "Bearer x").Code)
	assert.Equal(t, 1, calls)
}
