package cli

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"altalune.id/yasaku/internal/boot"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/session"
)

// SECURITY: a profile file is user-editable, so its source must never reach the bound principal.
func TestBindLocal_IgnoresProfileSource(t *testing.T) {
	setSelfhostedEnv(t)
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := boot.BootServer(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	orgID := uuid.New()
	ctx, err := bindLocal(context.Background(), srv, Principal{OrgID: orgID, Source: string(session.SourceSystem)})
	if err != nil {
		t.Fatal(err)
	}
	p := session.PrincipalFrom(ctx)
	if p.Source != session.SourceLocal || len(p.Held) != 0 {
		t.Fatalf("a system profile bound as source %q holding %v", p.Source, p.Held)
	}
}
