package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type gatewayCmd struct {
	cmd *cobra.Command
}

// gatewayPersistentPreRunE runs before gateway subcommands.
func gatewayPersistentPreRunE(cmd *cobra.Command, args []string) error {
	initTelemetry(cmd)
	// A group command only prints its own help, which needs no project — and
	// before group commands became runnable this hook did not run for them at
	// all. See markGroupCommands.
	if isGroupCommand(cmd) {
		return nil
	}
	return requireGatewayProject(nil)
}

// requireGatewayProject ensures the current project is a Gateway project (inbound or console).
// It runs API key validation, resolves project type from config or API, and returns an error if not Gateway.
// cfg is optional; when nil, the global Config is used (for production).
func requireGatewayProject(cfg *config.Config) error {
	if cfg == nil {
		cfg = &Config
	}
	if err := cfg.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	if cfg.Profile.ProjectId == "" {
		return fmt.Errorf("no project selected. Run 'hookdeck project use' to select a project, or pass --project <id or name>")
	}
	projectType := cfg.Profile.ResolveProjectType()
	if projectType == "" {
		// Resolve team/project/mode/type from API (authoritative for the key). Do not clear
		// guest_url here — gateway PreRun may run for users who still have a guest upgrade link.
		response, err := cfg.GetAPIClient().ValidateAPIKeyForProject(context.Background())
		if err != nil {
			return explainProjectUnreachable(err)
		}
		cfg.Profile.ApplyValidateAPIKeyResponse(response, false)
		projectType = cfg.Profile.ProjectType
		_ = cfg.Profile.SaveProfile()
	}
	if !config.IsGatewayProject(projectType) {
		// Show the label, not the wire value: "Outpost" is what the user saw in
		// the project picker and in `project list`.
		shown := config.TypeLabel(projectType)
		if shown == "" {
			shown = projectType
		}
		return fmt.Errorf("this command requires a Gateway project; current project type is %s. Use 'hookdeck project use' to switch to a Gateway project", shown)
	}
	return nil
}

func newGatewayCmd() *gatewayCmd {
	g := &gatewayCmd{}

	g.cmd = &cobra.Command{
		Use:   "gateway",
		Args:  validators.NoArgs,
		Short: "Manage Hookdeck Event Gateway resources",
		Long: `Commands for managing Event Gateway sources, destinations, connections,
transformations, issue triggers, notifications, events, requests, bulk operations, and metrics.

The gateway command group provides full access to all Event Gateway resources.`,
		Example: `  # List connections
  hookdeck gateway connection list

  # Create a source
  hookdeck gateway source create --name my-source --type WEBHOOK

  # Query event metrics
  hookdeck gateway metrics events --start 2026-01-01T00:00:00Z --end 2026-02-01T00:00:00Z --measures count`,
		PersistentPreRunE: gatewayPersistentPreRunE,
	}

	// Register resource subcommands (same factory as root backward-compat registration)
	addConnectionCmdTo(g.cmd)
	addSourceCmdTo(g.cmd)
	addDestinationCmdTo(g.cmd)
	addTransformationCmdTo(g.cmd)
	addEventCmdTo(g.cmd)
	addRequestCmdTo(g.cmd)
	addBulkCmdTo(g.cmd)
	addAttemptCmdTo(g.cmd)
	addMetricsCmdTo(g.cmd)
	addIssueCmdTo(g.cmd)
	addIssueTriggerCmdTo(g.cmd)
	addNotificationCmdTo(g.cmd)
	addMCPCmdTo(g.cmd)

	return g
}
