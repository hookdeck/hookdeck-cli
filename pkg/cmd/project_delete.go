package cmd

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type projectDeleteCmd struct {
	cmd   *cobra.Command
	force bool
}

func newProjectDeleteCmd() *projectDeleteCmd {
	dc := &projectDeleteCmd{}

	dc.cmd = &cobra.Command{
		Use:   "delete <id-or-name>",
		Args:  validators.ExactArgs(1),
		Short: ShortDelete(ResourceProject),
		Long: LongDeleteIntro(ResourceProject) + `

This permanently deletes the project and everything in it, including its
sources, connections, destinations and events. It can't be undone.

The command asks you to type the project's name before it deletes anything.
The API also requires that exact name in the request, so --force skips the
question but not the name: the CLI looks the name up and sends it. With no
terminal attached, the command refuses unless you pass --force.

A project is found by its ID or its name; a name that matches more than one
project is refused, and the error lists the IDs. If you delete the project that
is selected, run hookdeck project use to select another.

Deleting a project needs hookdeck login, or hookdeck ci with an organization
API key that holds the projects.write scope.`,
		Example: `  hookdeck project delete Staging
  hookdeck project delete tm_1a2b3c4d5e6f --force`,
		Annotations: map[string]string{
			"cli.arguments": `[
				{"name":"id-or-name","type":"string","description":"The ID or name of the project to delete.","required":true}
			]`,
		},
		PreRunE: func(cmd *cobra.Command, args []string) error { return Config.Profile.ValidateAPIKey() },
		RunE:    dc.run,
	}

	dc.cmd.Flags().BoolVar(&dc.force, "force", false, "Delete without asking you to type the project's name")

	return dc
}

func (dc *projectDeleteCmd) run(cmd *cobra.Command, args []string) error {
	ctx := context.Background()
	client := Config.GetAPIClient()

	id, err := resolveProjectArg(ctx, client, args[0])
	if err != nil {
		return err
	}
	// The name the API wants is the project's own, which the list prefixes with
	// the organization, so read it from the project itself.
	p, err := client.GetProject(ctx, id)
	if err != nil {
		return projectRouteError("get project", "projects.read", err)
	}

	if !dc.force {
		proceed, err := confirmProjectDelete(os.Stderr, p)
		if err != nil || !proceed {
			return err
		}
	}

	if err := client.DeleteProject(ctx, p.Id, p.Name); err != nil {
		return projectRouteError("delete project", "projects.write", err)
	}
	fmt.Printf("%s Project deleted: %s (%s)\n", SuccessCheck, p.Name, p.Id)
	if p.Id == Config.Profile.ProjectId {
		fmt.Println("This was the selected project. Run 'hookdeck project use' to select another.")
	}
	return nil
}
