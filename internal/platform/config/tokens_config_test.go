package config

import (
	"strings"
	"testing"
)

func TestValidate_TokensAudienceDefaultsToTheAPIResource(t *testing.T) {
	for _, basePath := range []string{"", "/console"} {
		c := validMCPConfig()
		c.HTTP.BasePath = basePath
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if want := "https://app.example.com" + basePath + "/api"; c.Tokens.Audience != want {
			t.Fatalf("tokens.audience = %q, want %q", c.Tokens.Audience, want)
		}
		if c.Tokens.Audience == c.MCP.Audience {
			t.Fatal("the API and MCP resources must differ")
		}
	}
}

func TestValidate_ExplicitTokensAudienceIsKept(t *testing.T) {
	c := validMCPConfig()
	c.Tokens.Audience = "https://api.example.com"
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if c.Tokens.Audience != "https://api.example.com" {
		t.Fatalf("tokens.audience = %q", c.Tokens.Audience)
	}
}

func TestValidate_TokensIssuerMustMatchOIDCIssuer(t *testing.T) {
	c := validMCPConfig()
	c.OIDC.Issuer = "https://other.example.com"
	if err := c.Validate(); !IsTokensIssuerMismatchError(err) {
		t.Fatalf("err = %v, want *TokensIssuerMismatchError", err)
	}
	c.OIDC.Issuer = c.Tokens.Issuer
	if err := c.Validate(); err != nil {
		t.Fatalf("matching issuers: %v", err)
	}
}

func TestValidate_RejectsANegativeIntrospectionBudget(t *testing.T) {
	c := validMCPConfig()
	c.Tokens.Introspection.MaxPerMinute = -1
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "MaxPerMinute") {
		t.Fatalf("err = %v, want a refusal naming MaxPerMinute", err)
	}
	c.Tokens.Introspection.MaxPerMinute = 0
	if err := c.Validate(); err != nil {
		t.Fatalf("0 (no local cap): %v", err)
	}
}

// SECURITY: the introspection budget is shared by every token, so a zero (unlimited) default lets forged personal tokens burn the issuer's budget.
func TestIntrospection_DefaultBudgetNonZero(t *testing.T) {
	if got := Defaults().Tokens.Introspection.MaxPerMinute; got != 1200 {
		t.Fatalf("tokens.introspection.maxPerMinute = %d, want 1200", got)
	}
}

func TestHTTP_TrustedProxyHopsDefaultsToZeroAndRejectsNegative(t *testing.T) {
	cfg := Defaults()
	if cfg.HTTP.TrustedProxyHops != 0 {
		t.Fatalf("http.trustedProxyHops = %d, want 0", cfg.HTTP.TrustedProxyHops)
	}
	t.Setenv("YASAKU_HTTP_TRUSTED_PROXY_HOPS", "-1")
	if _, err := Load(""); err == nil {
		t.Fatal("a negative http.trustedProxyHops must be refused")
	}
}

func TestHTTP_ClientIPHeaderFromEnvAndValidated(t *testing.T) {
	if Defaults().HTTP.ClientIPHeader != "" {
		t.Fatal("http.clientIPHeader must default to empty")
	}
	t.Setenv("YASAKU_HTTP_CLIENT_IP_HEADER", "X-Real-Ip")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.HTTP.ClientIPHeader != "X-Real-Ip" {
		t.Fatalf("http.clientIPHeader = %q, want X-Real-Ip", cfg.HTTP.ClientIPHeader)
	}
	for _, bad := range []string{"X Real Ip", "X-Real-Ip:", "X-Real-Ip\n"} {
		t.Setenv("YASAKU_HTTP_CLIENT_IP_HEADER", bad)
		if _, err := Load(""); err == nil {
			t.Fatalf("http.clientIPHeader %q must be refused", bad)
		}
	}
}

func TestRateLimit_EnabledByDefault(t *testing.T) {
	if !Defaults().RateLimit.Enabled {
		t.Fatal("rateLimit.enabled defaults to false")
	}
}
