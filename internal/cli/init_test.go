package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"altalune.id/yasaku/internal/apperror"
	"altalune.id/yasaku/internal/boot"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/tenant"
	"altalune.id/yasaku/internal/project"
)

func TestInit_SucceedsAndSecondCallReportsAlreadyOnboarded(t *testing.T) {
	setSelfhostedEnv(t)
	t.Setenv("YASAKU_GENESIS_EMAIL", "")
	t.Setenv("YASAKU_GENESIS_PASSWORD", "")

	bootFn := func(ctx context.Context, cfg *config.Config, _ ...boot.Option) (*boot.Server, error) {
		return boot.BootServer(ctx, cfg)
	}

	root := NewRootCmd(bootFn, stubClientBoot)
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetErr(buf)
	root.SetArgs([]string{
		"init",
		"--email", "root@example.com",
		"--name", "Root",
		"--org-slug", "main",
		"--org-name", "Main",
		"--project-slug", "default",
	})
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("init: %v", err)
	}
	if !strings.Contains(buf.String(), "onboarded") {
		t.Errorf("expected onboarded banner, got %q", buf.String())
	}

	root2 := NewRootCmd(bootFn, stubClientBoot)
	buf2 := &bytes.Buffer{}
	root2.SetOut(buf2)
	root2.SetErr(buf2)
	root2.SetArgs([]string{
		"init",
		"--email", "root@example.com",
		"--name", "Root",
		"--org-slug", "main",
		"--org-name", "Main",
		"--project-slug", "default",
	})
	err := root2.ExecuteContext(context.Background())
	if err == nil {
		t.Fatal("expected AlreadyOnboarded error on second call")
	}
	ae, ok := apperror.AsAppError(err)
	if !ok {
		t.Fatalf("want AppError, got %T: %v", err, err)
	}
	if ae.Code() != apperror.CodeOnboardingAlreadyDone {
		t.Fatalf("code=%q want %q", ae.Code(), apperror.CodeOnboardingAlreadyDone)
	}
	if code := ExitCodeFor(err); code != ExitAlreadyExists {
		t.Fatalf("exit=%d want %d", code, ExitAlreadyExists)
	}
}

func TestInit_CompletesOnboardingThroughTheServer(t *testing.T) {
	setSelfhostedEnv(t)
	t.Setenv("YASAKU_GENESIS_EMAIL", "")
	t.Setenv("YASAKU_GENESIS_PASSWORD", "")

	var calls int
	bootFn := func(ctx context.Context, cfg *config.Config, _ ...boot.Option) (*boot.Server, error) {
		srv, err := boot.BootServer(ctx, cfg)
		if err != nil {
			return nil, err
		}
		srv.CompleteOnboarding = func(context.Context) { calls++ }
		return srv, nil
	}

	root := NewRootCmd(bootFn, stubClientBoot)
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"init", "--email", "root@example.com"})
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("init: %v", err)
	}
	if calls != 1 {
		t.Fatalf("CompleteOnboarding calls=%d want 1", calls)
	}
}

func TestInit_BlankOrgSlugGeneratesAndPrintsTheRealSlug(t *testing.T) {
	setSelfhostedEnv(t)
	t.Setenv("YASAKU_GENESIS_EMAIL", "")
	t.Setenv("YASAKU_GENESIS_PASSWORD", "")

	var booted *config.Config
	bootFn := func(ctx context.Context, cfg *config.Config, _ ...boot.Option) (*boot.Server, error) {
		booted = cfg
		return boot.BootServer(ctx, cfg)
	}
	root := NewRootCmd(bootFn, stubClientBoot)
	buf := &bytes.Buffer{}
	root.SetOut(buf)
	root.SetErr(buf)
	root.SetArgs([]string{"init", "--email", "root@example.com"})
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("init: %v", err)
	}

	srv, err := boot.BootServer(context.Background(), booted)
	if err != nil {
		t.Fatalf("reboot: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	o, err := srv.Orgs.SystemOrg(context.Background())
	if err != nil {
		t.Fatalf("init must create the system org even without --org-slug: %v", err)
	}
	if o.Slug == "default" || !strings.Contains(buf.String(), "org="+o.Slug) {
		t.Fatalf("want a generated slug printed as org=%s, got %q", o.Slug, buf.String())
	}
}

func TestInit_ProjectSlugCreatesProject(t *testing.T) {
	run := func(t *testing.T, cloud bool, args ...string) (*boot.Server, string, error) {
		t.Helper()
		setSelfhostedEnv(t)
		t.Setenv("YASAKU_GENESIS_EMAIL", "")
		t.Setenv("YASAKU_GENESIS_PASSWORD", "")
		var booted *config.Config
		bootFn := func(ctx context.Context, cfg *config.Config, _ ...boot.Option) (*boot.Server, error) {
			if cloud {
				cfg.Mode = config.ModeCloud
			}
			booted = cfg
			return boot.BootServer(ctx, cfg)
		}
		root := NewRootCmd(bootFn, stubClientBoot)
		buf := &bytes.Buffer{}
		root.SetOut(buf)
		root.SetErr(buf)
		root.SetArgs(append([]string{"init", "--email", "root@example.com", "--org-slug", "main"}, args...))
		err := root.ExecuteContext(context.Background())
		srv, bootErr := boot.BootServer(context.Background(), booted)
		if bootErr != nil {
			t.Fatalf("reboot: %v", bootErr)
		}
		t.Cleanup(func() { _ = srv.Close() })
		return srv, buf.String(), err
	}
	projectsOf := func(t *testing.T, srv *boot.Server) []*project.Project {
		t.Helper()
		o, err := srv.Orgs.BySlug(context.Background(), "main")
		if err != nil {
			t.Fatalf("org: %v", err)
		}
		ps, err := srv.Projects.List(tenant.Into(context.Background(), tenant.Context{OrgID: o.ID}), o.ID)
		if err != nil {
			t.Fatalf("projects: %v", err)
		}
		return ps
	}
	noAdmin := func(t *testing.T, srv *boot.Server) {
		t.Helper()
		required, err := srv.Onboards.Required(context.Background())
		if err != nil || !required {
			t.Fatalf("a refused init left a half-onboarded database: required=%v err=%v", required, err)
		}
	}

	t.Run("selfhosted with the flag creates the project", func(t *testing.T) {
		srv, out, err := run(t, false, "--project-slug", "p")
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		ps := projectsOf(t, srv)
		if len(ps) != 1 || ps[0].Slug != "p" || ps[0].Name != "Default Project" {
			t.Fatalf("projects = %+v, want one p named Default Project", ps)
		}
		if !strings.Contains(out, "project=p") {
			t.Fatalf("output %q does not name the created project", out)
		}
	})

	t.Run("without the flag no project", func(t *testing.T) {
		srv, out, err := run(t, false)
		if err != nil {
			t.Fatalf("init: %v", err)
		}
		if ps := projectsOf(t, srv); len(ps) != 0 {
			t.Fatalf("projects = %+v, want none", ps)
		}
		if !strings.Contains(out, "project=none") {
			t.Fatalf("output %q", out)
		}
	})

	t.Run("an invalid slug is refused before any write", func(t *testing.T) {
		srv, _, err := run(t, false, "--project-slug", "Bad Slug!")
		if !project.IsInvalidSlugError(err) {
			t.Fatalf("err = %v, want InvalidSlugError", err)
		}
		noAdmin(t, srv)
	})

	t.Run("cloud with the flag is refused before any write", func(t *testing.T) {
		srv, _, err := run(t, true, "--project-slug", "p")
		if !IsInitProjectInCloudError(err) || ExitCodeFor(err) != ExitInvalidArg {
			t.Fatalf("err = %v (exit %d), want InitProjectInCloudError", err, ExitCodeFor(err))
		}
		noAdmin(t, srv)
	})
}
