package cli

import (
	"github.com/spf13/cobra"

	"altalune.id/yasaku/internal/boot"
)

func newMCPCmd(bootServer ServerBootFn) *cobra.Command {
	return &cobra.Command{
		Use:     "mcp",
		Short:   "Serve the MCP tools over stdio as the system principal",
		Long:    "Serve the setup MCP tools over stdin/stdout as the system principal of one org. Pass --org when several orgs exist and --project to pin a project. Run it with the same environment as serve; mcp.enabled is not needed. Logs go to stderr.",
		GroupID: "runtime",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := withCfg(cmd)
			if err != nil {
				return err
			}
			s, err := bootServer(cmd.Context(), cfg,
				boot.WithScheduler(false),
				boot.WithConsumer(false),
				boot.WithMailOutput(cmd.ErrOrStderr()),
			)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			return s.RunMCP(cmd.Context(), blogSlug(cmd, "org", "YASAKU_ORG"), blogSlug(cmd, "project", "YASAKU_PROJECT"))
		},
	}
}
