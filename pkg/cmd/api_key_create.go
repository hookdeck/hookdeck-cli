package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type apiKeyCreateCmd struct {
	cmd     *cobra.Command
	label   string
	keyType string
	scopes  string
	grants  string
	force   bool
	output  string
}

func newAPIKeyCreateCmd() *apiKeyCreateCmd {
	cc := &apiKeyCreateCmd{}

	cc.cmd = &cobra.Command{
		Use:   "create",
		Args:  validators.NoArgs,
		Short: ShortCreate(ResourceAPIKey),
		Long: `Create an organization or project API key.

A project key is bound to one project: the selected project, or the one --project
names. An organization key works in every project, or only in the projects
--grants names. Creating an organization key needs hookdeck login as an
organization admin; an organization API key can only create project keys.

The secret is printed once, in both output formats. It can't be shown again:
store it now, or roll the key to get a new one.

Creating a key asks for confirmation; pass --force to skip it in scripts.`,
		Example: `  # A full-access organization key
  hookdeck api-key create --type organization --label "CI pipeline"

  # An organization key limited to two projects, read-only
  hookdeck api-key create --type organization --label "Dashboards" \
    --scopes "gateway.events.read,gateway.requests.read" --grants "Production,tm_9z8y"

  # A project key for another project, without switching to it
  hookdeck api-key create --type project --label "Staging app" --project Staging --force`,
		RunE: cc.run,
	}

	cc.cmd.Flags().StringVar(&cc.label, "label", "", "Name that identifies the application or integration using the key (required)")
	cc.cmd.Flags().StringVar(&cc.keyType, "type", "", "Key type: organization or project (required)")
	cc.cmd.Flags().StringVar(&cc.scopes, "scopes", "", `Comma-separated scopes the key holds, such as gateway.events.read or outpost.tenants.*: a family, then read, write or * (both) (default: full access, "*")`)
	cc.cmd.Flags().StringVar(&cc.grants, "grants", "", "Comma-separated project IDs or names an organization key is limited to (default: every project)")
	cc.cmd.Flags().BoolVar(&cc.force, "force", false, "Create without confirmation")
	cc.cmd.Flags().Var(newOutputFormatValue(&cc.output), "output", "Output format (json); includes the secret")
	_ = cc.cmd.MarkFlagRequired("label")
	_ = cc.cmd.MarkFlagRequired("type")

	return cc
}

func (cc *apiKeyCreateCmd) buildRequest(client *hookdeck.Client, projectID string) (hookdeck.APIKeyCreateRequest, error) {
	req := hookdeck.APIKeyCreateRequest{
		Label:  strings.TrimSpace(cc.label),
		Type:   cc.keyType,
		Scopes: splitCommaList(cc.scopes),
	}
	if req.Label == "" {
		return req, errors.New("--label can't be empty")
	}
	switch cc.keyType {
	case "project":
		if cc.grants != "" {
			return req, errors.New("--grants is for organization keys; a project key already works in its one project only")
		}
		if projectID == "" {
			return req, errors.New("a project key needs a project: run 'hookdeck project use', or pass --project <id or name>")
		}
		req.TeamID = projectID
	case "organization":
		if refs := splitCommaList(cc.grants); len(refs) > 0 {
			grants, err := resolveGrants(client, refs)
			if err != nil {
				return req, err
			}
			req.Grants = grants
		}
	default:
		return req, fmt.Errorf("invalid --type %q (must be organization or project)", cc.keyType)
	}
	return req, nil
}

func (cc *apiKeyCreateCmd) run(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	client := Config.GetAPIClient()
	req, err := cc.buildRequest(client, Config.Profile.ProjectId)
	if err != nil {
		return err
	}

	if !cc.force {
		where := "for every project"
		if req.TeamID != "" {
			where = "for project " + req.TeamID
		} else if len(req.Grants) > 0 {
			where = fmt.Sprintf("limited to %d project(s)", len(req.Grants))
		}
		prompt := fmt.Sprintf("\nCreate %s API key %q %s?", req.Type, req.Label, where)
		proceed, err := confirmDestructiveAction(prompt, "Creation cancelled.", "force")
		if err != nil || !proceed {
			return err
		}
	}

	key, err := client.CreateAPIKey(context.Background(), req)
	if err != nil {
		return orgRouteError("create API key", "admin", err)
	}
	if cc.output == "json" {
		return printJSONIndented(key)
	}
	fmt.Printf("%s API key created\n\n", SuccessCheck)
	printAPIKey(os.Stdout, key, true)
	return nil
}
