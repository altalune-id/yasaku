package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func brandedPage() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("branded"))
	})
}

func notFoundMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /gone", http.NotFound)
	mux.HandleFunc("GET /ok", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	return mux
}

func serveMethod(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestWithNotFound(t *testing.T) {
	h := withNotFound(notFoundMux(), brandedPage())

	rec := serveMethod(h, http.MethodGet, "/nope")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "branded", rec.Body.String(), "an unclaimed GET gets the NotFound page")
	assert.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))

	rec = serveMethod(h, http.MethodHead, "/nope")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"), "an unclaimed HEAD gets the NotFound page")

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		rec = serveMethod(h, method, "/nope")
		assert.Equal(t, http.StatusNotFound, rec.Code, method)
		assert.Equal(t, "404 page not found\n", rec.Body.String(), "%s on an unclaimed path keeps the mux's plain 404", method)
	}

	rec = serveMethod(h, http.MethodGet, "/logout")
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, "a wrong method keeps its 405")
	assert.Equal(t, "POST", rec.Header().Get("Allow"))
	assert.NotContains(t, rec.Body.String(), "branded")

	rec = serveMethod(h, http.MethodGet, "/gone")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "404 page not found\n", rec.Body.String(), "a matched route's own 404 passes through unbranded")

	rec = serveMethod(h, http.MethodGet, "/ok")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ok", rec.Body.String(), "a matched route's answer is untouched")

	mux := notFoundMux()
	assert.Same(t, mux, withNotFound(mux, nil), "no NotFound page leaves the mux as it is")
}

func TestNotFoundProbe(t *testing.T) {
	rec := httptest.NewRecorder()
	p := &notFoundProbe{ResponseWriter: rec}
	_, _ = p.Write([]byte("hi"))
	p.WriteHeader(http.StatusNotFound)
	assert.False(t, p.missed, "a 404 after the body started is not the mux's own")
	assert.Equal(t, "hi", rec.Body.String())

	rec = httptest.NewRecorder()
	p = &notFoundProbe{ResponseWriter: rec}
	p.WriteHeader(http.StatusNotFound)
	n, err := p.Write([]byte("404 page not found"))
	assert.NoError(t, err)
	assert.Equal(t, 18, n)
	assert.True(t, p.missed)
	assert.Empty(t, rec.Body.String(), "the mux's own 404 body is dropped for the branded page")
}
