package boot

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/google/uuid"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"

	"altalune.id/yasaku/internal/apperror"
	"altalune.id/yasaku/internal/org"
	"altalune.id/yasaku/internal/platform/authn"
	"altalune.id/yasaku/internal/platform/session"
	"altalune.id/yasaku/internal/platform/tenant"
	rootmcp "altalune.id/yasaku/mcp"
)

// StdioNoOrgError reports the stdio MCP command on a database with no org yet.
type StdioNoOrgError struct{}

func (*StdioNoOrgError) Error() string { return "mcp: no org yet: run `yasaku init` first" }

// ToAppError maps the missing org to FailedPrecondition.
func (e *StdioNoOrgError) ToAppError() *apperror.AppError {
	return apperror.New(apperror.CodeOnboardingRequired, e.Error(), codes.FailedPrecondition)
}

// IsStdioNoOrgError reports whether err is a *StdioNoOrgError.
func IsStdioNoOrgError(err error) bool {
	_, ok := errors.AsType[*StdioNoOrgError](err)
	return ok
}

// StdioOrgChoiceError reports the stdio MCP command with no --org while several orgs exist.
type StdioOrgChoiceError struct {
	Slugs []string
}

func (e *StdioOrgChoiceError) Error() string {
	return "mcp: several orgs exist; pass --org with one of: " + strings.Join(e.Slugs, ", ")
}

// ToAppError maps the missing choice to InvalidArgument.
func (e *StdioOrgChoiceError) ToAppError() *apperror.AppError {
	return apperror.New(apperror.CodeValidation, e.Error(), codes.InvalidArgument)
}

// IsStdioOrgChoiceError reports whether err is a *StdioOrgChoiceError.
func IsStdioOrgChoiceError(err error) bool {
	_, ok := errors.AsType[*StdioOrgChoiceError](err)
	return ok
}

// RunMCP serves the stdio MCP tools as the system principal, until ctx ends or the client disconnects.
func (s *Server) RunMCP(ctx context.Context, orgSlug, projectSlug string) error {
	p, err := s.stdioPrincipal(ctx, orgSlug, projectSlug)
	if err != nil {
		return err
	}
	srv, err := newMCPServer(s.Cfg, s.Platform.Log, s.API, stdioKeep)
	if err != nil {
		return err
	}
	s.Platform.Log.InfoContext(ctx, "mcp: stdio serving as system",
		slog.String("org", p.ActiveOrgID.String()),
		slog.String("project", p.ActiveProjectID.String()),
		slog.Int("tools", len(srv.Registry().Names())))
	return runMCP(ctx, srv, &sdkmcp.StdioTransport{}, p)
}

// SECURITY: stdio is trusted as far as holding the DB config, so it acts as the explicit system principal pinned to one org, never as "no principal".
func runMCP(ctx context.Context, srv *rootmcp.Server, t sdkmcp.Transport, p session.Principal) error {
	return srv.SDK().Run(session.PrincipalInto(ctx, p), t)
}

func (s *Server) stdioPrincipal(ctx context.Context, orgSlug, projectSlug string) (session.Principal, error) {
	o, err := s.stdioOrg(ctx, strings.TrimSpace(orgSlug))
	if err != nil {
		return session.Principal{}, err
	}
	projectID, err := s.stdioProject(tenant.Into(ctx, tenant.Context{OrgID: o.ID}), o.ID, strings.TrimSpace(projectSlug))
	if err != nil {
		return session.Principal{}, err
	}
	return session.System(o.ID, projectID, authn.MintableScopes()), nil
}

func (s *Server) stdioOrg(ctx context.Context, slug string) (*org.Org, error) {
	if slug != "" {
		return s.Orgs.BySlug(ctx, slug)
	}
	ids, err := tenant.NewOrgReader(s.Platform.Pool, s.Cfg.DB.Driver, s.Cfg.DB.Schema, s.Cfg.DB.TablePrefix).OrgIDs(ctx)
	if err != nil {
		return nil, err
	}
	orgs := make([]*org.Org, 0, len(ids))
	for _, id := range ids {
		o, err := s.Orgs.ByID(tenant.Into(ctx, tenant.Context{OrgID: id}), id)
		if err != nil {
			return nil, err
		}
		orgs = append(orgs, o)
	}
	switch len(orgs) {
	case 0:
		return nil, &StdioNoOrgError{}
	case 1:
		return orgs[0], nil
	}
	slugs := make([]string, 0, len(orgs))
	for _, o := range orgs {
		slugs = append(slugs, o.Slug)
	}
	slices.Sort(slugs)
	return nil, &StdioOrgChoiceError{Slugs: slugs}
}

func (s *Server) stdioProject(ctx context.Context, orgID uuid.UUID, slug string) (uuid.UUID, error) {
	if slug != "" {
		p, err := s.Projects.BySlug(ctx, orgID, slug)
		if err != nil {
			return uuid.Nil, err
		}
		return p.ID, nil
	}
	projects, err := s.Projects.List(ctx, orgID)
	if err != nil {
		return uuid.Nil, err
	}
	if len(projects) != 1 {
		return uuid.Nil, nil
	}
	return projects[0].ID, nil
}

// SECURITY: an allowlist, so a new tool stays off stdio until added here; ledger writes need an author the system principal does not have.
func stdioTools() []string {
	return []string{
		"archive_wallet", "cashflow_report", "create_category", "create_wallet", "current_period",
		"get_wallet", "list_categories", "list_periods", "list_projects", "list_recent_tx",
		"list_wallets", "now", "period_report", "preview_close", "search_tx",
		"seed_default_categories", "update_wallet", "wallet_totals",
	}
}

func stdioKeep(tool string) bool { return slices.Contains(stdioTools(), tool) }
