package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/login"
	"github.com/spf13/cobra"
)

// A source's local --api-key configures the webhook provider. Only the
// root flag selects a project credential for the command.
func explicitProjectKey(cmd *cobra.Command) bool {
	return cmd.Root().PersistentFlags().Changed("api-key")
}

// Resolve a one-off credential independently of the stored project's ID.
func useExplicitKey(cmd *cobra.Command) error {
	if strings.TrimSpace(Config.Profile.APIKey) == "" {
		return fmt.Errorf("an explicit login key needs a value")
	}
	if cmd.Flags().Changed("cli-key") && explicitProjectKey(cmd) {
		return fmt.Errorf("use only one of --cli-key and --api-key for authentication")
	}
	if cmd.Name() == "listen" && !explicitProjectKey(cmd) {
		return nil // listen validates its own --cli-key and may save it on first use
	}
	Config.SetLocalOnly(true)
	client := Config.GetAPIClient()
	switch {
	case !explicitProjectKey(cmd):
		login, err := client.ValidateAPIKeyContext(cmd.Context())
		if err != nil {
			return err
		}
		Config.Profile.ApplyValidateAPIKeyResponse(login, true)
	case cmd.Name() == "listen":
		// Only a CLI login can open a forwarding session.
		if err := login.CILogin(&Config, Config.Profile.APIKey, Config.DeviceName); err != nil {
			return err
		}
	default:
		// Project keys can call the REST API directly. A read-only lookup
		// also works for --dry-run and never mints a new login.
		projects, err := client.ListProjectsContext(cmd.Context())
		if err != nil {
			return err
		}
		if len(projects) != 1 || projects[0].Id == "" {
			return fmt.Errorf("use a project API key for --api-key, or a CLI key for --cli-key")
		}
		Config.Profile.ApplyValidateAPIKeyResponse(&hookdeck.ValidateAPIKeyResponse{
			ProjectID: projects[0].Id, ProjectType: projects[0].Type,
		}, true)
	}
	Config.RefreshCachedAPIClient()
	return nil
}

// selectCommandProduct runs only for listen and Gateway resource commands.
// Help, MCP and Outpost never enter this path.
func selectCommandProduct(cmd *cobra.Command, product string) error {
	if cmd.Flags().Changed("cli-key") || explicitProjectKey(cmd) {
		return useExplicitKey(cmd)
	}
	p := &Config.Profile
	if dry, _ := cmd.Flags().GetBool("dry-run"); dry {
		if p.APIKey == "" || (p.HasProductLogins() && (p.Products.Gateway.Key == "" || p.GatewayExpired())) {
			return fmt.Errorf("a dry run requires an existing Gateway project. Sign in first or supply --cli-key")
		}
		if envAPIKey() != "" && (p.GuestURL != "" || p.AgentClaimToken != "") {
			return fmt.Errorf("a dry run cannot exchange HOOKDECK_API_KEY over a guest login. Run 'hookdeck ci' first")
		}
	} else if err := applyEnvAPIKey(); err != nil {
		return err
	}
	ci := hookdeck.DetectEnvironment() == "ci" || os.Getenv("CI") == "1"
	needsLogin := p.APIKey == "" || p.GuestURL != "" || (p.HasProductLogins() && p.AgentClaimToken != "")
	if ci && needsLogin && os.Getenv("HOOKDECK_ALLOW_ANONYMOUS") != "true" {
		return newActionableError(fmt.Errorf("CI requires a project login. Set HOOKDECK_API_KEY or pass --cli-key. To use a temporary project intentionally, set HOOKDECK_ALLOW_ANONYMOUS=true"))
	}
	if product == hookdeck.ProductInspect && p.HasProductLogins() && p.AgentClaimToken == "" &&
		p.Products.Inspect.Key == "" && p.Products.Gateway.Key != "" {
		// After approval a Gateway-only profile can listen on its own project.
		product = hookdeck.ProductGateway
	}
	created, err := login.EnsureProduct(cmd.Context(), &Config, product)
	if err != nil {
		return newActionableError(err)
	}
	if created {
		if product == hookdeck.ProductGateway {
			fmt.Fprintln(cmd.ErrOrStderr(), "Saved an anonymous Gateway project. Run 'hookdeck login' to keep it before it expires in 14 days.")
		} else {
			fmt.Fprintln(cmd.ErrOrStderr(), "Saved an anonymous Inspect project. Run 'hookdeck login' to claim it.")
		}
	}
	return nil
}
