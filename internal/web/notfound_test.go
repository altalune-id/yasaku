package web_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"altalune.id/yasaku/internal/web"
)

func branded() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("branded"))
	})
}

type routes struct{}

func (routes) Register(mux web.Mux) {
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /orgs/{slug}", http.NotFound)
}

func call(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestNotFound_ConsoleGetsBrandedPage(t *testing.T) {
	for _, base := range []string{"", "/app"} {
		t.Run("base="+base, func(t *testing.T) {
			var hit []string
			h := web.NewServer(web.ServerOpts{
				BasePath:    base,
				AppHandlers: []web.Register{routes{}},
				NotFound:    branded(),
				Chains:      web.SurfaceChains{Console: []web.Middleware{marker("console", &hit)}},
			})

			rec := call(h, http.MethodGet, base+"/nope")
			assert.Equal(t, http.StatusNotFound, rec.Code)
			assert.Equal(t, "branded", rec.Body.String())
			assert.Equal(t, []string{"console"}, hit, "the branded page renders inside the Console chain")

			rec = call(h, http.MethodHead, base+"/nope")
			assert.Equal(t, http.StatusNotFound, rec.Code)
			assert.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))

			rec = call(h, http.MethodPost, base+"/nope")
			assert.Equal(t, http.StatusNotFound, rec.Code)
			assert.NotContains(t, rec.Body.String(), "branded", "only GET and HEAD get the branded page")

			rec = call(h, http.MethodGet, base+"/logout")
			assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
			assert.Equal(t, "POST", rec.Header().Get("Allow"))
			assert.NotContains(t, rec.Body.String(), "branded")

			rec = call(h, http.MethodGet, base+"/orgs/acme")
			assert.Equal(t, "404 page not found\n", rec.Body.String(), "a matched route's own 404 passes through")

			rec = call(h, http.MethodGet, base+"/static/missing.css")
			assert.Equal(t, http.StatusNotFound, rec.Code)
			assert.NotContains(t, rec.Body.String(), "branded", "the static handler's own 404 passes through")
		})
	}
}

func TestNotFound_OutsideBasePathGetsBrandedPage(t *testing.T) {
	h := web.NewServer(web.ServerOpts{BasePath: "/app", AppHandlers: []web.Register{routes{}}, NotFound: branded()})

	assert.Equal(t, "branded", call(h, http.MethodGet, "/elsewhere").Body.String())
	assert.Equal(t, "text/html; charset=utf-8", call(h, http.MethodHead, "/elsewhere").Header().Get("Content-Type"))
	assert.NotContains(t, call(h, http.MethodPost, "/elsewhere").Body.String(), "branded")

	rec := call(h, http.MethodGet, "/app")
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/app/", rec.Header().Get("Location"))
}

func TestNotFound_MachinePathsStayPlain(t *testing.T) {
	for _, base := range []string{"", "/app"} {
		t.Run("base="+base, func(t *testing.T) {
			var hit []string
			h := web.NewServer(web.ServerOpts{
				BasePath:      base,
				AppHandlers:   []web.Register{routes{}},
				NotFound:      branded(),
				APIHandler:    http.NotFoundHandler(),
				DataHandler:   http.NotFoundHandler(),
				IngestHandler: http.NotFoundHandler(),
				MCPHandler:    http.NotFoundHandler(),
				Chains: web.SurfaceChains{
					Console: []web.Middleware{marker("console", &hit)},
					Probes:  []web.Middleware{marker("probes", &hit)},
				},
			})

			tests := []struct{ method, path string }{
				{http.MethodGet, base + "/api/x"},
				{http.MethodGet, base + "/api/v1/x"},
				{http.MethodGet, base + "/hooks/x"},
				{http.MethodGet, base + "/mcp/x"},
				{http.MethodGet, "/.well-known/oauth-protected-resource/x"},
				{http.MethodGet, "/.well-known/x"},
				{http.MethodDelete, "/healthz"},
				{http.MethodPost, "/readyz"},
				{http.MethodPut, "/robots.txt"},
			}
			for _, tt := range tests {
				hit = nil
				rec := call(h, tt.method, tt.path)
				assert.NotContains(t, rec.Header().Get("Content-Type"), "text/html", "%s %s", tt.method, tt.path)
				assert.NotContains(t, rec.Body.String(), "branded", "%s %s", tt.method, tt.path)
				assert.False(t, slices.Contains(hit, "console"), "%s %s ran the console chain: %v", tt.method, tt.path, hit)
			}
		})
	}
}

func TestProbeRoutesAnswer405ForOtherMethods(t *testing.T) {
	var hit []string
	h := web.NewServer(web.ServerOpts{Chains: web.SurfaceChains{Probes: []web.Middleware{marker("probes", &hit)}}})

	for _, path := range []string{"/healthz", "/readyz", "/robots.txt"} {
		for _, method := range []string{http.MethodPost, http.MethodDelete} {
			hit = nil
			rec := call(h, method, path)
			require.Equal(t, http.StatusMethodNotAllowed, rec.Code, "%s %s", method, path)
			assert.Equal(t, "GET, HEAD", rec.Header().Get("Allow"), "%s %s", method, path)
			assert.Equal(t, []string{"probes"}, hit, "%s %s runs the Probes chain", method, path)
		}
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			assert.Equal(t, http.StatusOK, call(h, method, path).Code, "%s %s", method, path)
		}
	}

	hit = nil
	rec := call(h, http.MethodGet, "/.well-known/nope")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.True(t, strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain"))
	assert.Equal(t, []string{"probes"}, hit, "/.well-known/ runs the Probes chain")
}
