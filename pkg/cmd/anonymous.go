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

// An account-wide credential can have a different default project. Never
// silently redirect a command from the project selected in this directory.
func projectForExplicitKey(projects []hookdeck.Project, selected string) (*hookdeck.ValidateAPIKeyResponse, error) {
	if selected == "" && len(projects) == 1 {
		selected = projects[0].Id
	}
	if selected == "" {
		return nil, fmt.Errorf("select a project with 'hookdeck project use' or supply a key for a single project")
	}
	for _, p := range projects {
		if p.Id == selected && p.Type != "" {
			return &hookdeck.ValidateAPIKeyResponse{ProjectID: p.Id, ProjectType: p.Type}, nil
		}
	}
	return nil, fmt.Errorf("the supplied key could not verify the selected project %q. Use a key with access to that project or choose another --profile", selected)
}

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
	selected := Config.Profile.ProjectId
	if Config.HasStoredGuestLogin {
		selected = ""
	}
	switch {
	case !explicitProjectKey(cmd):
		verified, err := client.ValidateAPIKeyContext(cmd.Context())
		if err != nil {
			return err
		}
		if selected != "" && selected != verified.ProjectID {
			projects, err := client.ListProjectsIncludingInspectContext(cmd.Context())
			if err != nil {
				return err
			}
			verified, err = projectForExplicitKey(projects, selected)
			if err != nil {
				return err
			}
		}
		Config.Profile.ApplyValidateAPIKeyResponse(verified, true)
	default:
		// Verify a pin before creating a forwarding login. Without a pin,
		// listen can use the key's own project without needing projects.read.
		listen := cmd.Name() == "listen"
		if !listen || selected != "" {
			projects, err := client.ListProjectsContext(cmd.Context())
			if err != nil {
				return err
			}
			verified, err := projectForExplicitKey(projects, selected)
			if err != nil {
				return err
			}
			Config.Profile.ApplyValidateAPIKeyResponse(verified, true)
		}
		if listen {
			return login.UseCIKeyOnce(&Config, Config.Profile.APIKey, Config.DeviceName, selected)
		}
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
	ci := hookdeck.DetectEnvironment() == "ci" || os.Getenv("CI") == "1"
	requiresLogin := ci && os.Getenv("HOOKDECK_ALLOW_ANONYMOUS") != "true"
	guestProduct := p.HasProductLogins() && p.AgentClaimToken != ""
	// Gateway approval and Inspect signup can happen in either order.
	// Only look up the guest state when CI or environment credentials need it.
	if product == hookdeck.ProductInspect && p.HasProductLogins() && p.Products.Inspect.Key != "" && (requiresLogin || envAPIKey() != "") {
		inspect, err := login.ValidateInspect(cmd.Context(), &Config)
		if err != nil {
			return newActionableError(err)
		}
		guestProduct = inspect.UserIsGuest
	}
	if dry, _ := cmd.Flags().GetBool("dry-run"); dry {
		if p.APIKey == "" || (p.HasProductLogins() && (p.Products.Gateway.Key == "" || p.GatewayExpired())) {
			return fmt.Errorf("a dry run requires an existing Gateway project. Supply --api-key or --cli-key, or run 'hookdeck ci --profile gateway-ci' with a new profile name and use that profile for the dry run")
		}
		if envAPIKey() != "" && (p.GuestURL != "" || p.AgentClaimToken != "") {
			return fmt.Errorf("a dry run cannot exchange HOOKDECK_API_KEY over a guest login. Run 'hookdeck ci --profile gateway-ci' with a new profile name and use that profile for the dry run")
		}
	} else if err := applyEnvAPIKey(guestProduct); err != nil {
		return err
	}
	needsLogin := p.APIKey == "" || p.GuestURL != "" || (p.HasProductLogins() && guestProduct)
	if requiresLogin && needsLogin {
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
			fmt.Fprintln(cmd.ErrOrStderr(), "Saved your Inspect sandbox. No account or claim is required.")
		}
	}
	return nil
}
