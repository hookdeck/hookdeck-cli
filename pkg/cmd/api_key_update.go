package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type apiKeyUpdateCmd struct {
	cmd         *cobra.Command
	scopes      string
	grants      string
	allProjects bool
	output      string
}

func newAPIKeyUpdateCmd() *apiKeyUpdateCmd {
	uc := &apiKeyUpdateCmd{}

	uc.cmd = &cobra.Command{
		Use:   "update <api-key-id>",
		Args:  validators.ExactArgs(1),
		Short: "Update an API key by ID", // ShortUpdate would say "a API key"
		Long: LongUpdateIntro(ResourceAPIKey) + `

Only a key's scopes and, for an organization key, the projects it is limited to
can change. The label and the secret can't: roll the key for a new secret.`,
		Example: `  # Make a key read-only
  hookdeck api-key update apk_1a2b3c4d5e6f --scopes "gateway.events.read,gateway.requests.read"

  # Limit an organization key to two projects
  hookdeck api-key update apk_1a2b3c4d5e6f --grants "Production,tm_9z8y"

  # Remove that limit
  hookdeck api-key update apk_1a2b3c4d5e6f --all-projects`,
		Annotations: map[string]string{
			"cli.arguments": `[
				{"name":"api-key-id","type":"string","description":"The ID of the API key to update.","required":true}
			]`,
		},
		RunE: uc.run,
	}

	uc.cmd.Flags().StringVar(&uc.scopes, "scopes", "", "Comma-separated scopes the key holds, such as gateway.events.read; replaces the current scopes")
	uc.cmd.Flags().StringVar(&uc.grants, "grants", "", "Comma-separated project IDs or names an organization key is limited to; replaces the current list")
	uc.cmd.Flags().BoolVar(&uc.allProjects, "all-projects", false, "Remove an organization key's project limit, so it works in every project")
	uc.cmd.Flags().Var(newOutputFormatValue(&uc.output), "output", "Output format (json)")

	return uc
}

func (uc *apiKeyUpdateCmd) buildRequest(client *hookdeck.Client) (hookdeck.APIKeyUpdateRequest, error) {
	req := hookdeck.APIKeyUpdateRequest{Scopes: splitCommaList(uc.scopes)}
	refs := splitCommaList(uc.grants)
	switch {
	case uc.allProjects && len(refs) > 0:
		return req, errors.New("--grants and --all-projects can't be used together")
	case uc.allProjects:
		empty := map[string]bool{}
		req.Grants = &empty
	case len(refs) > 0:
		grants, err := resolveGrants(client, refs)
		if err != nil {
			return req, err
		}
		req.Grants = &grants
	}
	if len(req.Scopes) == 0 && req.Grants == nil {
		return req, errors.New("no updates specified (set at least one of --scopes, --grants, --all-projects)")
	}
	return req, nil
}

func (uc *apiKeyUpdateCmd) run(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	client := Config.GetAPIClient()
	req, err := uc.buildRequest(client)
	if err != nil {
		return err
	}
	key, err := client.UpdateAPIKey(context.Background(), args[0], req)
	if err != nil {
		return orgRouteError("update API key", "admin", err)
	}
	// Update never changes the secret; don't print one if the API sends it.
	key.Key = ""
	if uc.output == "json" {
		return printJSONIndented(key)
	}
	fmt.Printf("%s API key updated\n\n", SuccessCheck)
	printAPIKey(os.Stdout, key, false)
	return nil
}
