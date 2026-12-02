package boot

import (
	"context"
	"fmt"
	stdlog "log"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"

	"altalune.id/yasaku/internal/apperror"
	"altalune.id/yasaku/internal/controlplane"
	"altalune.id/yasaku/internal/dataplane"
	i18npkg "altalune.id/yasaku/internal/i18n"
	"altalune.id/yasaku/internal/ingest"
	"altalune.id/yasaku/internal/limits"
	"altalune.id/yasaku/internal/platform"
	"altalune.id/yasaku/internal/platform/authn"
	"altalune.id/yasaku/internal/platform/capabilities"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/session"
	"altalune.id/yasaku/internal/platform/tenant"
	"altalune.id/yasaku/internal/platform/tokens"
	"altalune.id/yasaku/internal/web"
	webhandlers "altalune.id/yasaku/internal/web/handlers"
	webmw "altalune.id/yasaku/internal/web/middleware"
)

func buildAPIHandler(cfg *config.Config, k *platform.Kernel, s *Services, resource *tokens.Resource) (*controlplane.Server, http.Handler) {
	srv := controlplane.New(cfg, k, controlplane.Deps{
		Auths:    s.Auth,
		Users:    s.Users,
		Orgs:     s.Orgs,
		Projects: s.Projects,
		Invites:  s.Invites,
		Authz:    s.Authz,

		Ledgers:      s.Ledgers,
		Wallets:      s.Wallets,
		WalletOpen:   s.WalletOpen,
		TxCategories: s.TxCategories,
		Periods:      s.Periods,
		Transactions: s.Transactions,
		Reports:      s.Reports,
		Opensheet:    s.Opensheet,
	})
	srv.Authn = s.Authn
	srv.Resource = resource
	srv.APIKeys = s.APIKeys
	if !cfg.API.Enabled {
		return srv, nil
	}
	h := srv.Handler(cfg.HTTP.BasePath)
	return srv, h
}

// NOTE: always mounted, so /api/v1/ answers the data plane's JSON envelope rather than reaching the control plane.
func buildDataHandler(cfg *config.Config, caps capabilities.Capabilities, slogger *slog.Logger, s *Services) http.Handler {
	if !caps.DataPlaneEnabled || !mountBlog {
		return dataplane.NotFoundHandler()
	}
	return dataplane.NewHandler(dataplane.HandlerParams{
		BasePath: web.Path(cfg.HTTP.BasePath, "/api") + "/v1",
		Orgs:     orgServiceForDataplane{svc: s.Orgs},
		Projects: projectServiceForDataplane{svc: s.Projects},
		Posts:    blogServiceForDataplane{svc: s.Posts},
		Authz:    s.KeyAuthn,
		Caps:     caps,
		Log:      slogger,
	})
}

// NOTE: always mounted, so /hooks/ is reserved rather than reaching the console chain.
func buildIngestHandler(cfg *config.Config, log *slog.Logger) http.Handler {
	return ingest.NewHandler(ingest.HandlerParams{
		BasePath: web.Path(cfg.HTTP.BasePath, "/hooks"),
		Log:      log,
	})
}

type webHandlerDeps struct {
	Cfg         *config.Config
	Kernel      *platform.Kernel
	Caps        capabilities.Capabilities
	Log         *slog.Logger
	Reporter    *apperror.Reporter
	HealthOK    func() bool
	Services    *Services
	Required    *atomic.Bool
	OnComplete  func(ctx context.Context)
	SetupToken  string
	APIHandler  http.Handler
	DataHandler http.Handler
	MCP         mcpSurface
	APIResource *tokens.Resource
	Bundle      *i18npkg.Bundle
	DefaultLoc  i18npkg.Locale
}

func buildWebHandler(d webHandlerDeps) (handler http.Handler, routes []string) { //nolint:nonamedreturns // two return values differ in role
	cfg, kernel, slogger, svcs := d.Cfg, d.Kernel, d.Log, d.Services
	deps := newWebDeps(cfg, d.Caps, kernel.Sessions, slogger)
	deps.Secret = kernel.StateSecret
	deps.Orgs = svcs.Orgs
	deps.Users = svcs.Users
	deps.Projects = svcs.Projects
	deps.Authz = svcs.Authz
	deps.Roles = svcs.Roles
	deps.I18n = d.Bundle
	deps.ProjectLocation = svcs.Ledgers.Location

	authHandler := webhandlers.NewAuthHandler(deps, svcs.Auth, svcs.Users, svcs.Orgs, svcs.Projects, kernel.AltAuth, d.Required)
	onboardingHandler := webhandlers.NewOnboardingHandler(deps, svcs.Users)
	onboardHandler := webhandlers.NewOnboardHandler(deps, svcs.Users, svcs.Orgs, svcs.Projects, svcs.Onboards, d.Required, d.OnComplete, d.SetupToken)
	homeHandler := webhandlers.NewHomeHandler(deps, svcs.Orgs, svcs.Projects)
	orgHandler := webhandlers.NewOrgHandler(deps, svcs.Orgs)
	projectHandler := webhandlers.NewProjectHandler(deps, svcs.Projects)
	todoHandler := webhandlers.NewTodoHandler(deps, svcs.Projects, svcs.Todos)
	blogHandler := webhandlers.NewBlogHandler(deps, svcs.Projects, svcs.Posts, svcs.Categories, svcs.Tags)
	apiKeyHandler := webhandlers.NewAPIKeyHandler(deps, svcs.Projects, svcs.APIKeys)
	webhookHandler := webhandlers.NewWebhookHandler(deps, svcs.Projects, svcs.Webhooks)
	inviteHandler := webhandlers.NewInviteHandler(deps, svcs.Orgs, svcs.Invites)
	roleHandler := webhandlers.NewRoleHandler(deps, svcs.Roles)
	activityHandler := webhandlers.NewActivityHandler(deps, svcs.Orgs, svcs.Audit)
	localeHandler := webhandlers.NewLocaleHandler(deps, svcs.Users)
	themeHandler := webhandlers.NewThemeHandler(deps, svcs.Users)
	tipsHandler := webhandlers.NewTipsHandler(deps, svcs.Users)
	welcomeHandler := webhandlers.NewWelcomeHandler(deps, svcs.Users)
	signupHandler := webhandlers.NewSignupHandler(deps, svcs.Users, svcs.Orgs, svcs.Projects)
	legalHandler := webhandlers.NewLegalHandler(deps)

	overviewHandler := webhandlers.NewOverviewHandler(deps, svcs.Projects, svcs.Wallets, svcs.Transactions, svcs.Periods, svcs.Reports, svcs.TxCategories, svcs.Ledgers)
	walletHandler := webhandlers.NewWalletHandler(deps, svcs.Projects, svcs.Wallets, svcs.WalletOpen, svcs.Transactions, svcs.Ledgers)
	txCategoryHandler := webhandlers.NewTxCategoryHandler(deps, svcs.Projects, svcs.TxCategories, svcs.Periods, svcs.Reports)
	transactionHandler := webhandlers.NewTransactionHandler(deps, svcs.Projects, svcs.Wallets, svcs.Transactions, svcs.Periods, svcs.TxCategories, svcs.Ledgers)
	periodHandler := webhandlers.NewPeriodHandler(deps, svcs.Projects, svcs.Periods, svcs.Reports, svcs.Ledgers)
	reportHandler := webhandlers.NewReportHandler(deps, svcs.Projects, svcs.Reports, svcs.Periods)
	reportHandler.Export = svcs.Export
	settingsHandler := webhandlers.NewSettingsHandler(deps, svcs.Projects, svcs.Ledgers, d.MCP.Scopes)
	settingsHandler.Wipe = svcs.Wipe
	firstRunHandler := webhandlers.NewFirstRunHandler(deps, svcs.Projects, svcs.Wallets, svcs.WalletOpen, svcs.TxCategories, svcs.Ledgers)
	moreHandler := webhandlers.NewMoreHandler(deps, svcs.Projects)
	adminHandler := webhandlers.NewAdminHandler(deps, webhandlers.AdminDeps{
		Directory:  svcs.UserStore,
		Audit:      svcs.Audit,
		UnitOfWork: tenant.NewUnitOfWork(cfg.DB, kernel.Pool, kernel.PgConn),
		Limits:     limits.NewStore(cfg.DB, kernel.Pool),
		Notify: func(ctx context.Context, n webhandlers.SupportNotice) error {
			return svcs.jobs.Submit(ctx, supportNotifyJob(), n)
		},
		Suspender: svcs.Users,
	})

	errTmpl := webmw.LogError{Log: slogger}

	return web.NewServerWithRoutes(web.ServerOpts{
		BasePath: cfg.HTTP.BasePath,
		HealthOK: d.HealthOK,
		AppHandlers: publishedConsoleHandlers(append([]web.Register{
			authHandler, onboardingHandler, onboardHandler, homeHandler, orgHandler, projectHandler, todoHandler, blogHandler, apiKeyHandler, webhookHandler, inviteHandler, roleHandler, activityHandler, localeHandler, themeHandler, tipsHandler, welcomeHandler, signupHandler, legalHandler,
			overviewHandler, walletHandler, txCategoryHandler, transactionHandler, periodHandler, reportHandler, settingsHandler, firstRunHandler, moreHandler, adminHandler,
		}, yasakuConsoleHandlers(deps, svcs)...)),
		APIHandler:       d.APIHandler,
		DataHandler:      d.DataHandler,
		IngestHandler:    buildIngestHandler(cfg, slogger),
		MCPHandler:       d.MCP.Handler,
		ResourceMetadata: withRootMetadataAlias(resourceMetadata(cfg, d.MCP, d.APIResource), d.MCP),
		RobotsCfg:        &struct{ RobotsTxt string }{RobotsTxt: cfg.HTTP.RobotsTxt},
		Chains:           surfaceChains(cfg, kernel, slogger, d.Reporter, errTmpl, d.Bundle, d.DefaultLoc, d.Required),
		NotFound:         http.HandlerFunc(deps.NotFound),
	})
}

// NOTE: the control plane and MCP are separate protected resources, each with its own RFC 9728 document on the Probes chain.
func resourceMetadata(cfg *config.Config, mcp mcpSurface, resource *tokens.Resource) map[string]http.Handler {
	out := map[string]http.Handler{}
	if mcp.Metadata != nil {
		out[mcp.MetadataPath] = mcp.Metadata
	}
	if resource == nil {
		return out
	}
	out[resource.MetadataPath] = resource.CLIMetadataHandler(cfg.Tokens.Issuer, apiScopes(), cfg.OIDC.CLIClientID)
	return out
}

// NOTE: nil when the API is off, no token issuer is set or tokens.audience cannot be an RFC 9728 resource identifier.
func apiResource(cfg *config.Config, log *slog.Logger) *tokens.Resource {
	if !cfg.API.Enabled || cfg.Tokens.Issuer == "" {
		return nil
	}
	resource, err := tokens.NewResource(cfg.Tokens.Audience)
	if err != nil {
		log.Warn("boot: tokens.audience is not an http(s) resource identifier, so the API serves no RFC 9728 document",
			slog.String("audience", cfg.Tokens.Audience), slog.String("err", err.Error()))
		return nil
	}
	return &resource
}

func apiScopes() []string {
	set := map[string]struct{}{}
	for _, scope := range controlplane.ScopeTable() {
		if authn.Mintable(scope) {
			set[scope] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(set))
}

func surfaceChains(
	cfg *config.Config,
	kernel *platform.Kernel,
	slogger *slog.Logger,
	reporter *apperror.Reporter,
	errTmpl webmw.ErrorTemplate,
	bundle *i18npkg.Bundle,
	defaultLoc i18npkg.Locale,
	required *atomic.Bool,
) web.SurfaceChains {
	edge := []web.Middleware{
		webmw.RequestID,
		webmw.RequestLog(slogger),
		webmw.OTel,
	}
	return web.SurfaceChains{
		Probes: slices.Concat(edge, []web.Middleware{
			webmw.Recover(reporter.Unexpected, nil),
		}),
		Console: slices.Concat(edge, []web.Middleware{
			webmw.CSP(cspOptions(cfg)),
			webmw.Recover(reporter.Unexpected, errTmpl),
			consoleAnonLimit(cfg, newThrottle(cfg, kernel)),
			crossOrigin(cfg.HTTP.BaseURL, slogger),
			webmw.Session(webmw.SessionConfig{
				Store:  kernel.Sessions,
				Secret: web.DeriveKey(kernel.StateSecret, web.PurposeSession),
			}),
			webmw.Tenant,
			i18npkg.Middleware(i18npkg.MiddlewareOpts{
				Bundle:     bundle,
				Default:    defaultLoc,
				UserLookup: sessionLocaleLookup,
			}),
			webhandlers.OnboardingGate(cfg.HTTP.BasePath, required),
			webhandlers.WelcomeGate(cfg.HTTP.BasePath, cfg.Compliance.RequireAcceptance),
		}),
		Control: slices.Concat(edge, []web.Middleware{
			credentialGate(cfg, kernel, "resource_exhausted", nil, controlLimited),
			webmw.Deadline(requestDeadline),
			orgCharge(cfg, kernel),
		}),
		Data: slices.Concat(edge, []web.Middleware{
			webmw.RecoverJSON(reporter.Unexpected),
			credentialGate(cfg, kernel, apperror.CodeRateLimited, dataplaneLimitedBody, nil),
			webmw.Deadline(requestDeadline),
		}),
		Ingest: slices.Concat(edge, []web.Middleware{
			webmw.RecoverJSON(reporter.Unexpected),
		}),
		MCP: slices.Concat(edge, []web.Middleware{
			webmw.RecoverJSON(reporter.Unexpected),
			credentialGate(cfg, kernel, apperror.CodeRateLimited, mcpLimitedBody, nil),
			webmw.Deadline(requestDeadline),
			orgCharge(cfg, kernel),
		}),
	}
}

// SECURITY: behind a proxy the Host header is not the public origin, so the configured baseURL origin is trusted explicitly.
func crossOrigin(baseURL string, log *slog.Logger) web.Middleware {
	cop := http.NewCrossOriginProtection()
	origin := web.Origin(baseURL)
	if origin == "" {
		return cop.Handler
	}
	if err := cop.AddTrustedOrigin(origin); err != nil {
		log.Warn("boot: http.baseURL origin is not trusted by the cross-origin check", slog.String("err", err.Error()))
	}
	return cop.Handler
}

func healthOnlyHandler(cfg *config.Config, healthOK func() bool) http.Handler {
	return web.NewServer(web.ServerOpts{
		BasePath:  cfg.HTTP.BasePath,
		HealthOK:  healthOK,
		RobotsCfg: &struct{ RobotsTxt string }{RobotsTxt: cfg.HTTP.RobotsTxt},
	})
}

func buildI18nBundle(cfg *config.Config) (*i18npkg.Bundle, i18npkg.Locale, error) {
	tag := cfg.I18n.DefaultLocale
	if tag == "" {
		tag = string(i18npkg.EnUS)
	}
	tmp := i18npkg.NewEmbeddedBundle(i18npkg.EnUS)
	loc, err := tmp.Parse(tag)
	if err != nil {
		return nil, "", fmt.Errorf("i18n: default locale %q not among embedded locales", tag)
	}
	return i18npkg.NewEmbeddedBundle(loc), loc, nil
}

func sessionLocaleLookup(ctx context.Context) string {
	return session.PrincipalFrom(ctx).Locale
}

func newWebDeps(cfg *config.Config, caps capabilities.Capabilities, sessions session.Store, slogger *slog.Logger) webhandlers.Deps {
	return webhandlers.Deps{
		Cfg:      cfg,
		Caps:     caps,
		Sessions: sessions,
		Logger:   stdlog.New(logSlogWriter{log: slogger}, "", 0),
	}
}

type logSlogWriter struct{ log *slog.Logger }

func (w logSlogWriter) Write(p []byte) (int, error) {
	if w.log != nil {
		w.log.Info(strings.TrimRight(string(p), "\n"))
	}
	return len(p), nil
}

func cspOptions(cfg *config.Config) webmw.CSPOptions {
	opts := webmw.CSPOptions{
		Enabled:    cfg.HTTP.CSP.Enabled,
		ReportOnly: cfg.HTTP.CSP.ReportOnly,
		ReportURI:  cfg.HTTP.CSP.ReportURI,
	}
	if origin := web.Origin(cfg.OIDC.Issuer); origin != "" && cfg.OIDC.EndSessionOnLogout {
		opts.ExtraFormAction = []string{origin}
	}
	return opts
}
