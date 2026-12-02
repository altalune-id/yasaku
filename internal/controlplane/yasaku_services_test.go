package controlplane_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"altalune.id/yasaku/civil"
	yasakuv1 "altalune.id/yasaku/gen/go/yasaku/v1"
	"altalune.id/yasaku/gen/go/yasaku/v1/yasakuv1connect"
	"altalune.id/yasaku/internal/apikey"
	"altalune.id/yasaku/internal/apperror"
	"altalune.id/yasaku/internal/boot"
	"altalune.id/yasaku/internal/org"
	"altalune.id/yasaku/internal/platform/authn"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/db"
	"altalune.id/yasaku/internal/platform/session"
	"altalune.id/yasaku/internal/platform/tenant"
	"altalune.id/yasaku/internal/platform/tokens"
	"altalune.id/yasaku/internal/project"
	"altalune.id/yasaku/internal/testutil/fakes"
	"altalune.id/yasaku/internal/transaction"
	"altalune.id/yasaku/internal/user"
	"altalune.id/yasaku/internal/web"
	"altalune.id/yasaku/logger"
	"altalune.id/yasaku/money"
)

const (
	testIssuer  = "https://idp.test"
	testSubject = "sub-owner"
)

type yasakuHarness struct {
	t       *testing.T
	boot    *boot.Server
	server  *httptest.Server
	user    *user.User
	org     *org.Org
	project *project.Project
	live    authn.Authenticator
}

func newYasakuCfg(t *testing.T) *config.Config {
	t.Helper()
	return &config.Config{
		Mode: config.ModeCloud,
		HTTP: config.HTTPConfig{Addr: "127.0.0.1:0", BaseURL: "http://127.0.0.1"},
		DB: db.DBConfig{
			Driver:      db.DriverSQLite,
			DSN:         filepath.Join(t.TempDir(), "yasaku-api.db"),
			TablePrefix: "yasaku_",
			Schema:      "public",
			AutoMigrate: true,
		},
		Tenant: config.TenantConfig{
			SingletonOrg:            config.SingletonOrgConfig{Slug: "default", Name: "Default"},
			PersonalOrgSlugFallback: "personal",
			PersonalProjectSlug:     "default",
		},
		Log:  logger.Config{Level: "error", Format: "json"},
		Mail: config.MailConfig{Driver: "console", From: "no-reply@example.com"},
	}
}

func newYasakuHarness(t *testing.T) *yasakuHarness {
	t.Helper()
	return newYasakuHarnessOn(t, newYasakuCfg(t))
}

func newYasakuHarnessOn(t *testing.T, cfg *config.Config) *yasakuHarness {
	t.Helper()
	ctx := context.Background()
	srv, err := boot.BootServer(ctx, cfg, boot.WithLogger(logger.New(cfg.Log)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	u, err := srv.Users.EnsureFromOIDC(ctx, user.Claims{
		Issuer:        testIssuer,
		Subject:       testSubject,
		Email:         "owner@example.com",
		EmailVerified: true,
		Name:          "Owner",
	})
	require.NoError(t, err)

	o, err := srv.Orgs.Create(ctx, org.CreateRequest{Slug: "acme", Name: "Acme", OwnerID: u.ID})
	require.NoError(t, err)

	orgCtx := fakes.Owner(ctx, tenant.Context{OrgID: o.ID, UserID: u.ID})
	p, err := srv.Projects.Create(orgCtx, o.ID, "main", "Main")
	require.NoError(t, err)

	srv.Platform.Verifier = stubVerifier{principal: fullTokenGrant(session.Principal{
		UserID:     u.ID,
		Email:      u.Email,
		IDPIssuer:  testIssuer,
		IDPSubject: testSubject,
	})}

	live := srv.API.Authn
	srv.API.Authn = authn.Chain{tokens.NewAuthenticator(srv.Platform.Verifier, authn.Scheme{Prefix: apikey.DefaultPrefix})}

	ts := httptest.NewServer(srv.API.Handler(""))
	t.Cleanup(ts.Close)

	return &yasakuHarness{t: t, boot: srv, server: ts, user: u, org: o, project: p, live: live}
}

func testBearer() connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			req.Header().Set("Authorization", "Bearer stub.token.value")
			return next(ctx, req)
		}
	}
}

func (h *yasakuHarness) opts() []connect.ClientOption {
	return []connect.ClientOption{connect.WithInterceptors(testBearer())}
}

func (h *yasakuHarness) base() string { return h.server.URL + "/api" }

func (h *yasakuHarness) walletClient() yasakuv1connect.WalletServiceClient {
	return yasakuv1connect.NewWalletServiceClient(http.DefaultClient, h.base(), h.opts()...)
}

func (h *yasakuHarness) txClient() yasakuv1connect.TransactionServiceClient {
	return yasakuv1connect.NewTransactionServiceClient(http.DefaultClient, h.base(), h.opts()...)
}

func (h *yasakuHarness) periodClient() yasakuv1connect.PeriodServiceClient {
	return yasakuv1connect.NewPeriodServiceClient(http.DefaultClient, h.base(), h.opts()...)
}

func (h *yasakuHarness) reportClient() yasakuv1connect.ReportServiceClient {
	return yasakuv1connect.NewReportServiceClient(http.DefaultClient, h.base(), h.opts()...)
}

func (h *yasakuHarness) categoryClient() yasakuv1connect.CategoryServiceClient {
	return yasakuv1connect.NewCategoryServiceClient(http.DefaultClient, h.base(), h.opts()...)
}

func (h *yasakuHarness) workspaceClient() yasakuv1connect.WorkspaceServiceClient {
	return yasakuv1connect.NewWorkspaceServiceClient(http.DefaultClient, h.base(), h.opts()...)
}

func (h *yasakuHarness) createWallet(ctx context.Context, name string, opening *yasakuv1.Money) *yasakuv1.Wallet {
	h.t.Helper()
	resp, err := h.walletClient().CreateWallet(ctx, connect.NewRequest(&yasakuv1.CreateWalletRequest{
		Name:           name,
		Kind:           "bank",
		OpeningBalance: opening,
		Confirm:        true,
	}))
	require.NoError(h.t, err)
	require.Nil(h.t, resp.Msg.GetNeeds())
	require.NotNil(h.t, resp.Msg.GetResult())
	return resp.Msg.GetResult()
}

func TestCreateWallet_PreviewWritesNothing_ConfirmWrites(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	wc := h.walletClient()

	preview, err := wc.CreateWallet(ctx, connect.NewRequest(&yasakuv1.CreateWalletRequest{
		Name:           "BCA",
		Kind:           "bank",
		OpeningBalance: &yasakuv1.Money{Amount: "1000000"},
	}))
	require.NoError(t, err)
	require.Nil(t, preview.Msg.GetNeeds())
	require.Nil(t, preview.Msg.GetResult())
	require.NotNil(t, preview.Msg.GetPreview())
	require.Equal(t, "BCA", preview.Msg.GetPreview().GetName())
	require.Empty(t, preview.Msg.GetPreview().GetId())

	list, err := wc.ListWallets(ctx, connect.NewRequest(&yasakuv1.ListWalletsRequest{}))
	require.NoError(t, err)
	require.Empty(t, list.Msg.GetWallets(), "preview must not persist a wallet")

	confirmed, err := wc.CreateWallet(ctx, connect.NewRequest(&yasakuv1.CreateWalletRequest{
		Name:           "BCA",
		Kind:           "bank",
		OpeningBalance: &yasakuv1.Money{Amount: "1000000"},
		Confirm:        true,
	}))
	require.NoError(t, err)
	require.NotNil(t, confirmed.Msg.GetResult())
	require.NotEmpty(t, confirmed.Msg.GetResult().GetId())

	list, err = wc.ListWallets(ctx, connect.NewRequest(&yasakuv1.ListWalletsRequest{}))
	require.NoError(t, err)
	require.Len(t, list.Msg.GetWallets(), 1)

	txs, err := h.txClient().ListTransactions(ctx, connect.NewRequest(&yasakuv1.ListTransactionsRequest{}))
	require.NoError(t, err)
	require.Len(t, txs.Msg.GetTransactions(), 1, "opening balance must be recorded")
	require.Equal(t, "opening", txs.Msg.GetTransactions()[0].GetKind())
}

func TestScope_AutoSelectsSingleProject(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()

	resp, err := h.workspaceClient().Now(ctx, connect.NewRequest(&yasakuv1.NowRequest{}))
	require.NoError(t, err)
	require.NotEmpty(t, resp.Msg.GetTimezone())
	require.NotEmpty(t, resp.Msg.GetToday())
}

func TestScope_TwoProjectsNeedProject(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()

	orgCtx := fakes.Owner(ctx, tenant.Context{OrgID: h.org.ID, UserID: h.user.ID})
	_, err := h.boot.Projects.Create(orgCtx, h.org.ID, "side", "Side")
	require.NoError(t, err)

	resp, err := h.walletClient().CreateWallet(ctx, connect.NewRequest(&yasakuv1.CreateWalletRequest{
		Name: "BCA",
		Kind: "bank",
	}))
	require.NoError(t, err)
	nd := resp.Msg.GetNeeds()
	require.NotNil(t, nd)
	require.Len(t, nd.GetNeeds(), 1)
	require.Equal(t, "project", nd.GetNeeds()[0].GetField())
	require.ElementsMatch(t, []string{"main", "side"}, nd.GetNeeds()[0].GetCandidates())
}

func TestScope_NonMemberOrgIsNotFound(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := context.Background()

	other, err := h.boot.Users.EnsureFromOIDC(ctx, user.Claims{
		Issuer: testIssuer, Subject: "sub-other", Email: "other@example.com", EmailVerified: true, Name: "Other",
	})
	require.NoError(t, err)
	foreign, err := h.boot.Orgs.Create(ctx, org.CreateRequest{Slug: "foreign", Name: "Foreign", OwnerID: other.ID})
	require.NoError(t, err)
	require.Equal(t, "foreign", foreign.Slug)

	_, err = h.walletClient().ListWallets(t.Context(), connect.NewRequest(&yasakuv1.ListWalletsRequest{
		Target: &yasakuv1.Target{Org: "foreign"},
	}))
	require.Error(t, err)
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	_, err = h.walletClient().ListWallets(t.Context(), connect.NewRequest(&yasakuv1.ListWalletsRequest{
		Target: &yasakuv1.Target{Org: "no-such-org"},
	}))
	require.Error(t, err)
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err),
		"an unknown slug and a non-member slug must be indistinguishable")
}

func TestRecordExpense_AmbiguousWallet_NeedsAndRecordsNothing(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()

	h.createWallet(ctx, "BCA", nil)
	h.createWallet(ctx, "BCA Tabungan", nil)

	resp, err := h.txClient().RecordExpense(ctx, connect.NewRequest(&yasakuv1.RecordExpenseRequest{
		Wallet:  "bc",
		Amount:  &yasakuv1.Money{Amount: "50000"},
		Note:    "kopi",
		Confirm: true,
	}))
	require.NoError(t, err)
	nd := resp.Msg.GetNeeds()
	require.NotNil(t, nd)
	require.Len(t, nd.GetNeeds(), 1)
	require.Equal(t, "wallet", nd.GetNeeds()[0].GetField())
	require.ElementsMatch(t, []string{"BCA", "BCA Tabungan"}, nd.GetNeeds()[0].GetCandidates())
	require.Nil(t, resp.Msg.GetResult())

	txs, err := h.txClient().ListTransactions(ctx, connect.NewRequest(&yasakuv1.ListTransactionsRequest{}))
	require.NoError(t, err)
	require.Empty(t, txs.Msg.GetTransactions(), "confirm with unresolved needs must commit nothing")
}

func TestRecordExpense_IDRDecimalIsInvalidArgument(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", nil)

	_, err := h.txClient().RecordExpense(ctx, connect.NewRequest(&yasakuv1.RecordExpenseRequest{
		Wallet:  "BCA",
		Amount:  &yasakuv1.Money{Amount: "12.500,50"},
		Confirm: true,
	}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	require.Contains(t, err.Error(), "currency has no decimals")

	txs, err := h.txClient().ListTransactions(ctx, connect.NewRequest(&yasakuv1.ListTransactionsRequest{}))
	require.NoError(t, err)
	require.Empty(t, txs.Msg.GetTransactions(), "a refused amount must never be saved inflated")
}

func TestClosePeriod_PreviewThenConfirm_ThenReopen(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	w := h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
	require.NotEmpty(t, w.GetId())

	_, err := h.txClient().RecordExpense(ctx, connect.NewRequest(&yasakuv1.RecordExpenseRequest{
		Wallet:  "BCA",
		Amount:  &yasakuv1.Money{Amount: "25000"},
		Note:    "kopi",
		Confirm: true,
	}))
	require.NoError(t, err)

	pc := h.periodClient()
	preview, err := pc.ClosePeriod(ctx, connect.NewRequest(&yasakuv1.ClosePeriodRequest{}))
	require.NoError(t, err)
	require.Nil(t, preview.Msg.GetNeeds())
	require.Nil(t, preview.Msg.GetResult())
	require.NotNil(t, preview.Msg.GetPreview())
	require.Equal(t, "25000", preview.Msg.GetPreview().GetExpense().GetAmount())

	cur, err := pc.GetCurrentPeriod(ctx, connect.NewRequest(&yasakuv1.GetCurrentPeriodRequest{}))
	require.NoError(t, err)
	require.Equal(t, "open", cur.Msg.GetPeriod().GetStatus(), "preview must not close the period")

	confirmed, err := pc.ClosePeriod(ctx, connect.NewRequest(&yasakuv1.ClosePeriodRequest{Confirm: true}))
	require.NoError(t, err)
	require.NotNil(t, confirmed.Msg.GetResult())
	require.Equal(t, "closed", confirmed.Msg.GetResult().GetStatus())
	closedID := confirmed.Msg.GetResult().GetId()

	reopened, err := pc.ReopenPeriod(ctx, connect.NewRequest(&yasakuv1.ReopenPeriodRequest{
		Period:  closedID,
		Confirm: true,
	}))
	require.NoError(t, err)
	require.NotNil(t, reopened.Msg.GetResult())
	require.Equal(t, "open", reopened.Msg.GetResult().GetStatus())
}

func TestPeriodReport_ReturnsNonZeroIncomeAndExpense(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", nil)

	_, err := h.categoryClient().SeedDefaultCategories(ctx, connect.NewRequest(&yasakuv1.SeedDefaultCategoriesRequest{
		Confirm: true,
	}))
	require.NoError(t, err)

	tc := h.txClient()
	_, err = tc.RecordIncome(ctx, connect.NewRequest(&yasakuv1.RecordIncomeRequest{
		Wallet:  "BCA",
		Amount:  &yasakuv1.Money{Amount: "5000000"},
		Note:    "gaji",
		Confirm: true,
	}))
	require.NoError(t, err)
	_, err = tc.RecordExpense(ctx, connect.NewRequest(&yasakuv1.RecordExpenseRequest{
		Wallet:  "BCA",
		Amount:  &yasakuv1.Money{Amount: "125000"},
		Note:    "makan",
		Confirm: true,
	}))
	require.NoError(t, err)

	rep, err := h.reportClient().PeriodReport(ctx, connect.NewRequest(&yasakuv1.PeriodReportRequest{}))
	require.NoError(t, err)
	require.Equal(t, "5000000", rep.Msg.GetIncome().GetAmount())
	require.Equal(t, "125000", rep.Msg.GetExpense().GetAmount())
	require.Equal(t, int32(2), rep.Msg.GetTxCount())
	require.NotEmpty(t, rep.Msg.GetWallets())
}

func TestPeriodReport_ReturnsTheSignedAdjustmentsNet(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "250000"})

	_, err := h.walletClient().AdjustBalance(ctx, connect.NewRequest(&yasakuv1.AdjustBalanceRequest{
		Wallet:        "BCA",
		TargetBalance: &yasakuv1.Money{Amount: "200000"},
		Confirm:       true,
	}))
	require.NoError(t, err)

	rep, err := h.reportClient().PeriodReport(ctx, connect.NewRequest(&yasakuv1.PeriodReportRequest{}))
	require.NoError(t, err)
	require.Equal(t, "-50000", rep.Msg.GetAdjustments().GetAmount(), "the opening balance is not a balance fix")
	require.Equal(t, "0", rep.Msg.GetExpense().GetAmount(), "an adjustment out is never expense")
	require.Equal(t, "250000", rep.Msg.GetOpenings().GetAmount(), "the opening balance is a starting balance")
	require.Equal(t, "0", rep.Msg.GetIncome().GetAmount(), "an opening balance is never income")
}

func TestPeriodSnapshots_CarryTheSignedAdjustmentsNet(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "250000"})
	_, err := h.walletClient().AdjustBalance(ctx, connect.NewRequest(&yasakuv1.AdjustBalanceRequest{
		Wallet:        "BCA",
		TargetBalance: &yasakuv1.Money{Amount: "200000"},
		Confirm:       true,
	}))
	require.NoError(t, err)
	pc := h.periodClient()

	cur, err := pc.GetCurrentPeriod(ctx, connect.NewRequest(&yasakuv1.GetCurrentPeriodRequest{}))
	require.NoError(t, err)
	require.Equal(t, "-50000", cur.Msg.GetRunning().GetAdjustments().GetAmount(), "current_period")
	require.Equal(t, "250000", cur.Msg.GetRunning().GetOpenings().GetAmount(), "current_period openings")

	preview, err := pc.PreviewClose(ctx, connect.NewRequest(&yasakuv1.PreviewCloseRequest{}))
	require.NoError(t, err)
	require.Equal(t, "-50000", preview.Msg.GetSnapshot().GetAdjustments().GetAmount(), "preview_close")
	require.Equal(t, "250000", preview.Msg.GetSnapshot().GetOpenings().GetAmount(), "preview_close openings")

	closed, err := pc.ClosePeriod(ctx, connect.NewRequest(&yasakuv1.ClosePeriodRequest{Confirm: true}))
	require.NoError(t, err)
	periodID := closed.Msg.GetResult().GetId()

	list, err := pc.ListPeriods(ctx, connect.NewRequest(&yasakuv1.ListPeriodsRequest{}))
	require.NoError(t, err)
	var stored *yasakuv1.Snapshot
	for _, p := range list.Msg.GetPeriods() {
		if p.GetId() == periodID {
			stored = p.GetSnapshot()
		}
	}
	require.Equal(t, "-50000", stored.GetAdjustments().GetAmount(), "list_periods")
	require.Equal(t, "250000", stored.GetOpenings().GetAmount(), "list_periods openings")
}

func TestPeriodField_RefusesANameAndOffersIDs(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "100000"})

	resp, err := h.periodClient().ReopenPeriod(ctx, connect.NewRequest(&yasakuv1.ReopenPeriodRequest{
		Period: "Sep 2026",
	}))
	require.NoError(t, err)
	nd := resp.Msg.GetNeeds()
	require.NotNil(t, nd)
	require.Equal(t, "period", nd.GetNeeds()[0].GetField())
	require.NotEmpty(t, nd.GetNeeds()[0].GetCandidates())
	for _, c := range nd.GetNeeds()[0].GetCandidates() {
		require.NoError(t, uuid.Validate(c), "candidates must be period ids")
	}
}

func TestAdjustBalance_NoOpWritesNothingAndReturnsNoResult(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "250000"})
	wc := h.walletClient()

	preview, err := wc.AdjustBalance(ctx, connect.NewRequest(&yasakuv1.AdjustBalanceRequest{
		Wallet:        "BCA",
		TargetBalance: &yasakuv1.Money{Amount: "250000"},
	}))
	require.NoError(t, err)
	require.Nil(t, preview.Msg.GetPreview())
	require.Nil(t, preview.Msg.GetResult())
	require.NotEmpty(t, preview.Msg.GetWarning())

	confirmed, err := wc.AdjustBalance(ctx, connect.NewRequest(&yasakuv1.AdjustBalanceRequest{
		Wallet:        "BCA",
		TargetBalance: &yasakuv1.Money{Amount: "250000"},
		Confirm:       true,
	}))
	require.NoError(t, err)
	require.Nil(t, confirmed.Msg.GetResult())

	txs, err := h.txClient().ListTransactions(ctx, connect.NewRequest(&yasakuv1.ListTransactionsRequest{}))
	require.NoError(t, err)
	require.Len(t, txs.Msg.GetTransactions(), 1, "only the opening transaction should exist")
}

func TestAdjustBalance_PreviewCarriesNoIDThenConfirmWrites(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "250000"})
	wc := h.walletClient()

	preview, err := wc.AdjustBalance(ctx, connect.NewRequest(&yasakuv1.AdjustBalanceRequest{
		Wallet:        "BCA",
		TargetBalance: &yasakuv1.Money{Amount: "200000"},
		Date:          "2026-09-16",
	}))
	require.NoError(t, err)
	require.NotNil(t, preview.Msg.GetPreview())
	require.Equal(t, "adjustment_out", preview.Msg.GetPreview().GetKind())
	require.Equal(t, "50000", preview.Msg.GetPreview().GetAmount().GetAmount())
	require.Empty(t, preview.Msg.GetPreview().GetId(), "a preview never carries an id")
	require.Nil(t, preview.Msg.GetPreview().GetCreatedAt(), "a preview never carries timestamps of its own")

	confirmed, err := wc.AdjustBalance(ctx, connect.NewRequest(&yasakuv1.AdjustBalanceRequest{
		Wallet:        "BCA",
		TargetBalance: &yasakuv1.Money{Amount: "200000"},
		Confirm:       true,
	}))
	require.NoError(t, err)
	require.NotEmpty(t, confirmed.Msg.GetResult().GetId())

	list, err := wc.ListWallets(ctx, connect.NewRequest(&yasakuv1.ListWalletsRequest{}))
	require.NoError(t, err)
	require.Equal(t, "200000", list.Msg.GetWallets()[0].GetBalance().GetAmount())
}

// The 6/24 clamp itself is asserted in TestClampCashflowPeriods; this covers the wiring only.
func TestCashflowReport_ReturnsOnePointPerPeriod(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "100000"})
	_, err := h.txClient().RecordIncome(ctx, connect.NewRequest(&yasakuv1.RecordIncomeRequest{
		Wallet: "BCA", Amount: &yasakuv1.Money{Amount: "250000"}, Note: "gaji", Confirm: true,
	}))
	require.NoError(t, err)

	periods, err := h.periodClient().ListPeriods(ctx, connect.NewRequest(&yasakuv1.ListPeriodsRequest{}))
	require.NoError(t, err)
	require.Len(t, periods.Msg.GetPeriods(), 1)

	resp, err := h.reportClient().CashflowReport(ctx, connect.NewRequest(&yasakuv1.CashflowReportRequest{}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetPoints(), 1)
	require.Equal(t, periods.Msg.GetPeriods()[0].GetId(), resp.Msg.GetPoints()[0].GetPeriod().GetId())
	require.Equal(t, "250000", resp.Msg.GetPoints()[0].GetIncome().GetAmount())
}

func TestRecordExpense_PreviewCarriesNoIDAndSuggestsACategory(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
	_, err := h.categoryClient().SeedDefaultCategories(ctx, connect.NewRequest(&yasakuv1.SeedDefaultCategoriesRequest{Confirm: true}))
	require.NoError(t, err)

	tc := h.txClient()
	_, err = tc.RecordExpense(ctx, connect.NewRequest(&yasakuv1.RecordExpenseRequest{
		Wallet: "BCA", Amount: &yasakuv1.Money{Amount: "30000"},
		Category: "Food", Note: "kopi", Confirm: true,
	}))
	require.NoError(t, err)

	preview, err := tc.RecordExpense(ctx, connect.NewRequest(&yasakuv1.RecordExpenseRequest{
		Wallet: "BCA", Amount: &yasakuv1.Money{Amount: "30000"}, Note: "kopi",
	}))
	require.NoError(t, err)
	require.NotNil(t, preview.Msg.GetPreview())
	require.Empty(t, preview.Msg.GetPreview().GetId())
	require.Nil(t, preview.Msg.GetPreview().GetCreatedAt())
	require.NotEmpty(t, preview.Msg.GetPreview().GetPeriodId())
	require.Contains(t, preview.Msg.GetWarning(), "category suggested: Food")
	require.Nil(t, preview.Msg.GetPreview().GetCategory(), "a suggestion is advisory, never applied")

	// Confirming without naming the category must not silently apply the suggestion.
	confirmed, err := tc.RecordExpense(ctx, connect.NewRequest(&yasakuv1.RecordExpenseRequest{
		Wallet: "BCA", Amount: &yasakuv1.Money{Amount: "30000"}, Note: "kopi", Confirm: true,
	}))
	require.NoError(t, err)
	require.Nil(t, confirmed.Msg.GetResult().GetCategory())
}

func TestSeedDefaultCategories_PreviewCountMatchesInserted(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	cc := h.categoryClient()

	preview, err := cc.SeedDefaultCategories(ctx, connect.NewRequest(&yasakuv1.SeedDefaultCategoriesRequest{}))
	require.NoError(t, err)
	require.Equal(t, int32(20), preview.Msg.GetPreviewCount())

	list, err := cc.ListCategories(ctx, connect.NewRequest(&yasakuv1.ListCategoriesRequest{}))
	require.NoError(t, err)
	require.Empty(t, list.Msg.GetCategories(), "a preview must insert nothing")

	confirmed, err := cc.SeedDefaultCategories(ctx, connect.NewRequest(&yasakuv1.SeedDefaultCategoriesRequest{Confirm: true}))
	require.NoError(t, err)
	require.Equal(t, preview.Msg.GetPreviewCount(), confirmed.Msg.GetInserted())

	again, err := cc.SeedDefaultCategories(ctx, connect.NewRequest(&yasakuv1.SeedDefaultCategoriesRequest{}))
	require.NoError(t, err)
	require.Equal(t, int32(0), again.Msg.GetPreviewCount(), "seeding is idempotent")
}

func TestCreateCategory_UnacceptedIconComesBackAsNeeds(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()

	resp, err := h.categoryClient().CreateCategory(ctx, connect.NewRequest(&yasakuv1.CreateCategoryRequest{
		Name: "Kopi", Kind: "expense", Icon: "rocket", Confirm: true,
	}))
	require.NoError(t, err)
	nd := resp.Msg.GetNeeds()
	require.NotNil(t, nd)
	require.Equal(t, "icon", nd.GetNeeds()[0].GetField())
	require.Contains(t, nd.GetNeeds()[0].GetCandidates(), "utensils")

	list, err := h.categoryClient().ListCategories(ctx, connect.NewRequest(&yasakuv1.ListCategoriesRequest{}))
	require.NoError(t, err)
	require.Empty(t, list.Msg.GetCategories())
}

func TestListProjects_ReturnsEveryAddressablePair(t *testing.T) {
	h := newYasakuHarness(t)
	resp, err := h.workspaceClient().ListProjects(t.Context(), connect.NewRequest(&yasakuv1.ListProjectsRequest{}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetProjects(), 1)
	require.Equal(t, "acme", resp.Msg.GetProjects()[0].GetOrg())
	require.Equal(t, "main", resp.Msg.GetProjects()[0].GetProject())
}

func TestRecordTransfer_PreviewThenConfirmMovesMoney(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
	h.createWallet(ctx, "Dompet", nil)
	tc := h.txClient()

	preview, err := tc.RecordTransfer(ctx, connect.NewRequest(&yasakuv1.RecordTransferRequest{
		FromWallet: "BCA", ToWallet: "Dompet", Amount: &yasakuv1.Money{Amount: "200000"},
	}))
	require.NoError(t, err)
	require.Equal(t, "BCA", preview.Msg.GetPreview().GetWallet().GetName())
	require.Equal(t, "Dompet", preview.Msg.GetPreview().GetToWallet().GetName())
	require.Empty(t, preview.Msg.GetPreview().GetId())

	_, err = tc.RecordTransfer(ctx, connect.NewRequest(&yasakuv1.RecordTransferRequest{
		FromWallet: "BCA", ToWallet: "Dompet", Amount: &yasakuv1.Money{Amount: "200000"}, Confirm: true,
	}))
	require.NoError(t, err)

	list, err := h.walletClient().ListWallets(ctx, connect.NewRequest(&yasakuv1.ListWalletsRequest{}))
	require.NoError(t, err)
	byName := map[string]string{}
	for _, w := range list.Msg.GetWallets() {
		byName[w.GetName()] = w.GetBalance().GetAmount()
	}
	require.Equal(t, "800000", byName["BCA"])
	require.Equal(t, "200000", byName["Dompet"])
}

func TestRecordBatch_PreviewWritesNothingAndReportsPerItemOutcomes(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
	tc := h.txClient()

	items := []*yasakuv1.BatchItem{
		{Kind: "expense", Wallet: "BCA", Amount: &yasakuv1.Money{Amount: "15000"}, Note: "parkir"},
		{Kind: "expense", Wallet: "no-such-wallet", Amount: &yasakuv1.Money{Amount: "15000"}},
	}
	preview, err := tc.RecordBatch(ctx, connect.NewRequest(&yasakuv1.RecordBatchRequest{Items: items}))
	require.NoError(t, err)
	require.Len(t, preview.Msg.GetPreview(), 2)
	require.NotNil(t, preview.Msg.GetPreview()[0].GetTransaction())
	require.Empty(t, preview.Msg.GetPreview()[0].GetTransaction().GetId())
	require.NotEmpty(t, preview.Msg.GetPreview()[1].GetErrorCode(), "an unresolvable item is reported, not fatal")

	before, err := tc.ListTransactions(ctx, connect.NewRequest(&yasakuv1.ListTransactionsRequest{}))
	require.NoError(t, err)
	require.Len(t, before.Msg.GetTransactions(), 1)

	confirmed, err := tc.RecordBatch(ctx, connect.NewRequest(&yasakuv1.RecordBatchRequest{Items: items, Confirm: true}))
	require.NoError(t, err)
	require.Len(t, confirmed.Msg.GetResults(), 2)
	require.NotEmpty(t, confirmed.Msg.GetResults()[0].GetTransaction().GetId())
	require.NotEmpty(t, confirmed.Msg.GetResults()[1].GetErrorCode())

	after, err := tc.ListTransactions(ctx, connect.NewRequest(&yasakuv1.ListTransactionsRequest{}))
	require.NoError(t, err)
	require.Len(t, after.Msg.GetTransactions(), 2, "only the resolvable item is recorded")
}

func TestRecordBatch_RefusesMoreThanMaxItems(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
	tc := h.txClient()

	item := &yasakuv1.BatchItem{Kind: "expense", Wallet: "BCA", Amount: &yasakuv1.Money{Amount: "1000"}}
	items := make([]*yasakuv1.BatchItem, transaction.MaxBatchItems+1)
	for i := range items {
		items[i] = item
	}
	_, err := tc.RecordBatch(ctx, connect.NewRequest(&yasakuv1.RecordBatchRequest{Items: items, Confirm: true}))
	require.Equal(t, connect.CodeInvalidArgument, connectCode(err))
	require.Equal(t, apperror.CodeTransactionBatchTooLarge, appErrorDetail(t, err).GetCode())

	list, err := tc.ListTransactions(ctx, connect.NewRequest(&yasakuv1.ListTransactionsRequest{}))
	require.NoError(t, err)
	require.Len(t, list.Msg.GetTransactions(), 1, "an over-cap batch records nothing")

	preview, err := tc.RecordBatch(ctx, connect.NewRequest(&yasakuv1.RecordBatchRequest{Items: items[:transaction.MaxBatchItems]}))
	require.NoError(t, err)
	require.Len(t, preview.Msg.GetPreview(), transaction.MaxBatchItems)
}

func TestReviseAndDeleteTransaction_PreviewsKeepTheStoredID(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
	tc := h.txClient()

	created, err := tc.RecordExpense(ctx, connect.NewRequest(&yasakuv1.RecordExpenseRequest{
		Wallet: "BCA", Amount: &yasakuv1.Money{Amount: "15000"}, Note: "parkir", Confirm: true,
	}))
	require.NoError(t, err)
	id := created.Msg.GetResult().GetId()

	note := "parkir motor"
	revisePreview, err := tc.ReviseTransaction(ctx, connect.NewRequest(&yasakuv1.ReviseTransactionRequest{
		Id: id, Note: &note,
	}))
	require.NoError(t, err)
	require.Equal(t, id, revisePreview.Msg.GetPreview().GetId(), "a revise preview keeps the stored id")
	require.Equal(t, note, revisePreview.Msg.GetPreview().GetNote())

	revised, err := tc.ReviseTransaction(ctx, connect.NewRequest(&yasakuv1.ReviseTransactionRequest{
		Id: id, Note: &note, Amount: &yasakuv1.Money{Amount: "17000"}, Confirm: true,
	}))
	require.NoError(t, err)
	require.Equal(t, "17000", revised.Msg.GetResult().GetAmount().GetAmount())

	deletePreview, err := tc.DeleteTransaction(ctx, connect.NewRequest(&yasakuv1.DeleteTransactionRequest{Id: id}))
	require.NoError(t, err)
	require.Equal(t, id, deletePreview.Msg.GetPreview().GetId())

	still, err := tc.ListTransactions(ctx, connect.NewRequest(&yasakuv1.ListTransactionsRequest{}))
	require.NoError(t, err)
	require.Len(t, still.Msg.GetTransactions(), 2, "a delete preview removes nothing")

	_, err = tc.DeleteTransaction(ctx, connect.NewRequest(&yasakuv1.DeleteTransactionRequest{Id: id, Confirm: true}))
	require.NoError(t, err)
	after, err := tc.ListTransactions(ctx, connect.NewRequest(&yasakuv1.ListTransactionsRequest{}))
	require.NoError(t, err)
	require.Len(t, after.Msg.GetTransactions(), 1)
}

func TestReviseTransaction_EmptyPeriodKeepsThePeriod(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
	tc := h.txClient()

	created, err := tc.RecordExpense(ctx, connect.NewRequest(&yasakuv1.RecordExpenseRequest{
		Wallet: "BCA", Amount: &yasakuv1.Money{Amount: "15000"}, Note: "geprek", Confirm: true,
	}))
	require.NoError(t, err)
	period := created.Msg.GetResult().GetPeriodId()
	require.NotEmpty(t, period)

	note, empty := "ayam geprek", ""
	revised, err := tc.ReviseTransaction(ctx, connect.NewRequest(&yasakuv1.ReviseTransactionRequest{
		Id: created.Msg.GetResult().GetId(), Note: &note, Period: &empty, Confirm: true,
	}))
	require.NoError(t, err)
	require.Equal(t, period, revised.Msg.GetResult().GetPeriodId())
}

func TestSearchTransactions_MatchesNoteWithinAnInclusiveRange(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
	tc := h.txClient()

	_, err := tc.RecordExpense(ctx, connect.NewRequest(&yasakuv1.RecordExpenseRequest{
		Wallet: "BCA", Amount: &yasakuv1.Money{Amount: "15000"},
		Note: "parkir motor", OccurredAt: "2026-09-10", Confirm: true,
	}))
	require.NoError(t, err)

	hit, err := tc.SearchTransactions(ctx, connect.NewRequest(&yasakuv1.SearchTransactionsRequest{
		Query: "PARKIR", From: "2026-09-10", To: "2026-09-10",
	}))
	require.NoError(t, err)
	require.Len(t, hit.Msg.GetTransactions(), 1, "both range ends are inclusive")
	require.Equal(t, "15000", hit.Msg.GetTotalOut().GetAmount())

	miss, err := tc.SearchTransactions(ctx, connect.NewRequest(&yasakuv1.SearchTransactionsRequest{
		Query: "parkir", From: "2026-09-11",
	}))
	require.NoError(t, err)
	require.Empty(t, miss.Msg.GetTransactions())
}

func TestGetSettings_AndUpdateSettings(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	lc := yasakuv1connect.NewLedgerServiceClient(http.DefaultClient, h.base(), h.opts()...)

	got, err := lc.GetSettings(ctx, connect.NewRequest(&yasakuv1.GetSettingsRequest{}))
	require.NoError(t, err)
	require.Equal(t, "Asia/Jakarta", got.Msg.GetSettings().GetTimezone())
	require.Equal(t, "IDR", got.Msg.GetSettings().GetCurrency())

	tz, day := "Asia/Makassar", int32(25)
	updated, err := lc.UpdateSettings(ctx, connect.NewRequest(&yasakuv1.UpdateSettingsRequest{
		Timezone: &tz, PeriodStartDay: &day,
	}))
	require.NoError(t, err)
	require.Equal(t, "Asia/Makassar", updated.Msg.GetSettings().GetTimezone())
	require.Equal(t, int32(25), updated.Msg.GetSettings().GetPeriodStartDay())
}

func TestGetWallet_AndWalletTotals(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
	wc := h.walletClient()

	got, err := wc.GetWallet(ctx, connect.NewRequest(&yasakuv1.GetWalletRequest{Wallet: "BCA"}))
	require.NoError(t, err)
	require.Equal(t, "1000000", got.Msg.GetWallet().GetBalance().GetAmount())
	require.Len(t, got.Msg.GetRecent(), 1)

	totals, err := wc.WalletTotals(ctx, connect.NewRequest(&yasakuv1.WalletTotalsRequest{}))
	require.NoError(t, err)
	require.Equal(t, "1000000", totals.Msg.GetSpendableTotal().GetAmount())
	require.NotNil(t, totals.Msg.GetPeriod())
	require.Len(t, totals.Msg.GetWallets(), 1)
}

func TestWalletTotals_LeavesOutArchivedAndExcludedWallets(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	wc := h.walletClient()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
	h.createWallet(ctx, "Old", &yasakuv1.Money{Amount: "12875000"})
	exclude := true
	_, err := wc.CreateWallet(ctx, connect.NewRequest(&yasakuv1.CreateWalletRequest{
		Name: "Saving", Kind: "savings", ExcludeFromTotal: &exclude,
		OpeningBalance: &yasakuv1.Money{Amount: "300000"}, Confirm: true,
	}))
	require.NoError(t, err)
	_, err = wc.ArchiveWallet(ctx, connect.NewRequest(&yasakuv1.ArchiveWalletRequest{Wallet: "Old", Confirm: true}))
	require.NoError(t, err)

	totals, err := wc.WalletTotals(ctx, connect.NewRequest(&yasakuv1.WalletTotalsRequest{}))
	require.NoError(t, err)
	require.Equal(t, "1000000", totals.Msg.GetSpendableTotal().GetAmount())
	require.Equal(t, "1300000", totals.Msg.GetTotal().GetAmount())
	names := make([]string, 0, len(totals.Msg.GetWallets()))
	for _, l := range totals.Msg.GetWallets() {
		names = append(names, l.GetWallet().GetName())
	}
	require.ElementsMatch(t, []string{"BCA", "Saving"}, names, "an archived wallet has no line")
}

func TestCreateWallet_OpeningBalanceMovesOutOfAPeriodClosedToday(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	wc := h.walletClient()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})

	now, err := h.workspaceClient().Now(ctx, connect.NewRequest(&yasakuv1.NowRequest{}))
	require.NoError(t, err)
	today, err := civil.ParseDate(now.Msg.GetToday())
	require.NoError(t, err)
	_, err = h.periodClient().ClosePeriod(ctx, connect.NewRequest(&yasakuv1.ClosePeriodRequest{
		EndDate: today.String(), Confirm: true,
	}))
	require.NoError(t, err)
	tomorrow := today.AddDays(1).String()

	req := &yasakuv1.CreateWalletRequest{Name: "Jago", Kind: "bank", OpeningBalance: &yasakuv1.Money{Amount: "250000"}}
	preview, err := wc.CreateWallet(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	require.Contains(t, preview.Msg.GetWarning(), tomorrow, "the preview says where the opening balance would land")

	req.Confirm = true
	created, err := wc.CreateWallet(ctx, connect.NewRequest(req))
	require.NoError(t, err, "a closed period must not block creating the wallet")
	require.NotNil(t, created.Msg.GetResult())
	require.Equal(t, "250000", created.Msg.GetResult().GetBalance().GetAmount())
	require.Contains(t, created.Msg.GetWarning(), tomorrow)

	walletID := created.Msg.GetResult().GetId()
	txs, err := h.txClient().ListTransactions(ctx, connect.NewRequest(&yasakuv1.ListTransactionsRequest{Wallet: walletID}))
	require.NoError(t, err)
	require.Len(t, txs.Msg.GetTransactions(), 1)
	opening := txs.Msg.GetTransactions()[0]
	require.Equal(t, "opening", opening.GetKind())
	require.Equal(t, tomorrow, opening.GetDate(), "dated the start of the next open period")
}

var (
	consoleWalletsTotalRe = regexp.MustCompile(`stat-value[^>]*>([^<]+)<`)
	nonDigitRe            = regexp.MustCompile(`[^0-9]`)
)

func (h *yasakuHarness) consoleGet(path string) string {
	h.t.Helper()
	if h.boot.CompleteOnboarding != nil {
		h.boot.CompleteOnboarding(context.Background())
	}
	sid, err := web.NewSID()
	require.NoError(h.t, err)
	p := session.Principal{UserID: h.user.ID, Email: h.user.Email, ActiveOrgID: h.org.ID, ActiveProjectID: h.project.ID, IssuedAt: time.Now().UTC()}
	require.NoError(h.t, h.boot.Platform.Sessions.Save(context.Background(), sid, p, time.Now().Add(time.Hour)))
	r := httptest.NewRequest(http.MethodGet, "/orgs/"+h.org.Slug+"/projects/"+h.project.Slug+path, nil)
	r.AddCookie(&http.Cookie{Name: web.SessionCookieName, Value: web.SignCookie(web.DeriveKey(h.boot.Platform.StateSecret, web.PurposeSession), sid)})
	rec := httptest.NewRecorder()
	h.boot.Web.ServeHTTP(rec, r)
	require.Equal(h.t, http.StatusOK, rec.Code, "GET %s -> %s", path, rec.Header().Get("Location"))
	return rec.Body.String()
}

func consoleAmount(t *testing.T, re *regexp.Regexp, body string) string {
	t.Helper()
	m := re.FindStringSubmatch(body)
	require.Len(t, m, 2, "no match for %s", re)
	return nonDigitRe.ReplaceAllString(m[1], "")
}

func (h *yasakuHarness) assertEveryHeadlineAgrees(spendable, total string) {
	h.t.Helper()
	ctx := h.t.Context()
	rpc, err := h.walletClient().WalletTotals(ctx, connect.NewRequest(&yasakuv1.WalletTotalsRequest{}))
	require.NoError(h.t, err)
	require.Equal(h.t, spendable, rpc.Msg.GetSpendableTotal().GetAmount(), "WalletTotals spendable")
	require.Equal(h.t, total, rpc.Msg.GetTotal().GetAmount(), "WalletTotals total")
	require.Equal(h.t, string(money.IDR), rpc.Msg.GetSpendableTotal().GetCurrency())

	wallets := h.consoleGet("/wallets")
	require.Equal(h.t, spendable, consoleAmount(h.t, consoleWalletsTotalRe, wallets), "Wallets page total")
}

func TestHeadline_WalletsPageOverviewAndWalletTotalsAgree(t *testing.T) {
	t.Run("a mixed set", func(t *testing.T) {
		h := newYasakuHarness(t)
		ctx := t.Context()
		wc := h.walletClient()
		h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
		h.createWallet(ctx, "Old", &yasakuv1.Money{Amount: "12875000"})
		exclude := true
		_, err := wc.CreateWallet(ctx, connect.NewRequest(&yasakuv1.CreateWalletRequest{
			Name: "Saving", Kind: "savings", ExcludeFromTotal: &exclude,
			OpeningBalance: &yasakuv1.Money{Amount: "300000"}, Confirm: true,
		}))
		require.NoError(t, err)
		_, err = wc.CreateWallet(ctx, connect.NewRequest(&yasakuv1.CreateWalletRequest{
			Name: "Payoneer", Kind: "bank", Currency: "USD",
			OpeningBalance: &yasakuv1.Money{Amount: "50", Currency: "USD"}, Confirm: true,
		}))
		require.NoError(t, err)
		_, err = wc.ArchiveWallet(ctx, connect.NewRequest(&yasakuv1.ArchiveWalletRequest{Wallet: "Old", Confirm: true}))
		require.NoError(t, err)

		h.assertEveryHeadlineAgrees("1000000", "1300000")
	})

	t.Run("only a foreign-currency wallet headlines zero in the ledger currency", func(t *testing.T) {
		h := newYasakuHarness(t)
		_, err := h.walletClient().CreateWallet(t.Context(), connect.NewRequest(&yasakuv1.CreateWalletRequest{
			Name: "Payoneer", Kind: "bank", Currency: "USD",
			OpeningBalance: &yasakuv1.Money{Amount: "50", Currency: "USD"}, Confirm: true,
		}))
		require.NoError(t, err)

		h.assertEveryHeadlineAgrees("0", "0")
	})
}

func TestClosedPeriod_ArchivingAWalletAfterTheCloseChangesNeitherItsSnapshotNorItsReport(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
	h.createWallet(ctx, "Old", &yasakuv1.Money{Amount: "250000"})
	pc := h.periodClient()

	closed, err := pc.ClosePeriod(ctx, connect.NewRequest(&yasakuv1.ClosePeriodRequest{Confirm: true}))
	require.NoError(t, err)
	periodID := closed.Msg.GetResult().GetId()
	frozen := closed.Msg.GetResult().GetSnapshot()
	require.Len(t, frozen.GetWallets(), 2)

	_, err = h.walletClient().ArchiveWallet(ctx, connect.NewRequest(&yasakuv1.ArchiveWalletRequest{Wallet: "Old", Confirm: true}))
	require.NoError(t, err)

	list, err := pc.ListPeriods(ctx, connect.NewRequest(&yasakuv1.ListPeriodsRequest{}))
	require.NoError(t, err)
	var stored *yasakuv1.Snapshot
	for _, p := range list.Msg.GetPeriods() {
		if p.GetId() == periodID {
			stored = p.GetSnapshot()
		}
	}
	require.NotNil(t, stored)
	require.True(t, proto.Equal(frozen, stored), "the stored snapshot must never change after close")

	rep, err := h.reportClient().PeriodReport(ctx, connect.NewRequest(&yasakuv1.PeriodReportRequest{Period: periodID}))
	require.NoError(t, err)
	closings := map[string]string{}
	for _, l := range rep.Msg.GetWallets() {
		closings[l.GetWallet().GetName()] = l.GetClosing().GetAmount()
	}
	want := map[string]string{}
	for _, w := range frozen.GetWallets() {
		want[w.GetWallet().GetName()] = w.GetClosing().GetAmount()
	}
	require.Equal(t, want, closings, "re-deriving the closed period must give its snapshot back")

	totals, err := h.walletClient().WalletTotals(ctx, connect.NewRequest(&yasakuv1.WalletTotalsRequest{}))
	require.NoError(t, err)
	require.Equal(t, "1000000", totals.Msg.GetSpendableTotal().GetAmount(), "current totals drop the archived wallet at once")
}

func TestCreateWallet_OpeningBalanceInAnOpenPeriodCarriesNoWarning(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	resp, err := h.walletClient().CreateWallet(ctx, connect.NewRequest(&yasakuv1.CreateWalletRequest{
		Name: "BCA", Kind: "bank", OpeningBalance: &yasakuv1.Money{Amount: "1000000"}, Confirm: true,
	}))
	require.NoError(t, err)
	require.Empty(t, resp.Msg.GetWarning())
}

func TestUpdateWallet_RejectedRenameLeavesTheOtherFieldsUnchanged(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", nil)
	wc := h.walletClient()

	blank, provider, exclude := "   ", "Bank Central Asia", true
	_, err := wc.UpdateWallet(ctx, connect.NewRequest(&yasakuv1.UpdateWalletRequest{
		Wallet:           "BCA",
		Name:             &blank,
		Provider:         &provider,
		ExcludeFromTotal: &exclude,
		Confirm:          true,
	}))
	require.Error(t, err, "a blank name must be refused")

	got, err := wc.GetWallet(ctx, connect.NewRequest(&yasakuv1.GetWalletRequest{Wallet: "BCA"}))
	require.NoError(t, err)
	require.Equal(t, "BCA", got.Msg.GetWallet().GetName())
	require.Empty(t, got.Msg.GetWallet().GetProvider(), "a refused rename must not half-commit the provider")
	require.False(t, got.Msg.GetWallet().GetExcludeFromTotal(), "a refused rename must not half-commit exclude_from_total")
}

func TestUpdateWallet_CollidingRenameLeavesTheOtherFieldsUnchanged(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", nil)
	h.createWallet(ctx, "Mandiri", nil)
	wc := h.walletClient()

	taken, provider := "mandiri", "Bank Central Asia"
	_, err := wc.UpdateWallet(ctx, connect.NewRequest(&yasakuv1.UpdateWalletRequest{
		Wallet: "BCA", Name: &taken, Provider: &provider, Confirm: true,
	}))
	require.Error(t, err, "a name another active wallet holds must be refused")

	got, err := wc.GetWallet(ctx, connect.NewRequest(&yasakuv1.GetWalletRequest{Wallet: "BCA"}))
	require.NoError(t, err)
	require.Equal(t, "BCA", got.Msg.GetWallet().GetName())
	require.Empty(t, got.Msg.GetWallet().GetProvider())
}

func TestUpdateWallet_AcceptedRenameAppliesEveryField(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", nil)
	wc := h.walletClient()

	name, provider, kind, exclude := "BCA Utama", "Bank Central Asia", "savings", true
	resp, err := wc.UpdateWallet(ctx, connect.NewRequest(&yasakuv1.UpdateWalletRequest{
		Wallet: "BCA", Name: &name, Provider: &provider, Kind: &kind, ExcludeFromTotal: &exclude,
		Confirm: true,
	}))
	require.NoError(t, err)
	require.Equal(t, "BCA Utama", resp.Msg.GetResult().GetName())
	require.Equal(t, "savings", resp.Msg.GetResult().GetKind())
	require.Equal(t, provider, resp.Msg.GetResult().GetProvider())
	require.True(t, resp.Msg.GetResult().GetExcludeFromTotal())
}

func TestResolveCategoryAnyKind_NameHeldByBothKindsIsAmbiguous(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	cc := h.categoryClient()

	for _, kind := range []string{"expense", "income"} {
		_, err := cc.CreateCategory(ctx, connect.NewRequest(&yasakuv1.CreateCategoryRequest{
			Name: "Bonus", Kind: kind, Confirm: true,
		}))
		require.NoError(t, err)
	}

	_, err := cc.RenameCategory(ctx, connect.NewRequest(&yasakuv1.RenameCategoryRequest{
		Category: "Bonus", Name: "Bonus Tahunan",
	}))
	require.Error(t, err, "a name held by both kinds must never silently resolve to expense")
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	require.Contains(t, err.Error(), "matches more than one category")

	list, err := cc.ListCategories(ctx, connect.NewRequest(&yasakuv1.ListCategoriesRequest{}))
	require.NoError(t, err)
	for _, c := range list.Msg.GetCategories() {
		require.Equal(t, "Bonus", c.GetName(), "nothing may have been renamed")
	}
}

func TestResolveCategoryAnyKind_AmbiguousExpenseIsNotDiscardedForASoleIncomeMatch(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	cc := h.categoryClient()

	seed := []struct{ name, kind string }{
		{"Kopi Pagi", "expense"},
		{"Kopi Sore", "expense"},
		{"Kopi Bonus", "income"},
	}
	for _, c := range seed {
		_, err := cc.CreateCategory(ctx, connect.NewRequest(&yasakuv1.CreateCategoryRequest{
			Name: c.name, Kind: c.kind, Confirm: true,
		}))
		require.NoError(t, err)
	}

	_, err := cc.ArchiveCategory(ctx, connect.NewRequest(&yasakuv1.ArchiveCategoryRequest{Category: "kopi"}))
	require.Error(t, err, "an ambiguous expense match must not fall through to the sole income match")
	require.Contains(t, err.Error(), "matches more than one category")
	require.Contains(t, err.Error(), "Kopi Bonus")
	require.Contains(t, err.Error(), "Kopi Pagi")
	require.Contains(t, err.Error(), "Kopi Sore")

	list, err := cc.ListCategories(ctx, connect.NewRequest(&yasakuv1.ListCategoriesRequest{}))
	require.NoError(t, err)
	require.Len(t, list.Msg.GetCategories(), 3, "nothing may have been archived")
}

func TestUnarchiveWallet_IsReachableByName(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", nil)
	wc := h.walletClient()

	_, err := wc.ArchiveWallet(ctx, connect.NewRequest(&yasakuv1.ArchiveWalletRequest{
		Wallet: "BCA", Confirm: true,
	}))
	require.NoError(t, err)

	restored, err := wc.UnarchiveWallet(ctx, connect.NewRequest(&yasakuv1.UnarchiveWalletRequest{
		Wallet: "BCA",
	}))
	require.NoError(t, err, "an archived wallet must be addressable by name on unarchive")
	require.False(t, restored.Msg.GetWallet().GetArchived())
}

func TestUnarchiveCategory_IsReachableByName(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	cc := h.categoryClient()

	_, err := cc.CreateCategory(ctx, connect.NewRequest(&yasakuv1.CreateCategoryRequest{
		Name: "Kopi", Kind: "expense", Confirm: true,
	}))
	require.NoError(t, err)
	_, err = cc.ArchiveCategory(ctx, connect.NewRequest(&yasakuv1.ArchiveCategoryRequest{Category: "Kopi"}))
	require.NoError(t, err)

	restored, err := cc.UnarchiveCategory(ctx, connect.NewRequest(&yasakuv1.UnarchiveCategoryRequest{
		Category: "Kopi",
	}))
	require.NoError(t, err, "an archived category must be addressable by name on unarchive")
	require.False(t, restored.Msg.GetCategory().GetArchived())
}

func TestReopenPeriod_EmptyPeriodAsksForAClosedOne(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "100000"})
	pc := h.periodClient()

	resp, err := pc.ReopenPeriod(ctx, connect.NewRequest(&yasakuv1.ReopenPeriodRequest{}))
	require.NoError(t, err)
	nd := resp.Msg.GetNeeds()
	require.NotNil(t, nd, "an empty period must not resolve to the current open one")
	require.Equal(t, "period", nd.GetNeeds()[0].GetField())
	require.Empty(t, nd.GetNeeds()[0].GetCandidates(), "no period is closed yet")

	closed, err := pc.ClosePeriod(ctx, connect.NewRequest(&yasakuv1.ClosePeriodRequest{Confirm: true}))
	require.NoError(t, err)

	resp, err = pc.ReopenPeriod(ctx, connect.NewRequest(&yasakuv1.ReopenPeriodRequest{}))
	require.NoError(t, err)
	require.Equal(t, []string{closed.Msg.GetResult().GetId()}, resp.Msg.GetNeeds().GetNeeds()[0].GetCandidates())
}

func TestTransactionDate_IsTheProjectCivilDayOnEveryPath(t *testing.T) {
	h := newYasakuHarness(t)
	ctx := t.Context()
	h.createWallet(ctx, "BCA", &yasakuv1.Money{Amount: "1000000"})
	tc := h.txClient()

	const (
		evening = "2026-09-22T19:30:00Z"
		wibDay  = "2026-09-23"
		utcDay  = "2026-09-22"
	)

	preview, err := tc.RecordExpense(ctx, connect.NewRequest(&yasakuv1.RecordExpenseRequest{
		Wallet: "BCA", Amount: &yasakuv1.Money{Amount: "15000"}, OccurredAt: evening,
	}))
	require.NoError(t, err)
	require.Equal(t, wibDay, preview.Msg.GetPreview().GetDate(), "the preview a user confirms against carries the project day")

	saved, err := tc.RecordExpense(ctx, connect.NewRequest(&yasakuv1.RecordExpenseRequest{
		Wallet: "BCA", Amount: &yasakuv1.Money{Amount: "15000"}, OccurredAt: evening, Confirm: true,
	}))
	require.NoError(t, err)
	require.Equal(t, wibDay, saved.Msg.GetResult().GetDate(), "the receipt must not disagree with the preview")
	require.NotEqual(t, utcDay, saved.Msg.GetResult().GetDate())

	listed, err := tc.ListTransactions(ctx, connect.NewRequest(&yasakuv1.ListTransactionsRequest{}))
	require.NoError(t, err)
	var listedDate string
	for _, tx := range listed.Msg.GetTransactions() {
		if tx.GetId() == saved.Msg.GetResult().GetId() {
			listedDate = tx.GetDate()
		}
	}
	require.Equal(t, wibDay, listedDate)

	batch, err := tc.RecordBatch(ctx, connect.NewRequest(&yasakuv1.RecordBatchRequest{
		Items: []*yasakuv1.BatchItem{{
			Kind: "expense", Wallet: "BCA", Amount: &yasakuv1.Money{Amount: "2000"}, OccurredAt: evening,
		}},
	}))
	require.NoError(t, err)
	require.Len(t, batch.Msg.GetPreview(), 1)
	require.Equal(t, wibDay, batch.Msg.GetPreview()[0].GetTransaction().GetDate())

	adjust, err := h.walletClient().AdjustBalance(ctx, connect.NewRequest(&yasakuv1.AdjustBalanceRequest{
		Wallet: "BCA", TargetBalance: &yasakuv1.Money{Amount: "999000"}, Date: evening,
	}))
	require.NoError(t, err)
	require.Equal(t, wibDay, adjust.Msg.GetPreview().GetDate())

	moved, err := tc.ReviseTransaction(ctx, connect.NewRequest(&yasakuv1.ReviseTransactionRequest{
		Id: saved.Msg.GetResult().GetId(), OccurredAt: proto.String("2026-09-25T10:00:00Z"),
	}))
	require.NoError(t, err)
	require.Equal(t, "2026-09-25", moved.Msg.GetPreview().GetDate(), "a revise preview must not show the day it is moving away from")
}
