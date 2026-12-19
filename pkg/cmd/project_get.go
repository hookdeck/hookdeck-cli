package cmd

import (
	"context"
	"errors"
	"os"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type projectGetCmd struct {
	cmd    *cobra.Command
	output string
}

func newProjectGetCmd() *projectGetCmd {
	gc := &projectGetCmd{}

	gc.cmd = &cobra.Command{
		Use:   "get [<id-or-name>]",
		Args:  validators.MaximumNArgs(1),
		Short: ShortGet(ResourceProject),
		Long: LongGetIntro(ResourceProject) + `

With no argument, shows the current project. Pass a project ID or name to show
another one; a name that matches more than one project is refused, and the
error lists the IDs.

Showing a project needs hookdeck login as an admin or owner of the organization,
or hookdeck ci with an organization API key that holds the projects.read scope.
A key from hookdeck ci with a project API key can't, even for its own project:
the API accepts only a login or an organization API key on this route.`,
		Example: `  $ hookdeck project get
  Production (tm_1a2b3c4d5e6f)
    Type:         Gateway
    Organization: org_9f8e7d6c5b4a
    Private:      false
    Current:      yes
    Created:      2026-03-01T10:00:00.000Z
    Updated:      2026-03-02T09:30:00.000Z

  $ hookdeck project get Staging --output json
  $ hookdeck project get tm_1a2b3c4d5e6f`,
		Annotations: map[string]string{
			"cli.arguments": `[
				{"name":"id-or-name","type":"string","description":"The project's ID or name. Omit it for the current project.","required":false}
			]`,
		},
		PreRunE: func(cmd *cobra.Command, args []string) error { return Config.Profile.ValidateAPIKey() },
		RunE:    gc.run,
	}

	gc.cmd.Flags().Var(newOutputFormatValue(&gc.output), "output", "Output format (json)")

	return gc
}

func (gc *projectGetCmd) run(cmd *cobra.Command, args []string) error {
	ctx := context.Background()
	client := Config.GetAPIClient()

	var id string
	if len(args) == 1 {
		var err error
		if id, err = resolveProjectArg(ctx, client, args[0]); err != nil {
			return err
		}
	} else {
		id = Config.Profile.ProjectId
		if id == "" {
			return errors.New("no project selected. Pass a project ID or name, or run 'hookdeck project use' to select one")
		}
	}

	p, err := client.GetProject(ctx, id)
	if err != nil {
		return projectRouteError("get project", "projects.read", err)
	}

	if gc.output == "json" {
		return printJSONIndented(toProjectJSON(p))
	}
	printProject(os.Stdout, p)
	return nil
}
