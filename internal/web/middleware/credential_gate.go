package middleware

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"

	"altalune.id/yasaku/internal/platform/authn"
	"altalune.id/yasaku/internal/platform/ratelimit"
	"altalune.id/yasaku/internal/web"
)

// Spender is the store a CredentialGate charges: one call per request, given back unless authentication failed.
type Spender interface {
	Allow(ctx context.Context, key string, r ratelimit.Rule) (ratelimit.Result, error)
	Refund(ctx context.Context, key string, r ratelimit.Rule) error
}

// CredentialGate refuses a client IP whose failed credentials ran out, before it reaches authentication. SECURITY: every request carrying a credential holds one token while in flight and gets it back unless authentication noted a failure through ratelimit.NoteFailedCredential or the caller hung up, so parallel guesses cannot overshoot and a valid caller spends nothing.
type CredentialGate struct {
	Limiter        Spender
	Rule           ratelimit.Rule
	ClientIPHeader string
	Hops           int
	Code           string
	// Body, when set, is the JSON a refusal writes instead of {code, message}.
	Body func(le *ratelimit.LimitedError) any
	// Refuse, when set, writes the whole refusal instead, such as an error in the caller's RPC protocol.
	Refuse func(w http.ResponseWriter, r *http.Request, le *ratelimit.LimitedError)
	Log    *slog.Logger
}

// Wrap guards next.
func (g CredentialGate) Wrap(next http.Handler) http.Handler {
	log := g.Log
	if log == nil {
		log = slog.Default()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authn.CredentialFromHeader(r.Header) == "" {
			next.ServeHTTP(w, r)
			return
		}
		ip := web.ClientIP(r, g.ClientIPHeader, g.Hops)
		key := ratelimit.Key(g.Rule, ratelimit.IPSubject(ip))
		res, err := g.Limiter.Allow(r.Context(), key, g.Rule)
		if err != nil {
			log.ErrorContext(r.Context(), "ratelimit: charge credential", "rule", g.Rule.Name, "err", err)
			next.ServeHTTP(w, r)
			return
		}
		if !res.Allowed {
			log.WarnContext(r.Context(), "ratelimit: refused", "rule", g.Rule.Name, "subject", ratelimit.IPSubject(ip), "retry_after", res.RetryAfter.String())
			le := &ratelimit.LimitedError{Rule: g.Rule.Name, RetryAfter: res.RetryAfter}
			if g.Refuse != nil {
				g.Refuse(w, r, le)
				return
			}
			g.refuse(w, le)
			return
		}
		ctx, failed := ratelimit.WithFailureNote(r.Context())
		next.ServeHTTP(w, r.WithContext(ctx))
		if failed() || r.Context().Err() != nil {
			return
		}
		if err := g.Limiter.Refund(r.Context(), key, g.Rule); err != nil {
			log.ErrorContext(r.Context(), "ratelimit: refund credential", "rule", g.Rule.Name, "err", err)
		}
	})
}

func (g CredentialGate) refuse(w http.ResponseWriter, le *ratelimit.LimitedError) {
	w.Header().Set("Retry-After", strconv.Itoa(le.RetryAfterSeconds()))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusTooManyRequests)
	if g.Body != nil {
		_ = json.NewEncoder(w).Encode(g.Body(le))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"code": g.Code, "message": le.ToAppError().Message()})
}
