package web

import "net/http"

// NOTE: only GET and HEAD on a path the mux does not claim become the branded page; its 405 with Allow and every handler's answer pass through.
func withNotFound(mux *http.ServeMux, notFound http.Handler) http.Handler {
	if notFound == nil {
		return mux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			mux.ServeHTTP(w, r)
			return
		}
		if _, pattern := mux.Handler(r); pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		probe := &notFoundProbe{ResponseWriter: w}
		mux.ServeHTTP(probe, r)
		if probe.missed {
			notFound.ServeHTTP(w, r)
		}
	})
}

type notFoundProbe struct {
	http.ResponseWriter
	missed, wrote bool
}

func (p *notFoundProbe) WriteHeader(code int) {
	if !p.wrote && code == http.StatusNotFound {
		p.missed, p.wrote = true, true
		return
	}
	p.wrote = true
	p.ResponseWriter.WriteHeader(code)
}

func (p *notFoundProbe) Write(b []byte) (int, error) {
	if !p.wrote {
		p.WriteHeader(http.StatusOK)
	}
	if p.missed {
		return len(b), nil
	}
	return p.ResponseWriter.Write(b)
}
