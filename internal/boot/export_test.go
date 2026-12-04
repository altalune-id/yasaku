package boot

import (
	"context"
	"io"
	"log/slog"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"altalune.id/yasaku/internal/controlplane"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/session"
	rootmcp "altalune.id/yasaku/mcp"
)

func RunMCPOver(ctx context.Context, srv *rootmcp.Server, t sdkmcp.Transport, p session.Principal) error {
	return runMCP(ctx, srv, t, p)
}

func (s *Server) StdioPrincipal(ctx context.Context, orgSlug, projectSlug string) (session.Principal, error) {
	return s.stdioPrincipal(ctx, orgSlug, projectSlug)
}

func NewStdioMCPServer(cfg *config.Config, apiSrv *controlplane.Server) (*rootmcp.Server, error) {
	return newMCPServer(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), apiSrv, stdioKeep)
}
