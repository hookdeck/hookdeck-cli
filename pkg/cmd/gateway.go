package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/login"
	"github.com/hookdeck/hookdeck-cli/pkg/mcpcore"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type gatewayCmd struct {
	cmd *cobra.Command
}

// isGatewayMCPLeafCommand reports whether cmd is the gateway mcp subcommand.
// MCP uses JSON-RPC on stdout; when there is no API key yet, requireGatewayProject
// must not run so the server can start and expose hookdeck_login.
func isGatewayMCPLeafCommand(cmd *cobra.Command) bool {
	return cmd != nil && cmd.Name() == "mcp" && cmd.Parent() != nil && cmd.Parent().Name() == "gateway"
}

// gatewayPersistentPreRunE runs before gateway subcommands. MCP may start without credentials
// (JSON-RPC on stdout; hookdeck_login supplies auth). Once logged in, gateway MCP uses the
// same Gateway project rules as other gateway commands.
func gatewayPersistentPreRunE(cmd *cobra.Command, args []string) error {
	initTelemetry(cmd)
	if !isGatewayMCPLeafCommand(cmd) || Config.Profile.ValidateAPIKey() != nil {
		return nil
	}
	// MCP may start with no credentials. On a project error the server
	// cannot print its own deprecation notice, so show it here.
	if err := requireGatewayProject(nil); err != nil {
		mcpcore.WriteDeprecationNotice(cmd.ErrOrStderr(), mcpcore.GatewayDeprecationNotice)
		return err
	}
	return nil
}

// Cobra runs parent hooks before the command's own flag checks. Resolve
// credentials at the start of RunE so a validation failure cannot create a
// remote project or overwrite the local profile. Help and MCP never enter it.
func bindGatewayProject(group *cobra.Command) {
	for _, child := range group.Commands() {
		bindGatewayProject(child)
	}
	run := group.RunE
	if run == nil {
		return
	}
	group.RunE = func(cmd *cobra.Command, args []string) error {
		if err := validateGatewayInputs(cmd); err != nil {
			return err
		}
		if err := selectCommandProduct(cmd, hookdeck.ProductGateway); err != nil {
			return err
		}
		if err := requireGatewayProject(nil); err != nil {
			return err
		}
		err := run(cmd, args)
		if denied := login.ReadOnlyGatewayError(err); denied != nil {
			return newActionableError(denied)
		}
		return err
	}
}

func validateGatewayInputs(cmd *cobra.Command) error {
	if err := rejectEmptyFlags(cmd); err != nil {
		return err
	}
	if env, _ := cmd.Flags().GetString("env"); env != "" {
		if _, err := parseEnvFlag(env); err != nil {
			return fmt.Errorf("--env expects comma-separated KEY=value pairs")
		}
	}
	// Check the syntax of inline configuration and ordinary files before
	// signup. Leave streams such as /dev/stdin for the command to consume once.
	for _, name := range []string{"config", "source-config", "destination-config", "code", "request", "rules"} {
		flag := name
		value, _ := cmd.Flags().GetString(name)
		file, _ := cmd.Flags().GetString(name + "-file")
		if file != "" {
			if value != "" {
				return fmt.Errorf("cannot use both --%s and --%s-file", name, name)
			}
			info, err := os.Stat(file)
			if err != nil {
				return fmt.Errorf("cannot read --%s-file: %w", name, err)
			}
			if info.IsDir() {
				return fmt.Errorf("--%s-file must be a file", name)
			}
			if !info.Mode().IsRegular() || name == "code" {
				continue
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return fmt.Errorf("cannot read --%s-file: %w", name, err)
			}
			flag += "-file"
			value = string(data)
		}
		if name == "code" || (value == "" && file == "") {
			continue
		}
		switch name {
		case "request":
			var input *hookdeck.TransformationRunRequestInput
			if err := json.Unmarshal([]byte(value), &input); err != nil {
				return fmt.Errorf("invalid JSON in --%s: %w", flag, err)
			}
			if input == nil {
				return fmt.Errorf("--%s requires a JSON object", flag)
			}
		case "rules":
			var rules []hookdeck.Rule
			if err := json.Unmarshal([]byte(value), &rules); err != nil {
				return fmt.Errorf("invalid JSON in --%s: %w", flag, err)
			}
			if rules == nil {
				return fmt.Errorf("--%s requires a JSON array", flag)
			}
		default:
			var parsed map[string]any
			if err := json.Unmarshal([]byte(value), &parsed); err != nil {
				return fmt.Errorf("invalid JSON in --%s: %w", flag, err)
			}
		}
	}
	return nil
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
		return fmt.Errorf("no project selected. Run 'hookdeck project use' to select a project")
	}
	projectType := cfg.Profile.ResolveProjectType()
	if projectType == "" {
		// Resolve team/project/mode/type from API (authoritative for the key). Do not clear
		// guest_url here — gateway PreRun may run for users who still have a guest upgrade link.
		response, err := cfg.GetAPIClient().ValidateAPIKey()
		if err != nil {
			return err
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
transformations, events, requests, metrics, and MCP server.

Without a login, supported APIs create an anonymous Gateway project on first use.
Run 'hookdeck login' to keep the project before its 14-day expiry.
In CI, supply credentials or explicitly set HOOKDECK_ALLOW_ANONYMOUS=true.
A dry run requires an existing project.`,
		Example: `  # List connections
  hookdeck gateway connection list

  # Create a source
  hookdeck gateway source create --name my-source --type WEBHOOK

  # Query event metrics
  hookdeck gateway metrics events --start 2026-01-01T00:00:00Z --end 2026-02-01T00:00:00Z --measures count

  # Start the MCP server for AI agent access (deprecated: use https://mcp.hookdeck.com)
  hookdeck gateway mcp`,
		PersistentPreRunE: gatewayPersistentPreRunE,
	}

	// Register resource subcommands (same factory as root backward-compat registration)
	// The deprecated root alias has its own pre-run hook. Cobra only runs the
	// nearest hook, so let the nested command inherit the Gateway hook.
	connections := newConnectionCmd().cmd
	connections.PersistentPreRunE = nil
	g.cmd.AddCommand(connections)
	addSourceCmdTo(g.cmd)
	addDestinationCmdTo(g.cmd)
	addTransformationCmdTo(g.cmd)
	addEventCmdTo(g.cmd)
	addRequestCmdTo(g.cmd)
	addAttemptCmdTo(g.cmd)
	addMetricsCmdTo(g.cmd)
	addIssueCmdTo(g.cmd)
	bindGatewayProject(g.cmd)

	// Listen and MCP handle login themselves.
	listener := newListenCmd().cmd
	listener.Short = "Forward events from Event Gateway to your local server"
	listener.Long = "Use the Gateway project in your anonymous profile.\n\n" + listener.Long
	listener.SetUsageTemplate(strings.ReplaceAll(listener.UsageTemplate(), "hookdeck listen", "hookdeck gateway listen"))
	g.cmd.AddCommand(listener)
	addMCPCmdTo(g.cmd)

	return g
}
