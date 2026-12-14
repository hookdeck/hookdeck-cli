package cmd

import (
	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/mcpmoved"
)

// newMovedMCPCmd builds the hidden `mcp` stub for a command group.
//
// Hookdeck CLI v4.0.0 removed the local MCP servers in favor of the hosted
// Hookdeck MCP. The commands stay, hidden, so an MCP client config or an agent
// that still runs `hookdeck gateway mcp` gets a server that explains what
// happened instead of "unknown command". Hidden keeps them out of --help and
// REFERENCE.md.
func newMovedMCPCmd(message string) *cobra.Command {
	return &cobra.Command{
		Use:    "mcp",
		Hidden: true,
		Short:  "Removed: the CLI MCP server moved to the hosted Hookdeck MCP",
		Long:   message,
		Args:   cobra.ArbitraryArgs,
		// Old configs pass --allow-write, --read-only or --publish-api-key. An
		// unknown-flag error would stop the server before it could say anything.
		FParseErrWhitelist: cobra.FParseErrWhitelist{UnknownFlags: true},
		// Replaces the group's hook: the stub needs no credentials and no
		// project. Telemetry still records which command was run.
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			initTelemetry(cmd)
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return mcpmoved.Run(cmd.Context(), message, cmd.ErrOrStderr())
		},
	}
}

func addMCPCmdTo(parent *cobra.Command) {
	parent.AddCommand(newMovedMCPCmd(mcpmoved.GatewayMessage))
}

func addOutpostMCPCmdTo(parent *cobra.Command) {
	parent.AddCommand(newMovedMCPCmd(mcpmoved.OutpostMessage))
}
