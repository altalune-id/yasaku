package boot_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"altalune.id/yasaku/gen/go/yasaku/v1/yasakuv1mcp"
	"altalune.id/yasaku/internal/boot"
	mcpinternal "altalune.id/yasaku/internal/mcp"
	"altalune.id/yasaku/internal/org"
	"altalune.id/yasaku/internal/platform/authn"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/session"
	"altalune.id/yasaku/internal/platform/tenant"
	"altalune.id/yasaku/internal/project"
	"altalune.id/yasaku/internal/testutil/fakes"
	"altalune.id/yasaku/internal/user"
	"altalune.id/yasaku/mailer"
	rootmcp "altalune.id/yasaku/mcp"
)

func TestRunMCP_ActsAsPinnedSystem(t *testing.T) {
	seen := make(chan session.Principal, 1)
	reg := rootmcp.NewRegistry()
	reg.Register(rootmcp.ToolSpec{Name: "probe", Scope: authn.ScopeYasakuRead, Handler: func(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
		seen <- session.PrincipalFrom(ctx)
		return json.RawMessage(`{}`), nil
	}}, nil)
	srv := rootmcp.NewServer(rootmcp.WithRegistry(reg), rootmcp.WithScopes(mcpinternal.ScopesFromContext))
	orgID := uuid.New()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	clientT, serverT := sdkmcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() {
		done <- boot.RunMCPOver(ctx, srv, serverT, session.System(orgID, uuid.Nil, authn.MintableScopes()))
	}()
	cs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "t", Version: "v0"}, nil).Connect(ctx, clientT, nil)
	require.NoError(t, err)

	res, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "probe"})
	require.NoError(t, err)
	require.False(t, res.IsError, "%+v", res.Content)
	got := <-seen
	assert.Equal(t, session.SourceSystem, got.Source)
	assert.Equal(t, orgID, got.ActiveOrgID)
	assert.Equal(t, uuid.Nil, got.UserID)

	require.NoError(t, cs.Close())
	cancel()
	<-done
}

type stdioFixture struct {
	srv    *boot.Server
	owners map[uuid.UUID]uuid.UUID
}

func newStdioFixture(t *testing.T, opts ...boot.Option) *stdioFixture {
	t.Helper()
	cfg := newSmokeCfg(t)
	cfg.Mode = config.ModeCloud
	srv, err := boot.BootServer(context.Background(), cfg, opts...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })
	return &stdioFixture{srv: srv, owners: map[uuid.UUID]uuid.UUID{}}
}

func (f *stdioFixture) org(t *testing.T, slug string) *org.Org {
	t.Helper()
	u, err := f.srv.Users.Create(context.Background(), user.CreateRequest{Email: slug + "@example.com", Name: slug, Source: user.SourceGenesis})
	require.NoError(t, err)
	o, err := f.srv.Orgs.Create(context.Background(), org.CreateRequest{Slug: slug, Name: slug, OwnerID: u.ID})
	require.NoError(t, err)
	f.owners[o.ID] = u.ID
	return o
}

func (f *stdioFixture) project(t *testing.T, o *org.Org, slug string) *project.Project {
	t.Helper()
	ctx := fakes.Owner(context.Background(), tenant.Context{OrgID: o.ID, UserID: f.owners[o.ID]})
	p, err := f.srv.Projects.Create(ctx, o.ID, slug, slug)
	require.NoError(t, err)
	return p
}

func TestStdioPrincipal_Resolution(t *testing.T) {
	t.Run("no org yet", func(t *testing.T) {
		f := newStdioFixture(t)
		_, err := f.srv.StdioPrincipal(t.Context(), "", "")
		require.True(t, boot.IsStdioNoOrgError(err), "got %v", err)
	})

	t.Run("the only org is picked and its only project pinned", func(t *testing.T) {
		f := newStdioFixture(t)
		o := f.org(t, "acme")
		home := f.project(t, o, "home")
		p, err := f.srv.StdioPrincipal(t.Context(), "", "")
		require.NoError(t, err)
		assert.Equal(t, session.SourceSystem, p.Source)
		assert.Equal(t, o.ID, p.ActiveOrgID)
		assert.Equal(t, home.ID, p.ActiveProjectID)
		assert.ElementsMatch(t, authn.MintableScopes(), p.Scopes)
	})

	t.Run("several orgs ask for one, slugs sorted", func(t *testing.T) {
		f := newStdioFixture(t)
		f.org(t, "zeta")
		f.org(t, "acme")
		_, err := f.srv.StdioPrincipal(t.Context(), "", "")
		choice, ok := errors.AsType[*boot.StdioOrgChoiceError](err)
		require.True(t, ok, "got %v", err)
		assert.Equal(t, []string{"acme", "zeta"}, choice.Slugs)
		assert.True(t, boot.IsStdioOrgChoiceError(err))
	})

	t.Run("--org known and unknown", func(t *testing.T) {
		f := newStdioFixture(t)
		f.org(t, "acme")
		beta := f.org(t, "beta")
		p, err := f.srv.StdioPrincipal(t.Context(), "beta", "")
		require.NoError(t, err)
		assert.Equal(t, beta.ID, p.ActiveOrgID)
		_, err = f.srv.StdioPrincipal(t.Context(), "nope", "")
		require.True(t, org.IsNotFoundError(err), "got %v", err)
	})

	t.Run("--project known, unknown, and empty with two projects", func(t *testing.T) {
		f := newStdioFixture(t)
		o := f.org(t, "acme")
		f.project(t, o, "home")
		office := f.project(t, o, "office")
		p, err := f.srv.StdioPrincipal(t.Context(), "acme", "office")
		require.NoError(t, err)
		assert.Equal(t, office.ID, p.ActiveProjectID)
		_, err = f.srv.StdioPrincipal(t.Context(), "acme", "nope")
		require.True(t, project.IsNotFoundError(err), "got %v", err)
		p, err = f.srv.StdioPrincipal(t.Context(), "acme", "")
		require.NoError(t, err)
		assert.Equal(t, uuid.Nil, p.ActiveProjectID)
	})
}

// SECURITY: a system principal already on the request ctx must never survive authentication; the read-only key must be what the write tool is checked against.
func TestMCPHTTP_NeverActsAsSystem(t *testing.T) {
	f := newMCPFixture(t, mcpOpts{enabled: true})
	seeded := session.PrincipalInto(context.Background(), session.System(uuid.New(), uuid.Nil, authn.MintableScopes()))
	body, err := json.Marshal(callToolBody(yasakuv1mcp.CreateWalletToolName, map[string]any{"name": "x", "kind": "cash"}))
	require.NoError(t, err)

	send := func(credential string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(seeded, http.MethodPost, mcpPath, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", mcpProtocolHeader)
		if credential != "" {
			r.Header.Set("Authorization", "Bearer "+credential)
		}
		rec := httptest.NewRecorder()
		f.srv.Web.ServeHTTP(rec, r)
		return rec
	}

	rec := send("")
	require.Equal(t, http.StatusUnauthorized, rec.Code, "a system principal on the request ctx authenticated /mcp; body=%s", rec.Body.String())

	rec = send(f.readKey)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	require.True(t, scopeDeniedFor(t, rec, authn.ScopeYasakuWrite), "the call ran with the seeded system scopes, not the key's; body=%s", rec.Body.String())
}

func TestStdioRegistry_Allowlist(t *testing.T) {
	want := []string{
		"archive_wallet", "cashflow_report", "create_category", "create_wallet", "current_period",
		"get_wallet", "list_categories", "list_periods", "list_projects", "list_recent_tx",
		"list_wallets", "now", "period_report", "preview_close", "search_tx",
		"seed_default_categories", "update_wallet", "wallet_totals",
	}
	denied := []string{
		"record_batch", "record_expense", "record_income", "record_transfer", "revise_tx",
		"delete_tx", "adjust_balance", "close_period", "reopen_period",
	}
	f := newMCPFixture(t, mcpOpts{enabled: true})

	stdio, err := boot.NewStdioMCPServer(f.srv.Cfg, f.srv.API)
	require.NoError(t, err)
	names := stdio.Registry().Names()
	assert.Equal(t, want, names)
	for _, name := range denied {
		assert.NotContains(t, names, name)
	}
	httpNames := f.srv.MCP.Registry().Names()
	assert.Len(t, httpNames, 27)
	assert.Subset(t, httpNames, names)
}

func TestStdioMailGoesToStderr(t *testing.T) {
	var buf bytes.Buffer
	f := newStdioFixture(t, boot.WithMailOutput(&buf))

	require.NoError(t, f.srv.Platform.Mail.Send(t.Context(), mailer.Message{To: "a@example.com", Subject: "probe", TextBody: "hello"}))
	assert.Contains(t, buf.String(), "Subject: probe")
}

func TestStdio_CreateWalletOpeningBalanceNeedsAnAuthor(t *testing.T) {
	f := newStdioFixture(t)
	o := f.org(t, "acme")
	f.project(t, o, "home")
	stdio, err := boot.NewStdioMCPServer(f.srv.Cfg, f.srv.API)
	require.NoError(t, err)
	p, err := f.srv.StdioPrincipal(t.Context(), "acme", "home")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	clientT, serverT := sdkmcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- boot.RunMCPOver(ctx, stdio, serverT, p) }()
	cs, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "t", Version: "v0"}, nil).Connect(ctx, clientT, nil)
	require.NoError(t, err)
	call := func(name string, args map[string]any) *sdkmcp.CallToolResult {
		res, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: name, Arguments: args})
		require.NoError(t, err)
		return res
	}
	wallets := func() int {
		res := call(yasakuv1mcp.ListWalletsToolName, map[string]any{})
		require.False(t, res.IsError, "%+v", res.Content)
		list, _ := res.StructuredContent.(map[string]any)["wallets"].([]any)
		return len(list)
	}

	res := call(yasakuv1mcp.CreateWalletToolName, map[string]any{
		"name": "Cash", "kind": "cash", "confirm": true, "openingBalance": map[string]any{"amount": "1000"},
	})
	require.True(t, res.IsError, "an opening balance with no author was accepted: %+v", res.StructuredContent)
	text := res.Content[0].(*sdkmcp.TextContent).Text
	assert.Contains(t, text, "API key")
	assert.Equal(t, 0, wallets(), "the refused call wrote a wallet")

	res = call(yasakuv1mcp.CreateWalletToolName, map[string]any{
		"name": "Cash", "kind": "cash", "confirm": true, "openingBalance": map[string]any{"amount": "0"},
	})
	require.False(t, res.IsError, "%+v", res.Content)
	assert.Equal(t, 1, wallets())

	require.NoError(t, cs.Close())
	cancel()
	<-done
}
