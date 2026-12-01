package boot_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"altalune.id/yasaku/internal/boot"
	"altalune.id/yasaku/internal/onboard"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/session"
	"altalune.id/yasaku/internal/user"
)

func newNotFoundServer(t *testing.T, edit func(*config.Config)) *boot.Server {
	t.Helper()
	cfg := newSmokeCfg(t)
	cfg.HTTP.CSP.Enabled = true
	if edit != nil {
		edit(cfg)
	}
	seed, err := boot.BootServer(context.Background(), cfg)
	require.NoError(t, err)
	u, err := seed.Users.Create(context.Background(), user.CreateRequest{Email: "nf-seed@example.com", Name: "Seed", Source: user.SourceOIDC})
	require.NoError(t, err)
	_, err = seed.Onboards.Complete(context.Background(), u.ID, onboard.MethodCLIInit)
	require.NoError(t, err)
	require.NoError(t, seed.Close())

	srv, err := boot.BootServer(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func notFoundGet(srv *boot.Server, method, path string, prep func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if prep != nil {
		prep(req)
	}
	rec := httptest.NewRecorder()
	srv.Web.ServeHTTP(rec, req)
	return rec
}

func TestNotFoundPage_SignedOut(t *testing.T) {
	srv := newNotFoundServer(t, nil)

	rec := notFoundGet(srv, http.MethodGet, "/no-such-page", nil)
	body := rec.Body.String()
	require.Equal(t, http.StatusNotFound, rec.Code, body)
	assert.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))
	assert.Equal(t, "noindex", rec.Header().Get("X-Robots-Tag"))
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	assert.NotEmpty(t, rec.Header().Get("Content-Security-Policy"), "the page renders inside the Console chain")
	assert.Contains(t, body, "<html")
	assert.Contains(t, body, "Page not found")
	assert.Contains(t, body, "The link may be out of date, or the address may have a typo.")
	assert.Contains(t, body, `href="/login"`)
	assert.Contains(t, body, ">Sign in<")
	assert.NotContains(t, body, "Go to your projects")
	assert.NotContains(t, body, "About Yasaku", "no About link while brand.marketingURL is empty")
	assert.NotContains(t, body, "Return home", "the not-found variant swaps Return home for the state action")
}

func TestNotFoundPage_SignedIn(t *testing.T) {
	srv := newNotFoundServer(t, nil)
	u, err := srv.Users.Create(context.Background(), user.CreateRequest{Email: "nf-user@example.com", Name: "NF", Source: user.SourceOIDC})
	require.NoError(t, err)
	cookie := probeCookie(t, srv, session.Principal{UserID: u.ID, Email: u.Email})

	rec := notFoundGet(srv, http.MethodGet, "/no-such-page", func(r *http.Request) { r.AddCookie(cookie) })
	body := rec.Body.String()
	require.Equal(t, http.StatusNotFound, rec.Code, body)
	assert.Contains(t, body, "Go to your projects")
	assert.NotContains(t, body, ">Sign in<")
}

func TestNotFoundPage_MarketingLink(t *testing.T) {
	srv := newNotFoundServer(t, func(c *config.Config) { c.Brand.MarketingURL = "https://example.com/app/" })

	body := notFoundGet(srv, http.MethodGet, "/no-such-page", nil).Body.String()
	assert.Contains(t, body, `href="https://example.com/app/"`)
	assert.Contains(t, body, "About Yasaku")
}

func TestNotFoundPage_HeadHTMXAndRTL(t *testing.T) {
	srv := newNotFoundServer(t, nil)

	rec := notFoundGet(srv, http.MethodHead, "/no-such-page", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))

	rec = notFoundGet(srv, http.MethodGet, "/no-such-page", func(r *http.Request) { r.Header.Set("HX-Request", "true") })
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), `role="alert"`)
	assert.NotContains(t, rec.Body.String(), "<html", "htmx gets the fragment, not the full layout")

	rec = notFoundGet(srv, http.MethodGet, "/no-such-page?lang=ar-SA", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), `dir="rtl"`)

	rec = notFoundGet(srv, http.MethodPost, "/no-such-page", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.NotContains(t, rec.Body.String(), "<html", "only GET and HEAD get the branded page")
}

func TestDataPlanePathAnswersJSONNotFound(t *testing.T) {
	srv := newNotFoundServer(t, nil)

	for _, path := range []string{"/api/v1/x", "/api/v1/"} {
		rec := notFoundGet(srv, http.MethodGet, path, nil)
		assert.Equal(t, http.StatusNotFound, rec.Code, path)
		assert.Equal(t, "application/json; charset=utf-8", rec.Header().Get("Content-Type"), path)
		assert.Contains(t, rec.Body.String(), `"code":"not_found"`, path)
		assert.Empty(t, rec.Header().Get("Content-Security-Policy"), "%s must not reach the Console chain", path)
	}
}
