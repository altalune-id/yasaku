package boot_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	apperrorv1 "altalune.id/yasaku/gen/go/apperror/v1"
	"altalune.id/yasaku/internal/apperror"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/ratelimit/memory"
	"altalune.id/yasaku/internal/platform/tokens"
)

const (
	forgedJWT              = "aaa.bbb.ccc"
	failedCredentialBudget = 30
	consoleBurst           = 30
)

func requireLimited(t *testing.T, rec *httptest.ResponseRecorder, code string) {
	t.Helper()
	require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))
	assert.Contains(t, rec.Body.String(), code)
}

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func forgedPersonalToken(i int) string {
	body := fmt.Sprintf("%043d", i)
	n := crc32.ChecksumIEEE([]byte(body))
	sum := make([]byte, 6)
	for j := 5; j >= 0; j-- {
		sum[j] = base62[n%62]
		n /= 62
	}
	return tokens.PersonalTokenPrefix + body + string(sum)
}

func connectDetailCode(t *testing.T, body []byte) string {
	t.Helper()
	var env struct {
		Details []struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"details"`
	}
	require.NoError(t, json.Unmarshal(body, &env), string(body))
	for _, d := range env.Details {
		if d.Type != "apperror.v1.ErrorDetail" {
			continue
		}
		raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(d.Value, "="))
		require.NoError(t, err)
		var det apperrorv1.ErrorDetail
		require.NoError(t, proto.Unmarshal(raw, &det))
		return det.GetCode()
	}
	return ""
}

// SECURITY: forged personal tokens from one IP stop at the gate once its budget runs out, so they never reach the issuer's introspection.
func TestControlPlane_ForgedPersonalTokensStopBeforeIntrospection(t *testing.T) {
	f := newMCPFixture(t, mcpOpts{})
	before := f.issuer.idp.Introspections()
	for i := range failedCredentialBudget {
		rec := f.connectRPC(t, forgedPersonalToken(i), walletListProcedure, map[string]any{})
		require.Equal(t, http.StatusUnauthorized, rec.Code, "attempt %d: %s", i+1, rec.Body.String())
	}
	spent := f.issuer.idp.Introspections()
	require.Greater(t, spent, before, "a forged personal token is introspected while the IP has budget")

	for i := range 10 {
		rec := f.connectRPC(t, forgedPersonalToken(failedCredentialBudget+i), walletListProcedure, map[string]any{})
		requireLimited(t, rec, `"code":"resource_exhausted"`)
		assert.Equal(t, apperror.CodeRateLimited, connectDetailCode(t, rec.Body.Bytes()))
	}
	assert.Equal(t, spent, f.issuer.idp.Introspections(), "a throttled token reached introspection")
}

func TestMCP_BadTokensFromOneIPThrottled(t *testing.T) {
	f := newMCPFixture(t, mcpOpts{enabled: true})
	for i := range failedCredentialBudget {
		rec := f.call(t, forgedJWT, listToolsBody())
		require.Equal(t, http.StatusUnauthorized, rec.Code, "attempt %d: %s", i+1, rec.Body.String())
	}
	requireLimited(t, f.call(t, forgedJWT, listToolsBody()), apperror.CodeRateLimited)
}

// A valid credential gets its gate token back, so a busy agent never eats its IP's failed-credential budget.
func TestControlPlane_ValidKeySpendsNoFailedCredentialBudget(t *testing.T) {
	f := newMCPFixture(t, mcpOpts{})
	for i := range 10 {
		rec := f.connectRPC(t, f.readKey, walletListProcedure, map[string]any{})
		require.Equal(t, http.StatusOK, rec.Code, "call %d: %s", i+1, rec.Body.String())
	}
	for i := range failedCredentialBudget {
		rec := f.connectRPC(t, forgedJWT, walletListProcedure, map[string]any{})
		require.Equal(t, http.StatusUnauthorized, rec.Code, "attempt %d: %s", i+1, rec.Body.String())
	}
	requireLimited(t, f.connectRPC(t, forgedJWT, walletListProcedure, map[string]any{}), `"code":"resource_exhausted"`)
}

func TestMCP_KeyOverRateGets429(t *testing.T) {
	f := newMCPFixture(t, mcpOpts{enabled: true})
	var last *httptest.ResponseRecorder
	for range 40 {
		if last = f.call(t, f.readKey, listToolsBody()); last.Code == http.StatusTooManyRequests {
			break
		}
	}
	requireLimited(t, last, apperror.CodeRateLimited)
}

func consoleGet(f *mcpFixture, path, xff string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	rec := httptest.NewRecorder()
	f.srv.Web.ServeHTTP(rec, req)
	return rec
}

// SECURITY: anonymous sign-in pages are limited per IP before any session or store work.
func TestConsole_AnonymousLoginFloodGets429(t *testing.T) {
	f := newMCPFixture(t, mcpOpts{})
	for i := range consoleBurst {
		rec := consoleGet(f, "/login", "")
		require.NotEqual(t, http.StatusTooManyRequests, rec.Code, "request %d", i+1)
	}
	rec := consoleGet(f, "/login", "")
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))
	assert.Equal(t, http.StatusTooManyRequests, consoleGet(f, "/oauth/callback", "").Code, "the anonymous routes share one budget")
}

// SECURITY: with one trusted hop, the proxy's entry keys the limit; a spoofed left-most X-Forwarded-For value buys no fresh budget.
func TestConsole_SpoofedForwardedForDoesNotBypass(t *testing.T) {
	f := newMCPFixture(t, mcpOpts{tune: func(c *config.Config) { c.HTTP.TrustedProxyHops = 1 }})
	for i := range consoleBurst {
		require.NotEqual(t, http.StatusTooManyRequests, consoleGet(f, "/login", fmt.Sprintf("10.9.%d.%d, 203.0.113.9", i/250, i%250)).Code)
	}
	assert.Equal(t, http.StatusTooManyRequests, consoleGet(f, "/login", "198.18.0.1, 203.0.113.9").Code)
	assert.NotEqual(t, http.StatusTooManyRequests, consoleGet(f, "/login", "203.0.113.9, 198.51.100.7").Code, "another client behind the proxy keeps its budget")
}

// SECURITY: http.clientIPHeader reaches the console limiter and the credential gate; X-Forwarded-For no longer keys either.
func TestRateLimit_ClientIPHeaderKeysBuckets(t *testing.T) {
	f := newMCPFixture(t, mcpOpts{enabled: true, tune: func(c *config.Config) {
		c.HTTP.ClientIPHeader = "X-Real-Ip"
		c.HTTP.TrustedProxyHops = 1
	}})
	send := func(method, path, credential, realIP string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", mcpProtocolHeader)
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		req.Header.Set("X-Real-Ip", realIP)
		if credential != "" {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
		rec := httptest.NewRecorder()
		f.srv.Web.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := range consoleBurst {
		require.NotEqual(t, http.StatusTooManyRequests, send(http.MethodGet, "/login", "", "198.51.100.1"), "console %d", i+1)
	}
	assert.Equal(t, http.StatusTooManyRequests, send(http.MethodGet, "/login", "", "198.51.100.1"))
	assert.NotEqual(t, http.StatusTooManyRequests, send(http.MethodGet, "/login", "", "198.51.100.2"), "console: another client keeps its budget")

	for i := range failedCredentialBudget {
		require.Equal(t, http.StatusUnauthorized, send(http.MethodPost, mcpPath, forgedJWT, "198.51.100.3"), "mcp %d", i+1)
	}
	assert.Equal(t, http.StatusTooManyRequests, send(http.MethodPost, mcpPath, forgedJWT, "198.51.100.3"))
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodPost, mcpPath, forgedJWT, "198.51.100.4"), "gate: another client keeps its budget")
}

func TestRateLimit_DisabledRefusesNothing(t *testing.T) {
	f := newMCPFixture(t, mcpOpts{enabled: true, tune: func(c *config.Config) { c.RateLimit.Enabled = false }})
	for i := range 2 * failedCredentialBudget {
		require.Equal(t, http.StatusUnauthorized, f.call(t, forgedJWT, listToolsBody()).Code, "forged call %d", i+1)
		require.NotEqual(t, http.StatusTooManyRequests, f.call(t, f.readKey, listToolsBody()).Code, "key call %d", i+1)
		require.NotEqual(t, http.StatusTooManyRequests, consoleGet(f, "/login", "").Code, "console call %d", i+1)
	}
}

// SECURITY: the failed-credential store is its own and fails open, so flooding it with spoofed IPs cannot refuse every caller.
func TestRateLimit_AuthFailureStoreIsSeparateAndFailsOpen(t *testing.T) {
	f := newMCPFixture(t, mcpOpts{})
	names := map[string]bool{}
	var open, closed int
	for _, w := range f.srv.Supervisor.Workers() {
		s, ok := w.(*memory.Store)
		if !ok {
			continue
		}
		assert.False(t, names[s.Name()], "two stores share the worker name %q", s.Name())
		names[s.Name()] = true
		if s.FailsOpen() {
			open++
			continue
		}
		closed++
	}
	assert.Equal(t, 1, open, "one fail-open store for failed credentials")
	assert.Equal(t, 1, closed, "one fail-closed store for every other budget")
}

// SECURITY: a key over its rate is refused with 429 RTL001, never folded into a 401.
func TestControlPlane_KeyOverRateGets429(t *testing.T) {
	f := newMCPFixture(t, mcpOpts{})
	var last *httptest.ResponseRecorder
	for range 40 {
		if last = f.connectRPC(t, f.readKey, walletListProcedure, map[string]any{}); last.Code == http.StatusTooManyRequests {
			break
		}
	}
	requireLimited(t, last, `"code":"resource_exhausted"`)
	assert.Equal(t, apperror.CodeRateLimited, connectDetailCode(t, last.Body.Bytes()))
}
