package boot_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"altalune.id/yasaku/gen/go/yasaku/v1/yasakuv1mcp"
	"altalune.id/yasaku/internal/platform/authn"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/tokens"
	rootmcp "altalune.id/yasaku/mcp"
)

func newNoIssuerMCPFixture(t *testing.T) *mcpFixture {
	t.Helper()
	return newMCPFixture(t, mcpOpts{enabled: true, tune: func(c *config.Config) {
		c.Mode = config.ModeSelfhosted
		c.Tokens = tokens.Config{}
		c.MCP.Audience = ""
		c.MCP.Introspection = tokens.IntrospectionConfig{}
	}})
}

func TestMCPNoIssuer_KeyCallsTool(t *testing.T) {
	f := newNoIssuerMCPFixture(t)

	rec := f.call(t, f.readKey, callToolBody(yasakuv1mcp.ListWalletsToolName, map[string]any{}))
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	toolResult(t, rec)
}

func TestMCPNoIssuer_ScopeStillChecked(t *testing.T) {
	f := newNoIssuerMCPFixture(t)

	rec := f.call(t, f.noneKey, callToolBody(yasakuv1mcp.ListWalletsToolName, map[string]any{}))
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	require.True(t, scopeDeniedFor(t, rec, authn.ScopeYasakuRead), "body=%s", rec.Body.String())
}

func TestMCPNoIssuer_JWTRefusedSame401(t *testing.T) {
	f := newNoIssuerMCPFixture(t)
	jwt := f.issuer.mint(t, "http://127.0.0.1/mcp", []string{authn.ScopeYasakuRead})

	tests := []struct {
		name, credential, challenge string
	}{
		{"jwt", jwt, `Bearer error="invalid_token"`},
		{"garbage", "not.a.token", `Bearer error="invalid_token"`},
		{"none", "", `Bearer`},
	}
	var bodies []string
	for _, tt := range tests {
		rec := f.call(t, tt.credential, listToolsBody())
		require.Equal(t, http.StatusUnauthorized, rec.Code, "%s: body=%s", tt.name, rec.Body.String())
		require.Equal(t, tt.challenge, rec.Header().Get("WWW-Authenticate"), tt.name)
		bodies = append(bodies, bodyWithoutCorrelationIDs(t, rec.Body.Bytes()))
	}
	require.Equal(t, bodies[0], bodies[1], "a JWT and garbage must get the same 401 body")
	require.Equal(t, bodies[0], bodies[2], "a JWT and no credential must get the same 401 body")
}

func TestMCPNoIssuer_NoMetadataDocument(t *testing.T) {
	f := newNoIssuerMCPFixture(t)

	for _, path := range []string{mcpMetadataPath, "/.well-known/oauth-protected-resource"} {
		rec := f.get(t, path, "", "")
		require.Equal(t, http.StatusNotFound, rec.Code, "%s: body=%s", path, rec.Body.String())
	}
}

func bodyWithoutCorrelationIDs(t *testing.T, body []byte) string {
	t.Helper()
	var payload rootmcp.ErrorPayload
	require.NoError(t, json.Unmarshal(body, &payload), "body=%s", body)
	payload.RequestID = ""
	payload.TraceID = ""
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	return string(raw)
}
