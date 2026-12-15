package cmd

import (
	"fmt"
	"strings"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/login"
	"github.com/spf13/cobra"
)

// selectCommandProduct runs only for listen and Gateway resource commands.
// Explicit credentials always win. Help, MCP and Outpost never enter this path.
func selectCommandProduct(cmd *cobra.Command, product string) error {
	for _, name := range []string{"cli-key", "api-key"} {
		if cmd.Flags().Changed(name) {
			if strings.TrimSpace(cmd.Flags().Lookup(name).Value.String()) == "" {
				return fmt.Errorf("--%s needs a value", name)
			}
			return nil
		}
	}
	if dry, _ := cmd.Flags().GetBool("dry-run"); dry {
		if Config.Profile.HasProductLogins() && (Config.Profile.Products.Gateway.Key == "" || Config.Profile.GatewayExpired()) {
			return fmt.Errorf("a dry run requires an existing Gateway project")
		}
		if !Config.Profile.HasProductLogins() {
			return nil
		}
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
