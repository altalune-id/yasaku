package boot

import (
	"net/http"
	"strconv"
	"time"

	"connectrpc.com/connect"

	"altalune.id/yasaku/internal/apperror"
	"altalune.id/yasaku/internal/controlplane/interceptor"
	"altalune.id/yasaku/internal/platform"
	"altalune.id/yasaku/internal/platform/authn"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/ratelimit"
	"altalune.id/yasaku/internal/web"
	webmw "altalune.id/yasaku/internal/web/middleware"
)

const requestDeadline = 10 * time.Second

func principalRule() ratelimit.Rule {
	return ratelimit.Rule{Name: "api-principal", Rate: 60, Per: time.Minute, Burst: 20}
}

func orgRule() ratelimit.Rule {
	return ratelimit.Rule{Name: "api-org", Rate: 300, Per: time.Minute, Burst: 60}
}

func authFailRule() ratelimit.Rule {
	return ratelimit.Rule{Name: "auth-fail-ip", Rate: 30, Per: time.Minute, Burst: 30}
}

func consoleAnonRule() ratelimit.Rule {
	return ratelimit.Rule{Name: "console-anon-ip", Rate: 60, Per: time.Minute, Burst: 30}
}

func newThrottle(cfg *config.Config, k *platform.Kernel) *ratelimit.Throttle {
	if !cfg.RateLimit.Enabled {
		return ratelimit.NewThrottle(ratelimit.Disabled(), k.Log)
	}
	if k.RateLimit == nil {
		return nil
	}
	return ratelimit.NewThrottle(k.RateLimit, k.Log)
}

func throttledAuthn(next authn.Authenticator, throttle *ratelimit.Throttle) authn.Authenticator {
	return authn.Throttled{Next: next, Throttle: throttle, Principal: principalRule(), Org: orgRule()}
}

// SECURITY: forged credentials from one IP stop here before the issuer's introspection budget, which every tenant shares.
func credentialGate(cfg *config.Config, kernel *platform.Kernel, code string, body func(*ratelimit.LimitedError) any, refuse func(http.ResponseWriter, *http.Request, *ratelimit.LimitedError)) web.Middleware {
	if !cfg.RateLimit.Enabled || kernel.AuthFailures == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	return webmw.CredentialGate{
		Limiter:        kernel.AuthFailures,
		Rule:           authFailRule(),
		ClientIPHeader: cfg.HTTP.ClientIPHeader,
		Hops:           cfg.HTTP.TrustedProxyHops,
		Code:           code,
		Body:           body,
		Refuse:         refuse,
		Log:            kernel.Log,
	}.Wrap
}

// SECURITY: a principal bound to an org other than the one authentication charged is charged in that org too.
func orgCharge(cfg *config.Config, kernel *platform.Kernel) web.Middleware {
	spend := authn.Throttled{Throttle: newThrottle(cfg, kernel), Org: orgRule()}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(ratelimit.WithOrgCharge(r.Context(), spend.SpendOrg)))
		})
	}
}

// NOTE: the same Connect error and RTL001 detail a per-principal refusal carries, in the caller's protocol.
func controlLimited(w http.ResponseWriter, r *http.Request, le *ratelimit.LimitedError) {
	_ = connect.NewErrorWriter().Write(w, r, interceptor.Translate(r.Context(), le, nil))
}

func dataplaneLimitedBody(le *ratelimit.LimitedError) any {
	ae := le.ToAppError()
	return map[string]any{"error": map[string]string{"code": ae.Code(), "message": ae.Message()}}
}

func mcpLimitedBody(le *ratelimit.LimitedError) any {
	return map[string]string{"code": apperror.CodeRateLimited, "message": le.ToAppError().Message()}
}

// SECURITY: the console pages anyone can open without a session are limited per IP before the session, tenant or any store work.
func consoleAnonLimit(cfg *config.Config, throttle *ratelimit.Throttle) web.Middleware {
	paths := map[string]bool{}
	for _, p := range []string{"/login", "/admin-login", "/login/oidc", "/oauth/callback", "/onboard", "/onboard/local", "/onboard/oidc", "/onboard/complete", "/onboarding", "/invites/accept", "/terms", "/privacy"} {
		paths[web.Path(cfg.HTTP.BasePath, p)] = true
	}
	return func(next http.Handler) http.Handler {
		if throttle == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !paths[r.URL.Path] {
				next.ServeHTTP(w, r)
				return
			}
			err := throttle.Spend(r.Context(), consoleAnonRule(), ratelimit.IPSubject(web.ClientIP(r, cfg.HTTP.ClientIPHeader, cfg.HTTP.TrustedProxyHops)))
			le, ok := ratelimit.AsLimitedError(err)
			if !ok {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Retry-After", strconv.Itoa(le.RetryAfterSeconds()))
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, le.ToAppError().Message(), http.StatusTooManyRequests)
		})
	}
}
