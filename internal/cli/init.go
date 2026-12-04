package cli

import (
	"bufio"
	"cmp"
	"errors"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"altalune.id/yasaku/internal/onboard"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/tenant"
	"altalune.id/yasaku/internal/project"
	"altalune.id/yasaku/internal/user"
)

func newInitCmd(bootServer ServerBootFn) *cobra.Command {
	var (
		email       string
		name        string
		orgSlug     string
		orgName     string
		projectSlug string
		interactive bool
	)
	cmd := &cobra.Command{
		Use:     "init",
		Short:   "Initialize yasaku on first run — create the first admin, org, and project.",
		GroupID: "runtime",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := withCfg(cmd)
			if err != nil {
				return err
			}
			srv, err := bootServer(cmd.Context(), cfg)
			if err != nil {
				return err
			}
			defer func() { _ = srv.Close() }()

			required, err := srv.Onboards.Required(cmd.Context())
			if err != nil {
				return err
			}
			if !required {
				return (&onboard.AlreadyOnboardedError{}).ToAppError()
			}

			if interactive {
				email = promptIfEmpty(cmd, "admin email", email)
				name = promptIfEmpty(cmd, "admin display name", name)
				orgSlug = promptIfEmpty(cmd, "org slug", orgSlug)
				orgName = promptIfEmpty(cmd, "org name", orgName)
				projectSlug = promptIfEmpty(cmd, "project slug", projectSlug)
			}
			if strings.TrimSpace(email) == "" {
				return errors.New("--email is required (use --interactive to prompt)")
			}
			if strings.TrimSpace(name) == "" {
				name = email
			}
			projectSlug = strings.TrimSpace(projectSlug)
			if err := validateInitProject(cfg.Mode, projectSlug); err != nil {
				return err
			}

			u, err := srv.Users.Create(cmd.Context(), user.CreateRequest{
				Email:  email,
				Name:   name,
				Source: user.SourceGenesis,
			})
			if err != nil {
				if user.IsAlreadyExistsError(err) {
					return (&onboard.AlreadyOnboardedError{}).ToAppError()
				}
				return err
			}

			orgSlug = cmp.Or(strings.TrimSpace(orgSlug), strings.TrimSpace(cfg.Tenant.SingletonOrg.Slug))
			if cfg.Mode == config.ModeSelfhosted {
				o, err := srv.Orgs.BootstrapSingleton(cmd.Context(), orgSlug, orgName, u.ID)
				if err != nil {
					return err
				}
				orgSlug = o.Slug
				if projectSlug != "" {
					p, err := srv.Projects.BootstrapSystem(tenant.Into(cmd.Context(), tenant.Context{OrgID: o.ID, UserID: u.ID}), o.ID, projectSlug, initProjectName)
					if err != nil {
						return err
					}
					projectSlug = p.Slug
				}
			}

			if _, err := srv.Onboards.Complete(cmd.Context(), u.ID, onboard.MethodCLIInit); err != nil {
				if onboard.IsAlreadyOnboardedError(err) {
					return (&onboard.AlreadyOnboardedError{}).ToAppError()
				}
				return err
			}
			if srv.CompleteOnboarding != nil {
				srv.CompleteOnboarding(cmd.Context())
			}

			cmd.Printf("yasaku: onboarded admin=%s (org=%s, project=%s)\n", u.Email, orgSlug, cmp.Or(projectSlug, "none"))
			return nil
		},
	}
	cmd.Flags().StringVar(&email, "email", "", "admin email")
	cmd.Flags().StringVar(&name, "name", "", "admin display name (defaults to email when empty)")
	cmd.Flags().StringVar(&orgSlug, "org-slug", "", "first org slug (empty: tenant.singletonOrg.slug, else generated)")
	cmd.Flags().StringVar(&orgName, "org-name", "Default Organization", "first org name")
	cmd.Flags().StringVar(&projectSlug, "project-slug", "", "first project slug")
	cmd.Flags().BoolVar(&interactive, "interactive", false, "prompt for missing values on stdin")
	return cmd
}

const initProjectName = "Default Project"

func validateInitProject(mode config.Mode, slug string) error {
	if slug == "" {
		return nil
	}
	if mode != config.ModeSelfhosted {
		return &InitProjectInCloudError{}
	}
	_, err := project.New(uuid.New(), slug, initProjectName)
	return err
}

//nolint:unparam // future callers may want to skip prompts on unmapped labels.
func promptIfEmpty(cmd *cobra.Command, label, current string) string {
	if strings.TrimSpace(current) != "" {
		return current
	}
	in := cmd.InOrStdin()
	if in == nil {
		in = os.Stdin
	}
	cmd.Printf("%s: ", label)
	sc := bufio.NewScanner(in)
	if sc.Scan() {
		return strings.TrimSpace(sc.Text())
	}
	return current
}
