package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type apiKeyDeleteCmd struct {
	cmd   *cobra.Command
	force bool
}

func newAPIKeyDeleteCmd() *apiKeyDeleteCmd {
	dc := &apiKeyDeleteCmd{}

	dc.cmd = &cobra.Command{
		Use:   "delete <api-key-id>",
		Args:  validators.ExactArgs(1),
		Short: "Delete an API key", // ShortDelete would say "a API key"
		Long: `Delete an API key.

The key stops working at once, for everything that uses it. This cannot be
undone. If the key is the organization API key the CLI is signed in with, the
CLI is signed out: sign in again with hookdeck login or hookdeck ci. Deleting asks for confirmation; pass --force to skip it in scripts.`,
		Example: `  hookdeck api-key delete apk_1a2b3c4d5e6f
  hookdeck api-key delete apk_1a2b3c4d5e6f --force`,
		Annotations: map[string]string{
			"cli.arguments": `[
				{"name":"api-key-id","type":"string","description":"The ID of the API key to delete.","required":true}
			]`,
		},
		RunE: dc.run,
	}

	dc.cmd.Flags().BoolVar(&dc.force, "force", false, "Delete without confirmation")

	return dc
}

func (dc *apiKeyDeleteCmd) run(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	id := args[0]

	// Deleting the key the CLI is signed in with signs the CLI out, so say so.
	// This never blocks the delete.
	current := isCurrentAPIKey(context.Background(), id)

	if !dc.force {
		prompt := fmt.Sprintf("\nDelete API key %s? It stops working at once.", id)
		if current {
			prompt += currentKeyNote
		}
		proceed, err := confirmDestructiveAction(prompt, "Deletion cancelled.", "force")
		if err != nil || !proceed {
			return err
		}
	}

	if err := Config.GetAPIClient().DeleteAPIKey(context.Background(), id); err != nil {
		return orgRouteError("delete API key", "admin", err)
	}
	fmt.Printf("%s API key %s deleted\n", SuccessCheck, id)
	if current {
		reportCurrentKeyLost(currentKeyWriter, false, "")
	}
	return nil
}
