package boot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/altalune-id/oidcrp"
	"github.com/google/uuid"

	"altalune.id/yasaku/internal/apikey"
	"altalune.id/yasaku/internal/auth"
	"altalune.id/yasaku/internal/blog"
	blogcategory "altalune.id/yasaku/internal/blog/category"
	"altalune.id/yasaku/internal/blog/tag"
	"altalune.id/yasaku/internal/category"
	"altalune.id/yasaku/internal/invite"
	"altalune.id/yasaku/internal/ledger"
	"altalune.id/yasaku/internal/limits"
	"altalune.id/yasaku/internal/onboard"
	"altalune.id/yasaku/internal/opensheetsync"
	"altalune.id/yasaku/internal/org"
	"altalune.id/yasaku/internal/password"
	"altalune.id/yasaku/internal/period"
	"altalune.id/yasaku/internal/platform"
	"altalune.id/yasaku/internal/platform/audit"
	"altalune.id/yasaku/internal/platform/authn"
	"altalune.id/yasaku/internal/platform/authz"
	"altalune.id/yasaku/internal/platform/capabilities"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/ratelimit"
	"altalune.id/yasaku/internal/platform/tenant"
	"altalune.id/yasaku/internal/platform/tokens"
	"altalune.id/yasaku/internal/project"
	"altalune.id/yasaku/internal/report"
	"altalune.id/yasaku/internal/role"
	"altalune.id/yasaku/internal/todo"
	"altalune.id/yasaku/internal/transaction"
	"altalune.id/yasaku/internal/user"
	"altalune.id/yasaku/internal/wallet"
	"altalune.id/yasaku/internal/webhook"
	"altalune.id/yasaku/mailer"
)

const apiKeyUsageFlushInterval = 30 * time.Second

// Services is every domain store, service and workflow the composition root wires.
type Services struct {
	UserStore    user.Store
	OrgStore     org.Store
	ProjectStore project.Store
	TodoStore    todo.Store
	InviteStore  invite.Store
	OnboardStore onboard.Store
	WebhookStore webhook.Store

	LedgerStore      ledger.Store
	WalletStore      wallet.Store
	TxCategoryStore  category.Store
	PeriodStore      period.Store
	TransactionStore transaction.Store

	Auth       *auth.Service
	Users      *user.Service
	Orgs       *org.Service
	Projects   *project.Service
	Todos      *todo.Service
	Invites    *invite.Service
	Roles      *role.Service
	Onboards   *onboard.Service
	Posts      *blog.Service
	Categories *blogcategory.Service
	Tags       *tag.Service
	Webhooks   *webhook.Service

	Ledgers      *ledger.Service
	Wallets      *wallet.Service
	TxCategories *category.Service
	Periods      *period.Service
	Transactions *transaction.Service
	Reports      *report.Service
	Export       *report.Exporter

	// Opensheet is nil when opensheet.baseURL is empty, as are OpensheetSync and OpensheetMirror.
	Opensheet       *opensheetsync.Service
	OpensheetSync   *opensheetsync.Syncer
	OpensheetMirror *opensheetsync.Mirror
	// OpensheetAuth is the OAuth client for opensheet's API; nil also when opensheet.audience or oidc.issuer is empty.
	OpensheetAuth *oidcrp.Client

	Onboard    *user.OnboardWorkflow
	WalletOpen *wallet.OpenWorkflow
	Wipe       *ledger.WipeWorkflow

	Authn       authn.Authenticator
	KeyAuthn    *apikey.Authenticator
	Throttle    *ratelimit.Throttle
	APIKeys     *apikey.Service
	APIKeyUsage *apikey.UsageWorker

	Audit *audit.Recorder
	// Authz resolves a caller's held set wherever a surface binds a tenant scope.
	Authz *authz.Resolver

	jobs *jobSubmitter
	mail mailer.Mailer
}

func buildServices(cfg *config.Config, k *platform.Kernel, caps capabilities.Capabilities) (*Services, error) {
	pool := k.Pool
	pgConn := k.PgConn
	log := k.Log
	reporter := k.Reporter
	mail := k.Mail
	throttle := newThrottle(cfg, k)

	userStore := user.NewStore(cfg.DB, pool)
	orgStore := org.NewStore(cfg.DB, pool, pgConn)
	projectStore := project.NewStore(cfg.DB, pool, pgConn)
	todoStore := todo.NewStore(cfg.DB, pool, pgConn)
	inviteStore := invite.NewStore(cfg.DB, pool, pgConn)
	onboardStore := onboard.NewStore(cfg.DB, pool)

	uow := tenant.NewUnitOfWork(cfg.DB, pool, pgConn)
	limiter := limits.NewService(limits.NewStore(cfg.DB, pool), cfg.Mode, limits.WithContact(cfg.Compliance.ContactEmail))
	members := org.NewCounter(orgStore, caps)
	roleStore := role.NewStore(cfg.DB, pool, pgConn)
	resolver := authz.NewResolver(roleSourceAdapter{Counter: members, roles: roleStore})
	recorder := audit.NewRecorder(cfg.DB, pool, pgConn)
	orgs := org.NewService(orgStore, caps, log, reporter.Unexpected, uow, org.WithLimits(limiter), org.WithAudit(recorder), org.WithPermissions(resolver), org.WithRoleNames(roleNames{store: roleStore}))
	projects := project.NewService(projectStore, log, reporter.Unexpected, uow, project.WithLimits(limiter, members))
	todos := todo.NewService(todoStore, log, reporter.Unexpected, k.Queue)
	jobs := newJobSubmitter(k.Queue, k.Tracer, log)
	onboards := onboard.NewService(onboardStore, log, reporter.Unexpected)
	osw, err := newOpensheetWiring(cfg, k, jobs, log)
	if err != nil {
		return nil, err
	}
	webhookStore := webhook.NewStore(cfg.DB, pool, pgConn)
	webhooks := webhook.NewService(webhookStore, log, reporter.Unexpected, k.Sealer, k.Outbox, projectSlugs{svc: projects})
	posts := blog.NewService(blog.NewStore(cfg.DB, pool, pgConn), log, reporter.Unexpected, uow, webhooks)
	categories := blogcategory.NewService(blogcategory.NewStore(cfg.DB, pool, pgConn), log, reporter.Unexpected)
	tags := tag.NewService(tag.NewStore(cfg.DB, pool, pgConn), log, reporter.Unexpected)

	ledgerStore := ledger.NewStore(cfg.DB, pool, pgConn)
	walletStore := wallet.NewStore(cfg.DB, pool, pgConn)
	txCategoryStore := category.NewStore(cfg.DB, pool, pgConn)
	periodStore := period.NewStore(cfg.DB, pool, pgConn)
	transactionStore := transaction.NewStore(cfg.DB, pool, pgConn)

	ledgers := ledger.NewService(ledgerStore, log, reporter.Unexpected, ledger.WithAudit(uow, recorder))
	wallets := wallet.NewService(walletStore, log, reporter.Unexpected, wallet.WithMirror(osw.walletMirror(), wallet.UnitOfWork(uow)), wallet.WithLimits(limiter))
	txCategories := category.NewService(txCategoryStore, log, reporter.Unexpected, namerAdapter{},
		category.WithMirror(osw.categoryMirror(), category.UnitOfWork(uow)))
	reports := report.NewService(report.NewReader(cfg.DB, pool, pgConn), log, reporter.Unexpected, ledgers)
	periods := period.NewService(periodStore, log, reporter.Unexpected,
		ledgers, snapshotterAdapter{reports: reports, now: time.Now}, snapshotterAdapter{reports: reports}, period.UnitOfWork(uow), time.Now)
	transactions := transaction.NewService(transactionStore, log, reporter.Unexpected,
		walletReaderFor(wallets), categoryReaderFor(txCategories),
		periodResolverAdapter{periods: periods}, transaction.UnitOfWork(uow), transaction.WithMirror(osw.transactionMirror()))
	walletOpen := wallet.NewOpenWorkflow(wallets, transactions, openingDaterFor(periods), wallet.UnitOfWork(uow), log, reporter.Unexpected)
	opensheet, opensheetSync := osw.services(k, log, opensheetSource{
		txs: transactions, wallets: wallets, cats: txCategories, periods: periods, ledgers: ledgers,
	}, uow, recorder)
	export := report.NewExporter(exportSource{wallets: wallets, cats: txCategories, txs: transactions, periods: periods},
		ledgers, uow, recorder, log, reporter.Unexpected)
	wipe := ledger.NewWipeWorkflow(ledger.WipeDeps{
		Projects: projectNamer{store: projectStore}, Opensheet: opensheetDisconnector(opensheet), Limits: limiter,
		Transactions: transactionStore, Periods: periodStore, Wallets: walletStore, Categories: txCategoryStore,
		Seeder: txCategories, Current: currentPeriod{periods: periods}, Audit: recorder, UnitOfWork: uow,
	}, log, reporter.Unexpected)

	invitesEnabled := cfg.Mode == config.ModeCloud || cfg.OIDC.Issuer != ""

	sendWorkflow := invite.NewSendWorkflow(
		inviteStore,
		mail,
		strings.TrimRight(cfg.HTTP.BaseURL, "/")+cfg.HTTP.BasePath,
		log,
		reporter.Unexpected,
		invite.WithSendUnitOfWork(uow),
		invite.WithSendLimits(limiter, members),
		invite.WithSendAudit(recorder),
		invite.WithThrottle(throttle),
	)
	acceptWorkflow := invite.NewAcceptWorkflow(
		inviteStore,
		userStoreForInvite{store: userStore},
		orgStoreForInvite{store: orgStore},
		log,
		reporter.Unexpected,
		invite.WithUnitOfWork(uow),
		invite.WithAcceptLimits(limiter, members),
		invite.WithAcceptAudit(recorder),
	)
	invites := invite.NewService(inviteStore, sendWorkflow, acceptWorkflow, invitesEnabled, log, reporter.Unexpected,
		invite.WithRevokeAudit(uow, recorder), invite.WithPermissions(resolver), invite.WithRoleNames(roleNames{store: roleStore}))

	users := user.NewService(
		userStore,
		user.GenesisConfig{Email: cfg.Genesis.Email, Password: cfg.Genesis.Password},
		log,
		reporter.Unexpected,
		user.WithInviteFinder(invites),
		user.WithSuspension(staffDirectory{Counter: members, store: orgStore}, uow, recorder, cfg.Compliance.ContactEmail),
	)

	onboardWorkflow := user.NewOnboardWorkflow(
		userStore,
		orgStoreForOnboard{store: orgStore},
		projectStoreForOnboard{store: projectStore},
		inviteStoreForOnboard{store: inviteStore},
		onboardPolicyFrom(cfg),
		log,
		reporter.Unexpected,
		user.WithOnboardUnitOfWork(uow),
		user.WithOnboardLimits(limiter, members),
		user.WithOnboardAudit(recorder),
	)

	genesisHash, err := hashGenesisPassword(cfg.Genesis.Password)
	if err != nil {
		return nil, fmt.Errorf("boot: hash genesis password: %w", err)
	}
	local := auth.NewLocalLogin(
		userStoreForAuth{store: userStore},
		auth.Genesis{
			Email:        cfg.Genesis.Email,
			PasswordHash: genesisHash,
			Name:         cfg.Genesis.Email,
		},
		log,
		reporter.Unexpected,
		auth.WithLocalNotFound(user.IsNotFoundError),
	)

	oidcOpts := []auth.OIDCOption{
		auth.WithSignupRequired(user.IsSignupRequiredError),
	}
	if cfg.Mode == config.ModeSelfhosted {
		oidcOpts = append(oidcOpts, auth.WithAllowSignup(func(ctx context.Context, email string) error {
			if req, rerr := onboards.Required(ctx); rerr == nil && req {
				return nil
			}
			return users.CheckOIDCSignupEligibility(ctx, email)
		}))
	}
	oidcLogin := auth.NewOIDCLogin(
		func(ctx context.Context, claims auth.EnsureClaims) (*auth.UserRef, bool, error) {
			u, err := users.EnsureFromOIDC(ctx, user.Claims(claims))
			if err != nil {
				return nil, false, err
			}
			return &auth.UserRef{ID: u.ID, Email: u.Email, Name: u.Name, Source: u.Source, IsAdmin: u.IsAdmin, Locale: u.Locale, Theme: u.Theme, ColorMode: u.ColorMode, TipsSeen: u.TipsSeen, TermsAcceptedAt: u.TermsAcceptedAt}, false, nil
		},
		func(ctx context.Context, req auth.OnboardRequest) (auth.OnboardResult, error) {
			res, err := onboardWorkflow.Onboard(ctx, req.UserID, req.Email)
			if re, ok := errors.AsType[*limits.ReachedError](joinRefused(err)); ok {
				return auth.OnboardResult{Notice: limits.JoinNotice(req.Locale, cfg.Mode, re, cfg.Compliance.ContactEmail)}, err
			}
			if err != nil {
				return auth.OnboardResult{}, err
			}
			return auth.OnboardResult{OrgID: res.OrgID, ProjectID: res.ProjectID}, nil
		},
		log,
		reporter.Unexpected,
		oidcOpts...,
	)

	auths := auth.NewService(local, oidcLogin, log, reporter.Unexpected,
		auth.WithSignInGate(users.RequireActive),
		auth.WithSignInStamp(func(ctx context.Context, id uuid.UUID) error { return userStore.StampSignIn(ctx, id, time.Now()) }))

	keyStore := apikey.NewStore(cfg.DB, pool, pgConn)
	keyUsage := apikey.NewUsageWorker(keyStore, apiKeyUsageFlushInterval, log)
	keyScheme := apikey.NewScheme(cfg.API.KeyPrefix)
	keyAuthn := apikey.NewAuthenticator(keyStore, keyUsage, keyScheme, orgs, apikey.WithSuspendedCreators(suspendedUsers{store: userStore}))
	keys := apikey.NewService(keyStore, keyScheme, orgs, projectServiceForAPIKeys{svc: projects}, log, reporter.Unexpected,
		apikey.WithAudit(uow, recorder))
	orgs.OnMemberRemoved(keys.RevokePersonalOf)
	if osw.creds != nil {
		orgs.OnMemberRemoved(osw.creds.RevokeMember)
	}
	// SECURITY: key first, so its shape gate rejects a non-key credential without a DB call.
	tenantResolution := user.WithTenantResolution(
		orgStoreForOnboard{store: orgStore},
		projectStoreForOnboard{store: projectStore},
	)
	tokenAuthn := tokens.NewAuthenticator(k.Verifier, credentialScheme(keyScheme, cfg.Tokens.Introspection))
	chain := throttledAuthn(authn.Chain{keyAuthn, user.NewAuthenticator(tokenAuthn, userStore, tenantResolution, user.WithSuspendedContact(cfg.Compliance.ContactEmail))}, throttle)

	return &Services{
		UserStore:    userStore,
		OrgStore:     orgStore,
		ProjectStore: projectStore,
		TodoStore:    todoStore,
		InviteStore:  inviteStore,
		OnboardStore: onboardStore,
		WebhookStore: webhookStore,

		LedgerStore:      ledgerStore,
		WalletStore:      walletStore,
		TxCategoryStore:  txCategoryStore,
		PeriodStore:      periodStore,
		TransactionStore: transactionStore,

		Auth:       auths,
		Users:      users,
		Orgs:       orgs,
		Projects:   projects,
		Todos:      todos,
		Invites:    invites,
		Roles:      role.NewService(roleStore, members, log, reporter.Unexpected, uow, role.WithLimits(limiter, members), role.WithAudit(recorder)),
		Onboards:   onboards,
		Posts:      posts,
		Categories: categories,
		Tags:       tags,
		Webhooks:   webhooks,

		Ledgers:      ledgers,
		Wallets:      wallets,
		TxCategories: txCategories,
		Periods:      periods,
		Transactions: transactions,
		Reports:      reports,
		Export:       export,

		Opensheet:       opensheet,
		OpensheetSync:   opensheetSync,
		OpensheetMirror: osw.mirror,
		OpensheetAuth:   osw.auth,

		Onboard:    onboardWorkflow,
		WalletOpen: walletOpen,
		Wipe:       wipe,

		Authn:       chain,
		KeyAuthn:    keyAuthn,
		Throttle:    throttle,
		APIKeys:     keys,
		APIKeyUsage: keyUsage,

		Audit: recorder,
		Authz: resolver,

		jobs: jobs,
		mail: mail,
	}, nil
}

func onboardPolicyFrom(cfg *config.Config) user.Policy {
	policyMode := user.PolicyModeCloud
	if cfg.Mode == config.ModeSelfhosted {
		policyMode = user.PolicyModeSelfhosted
	}
	return user.Policy{Mode: policyMode}
}

func hashGenesisPassword(plain string) (string, error) {
	if strings.TrimSpace(plain) == "" {
		return "", nil
	}
	return password.Hash(plain)
}

func joinRefused(err error) error {
	if sr, ok := errors.AsType[*user.SignupRequiredError](err); ok {
		return sr.JoinRefused
	}
	return nil
}
