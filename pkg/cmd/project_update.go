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

type projectUpdateCmd struct {
	cmd     *cobra.Command
	name    string
	private bool
	output  string
}

func newProjectUpdateCmd() *projectUpdateCmd {
	uc := &projectUpdateCmd{}

	uc.cmd = &cobra.Command{
		Use:   "update <id-or-name>",
		Args:  validators.ExactArgs(1),
		Short: "Update a project",
		Long: `Update a project's name or whether it is private. A project is found by its ID
or its name; a name that matches more than one project is refused, and the
error lists the IDs.

Only the flags you pass change. The project's type can't be changed, and a
name can be at most 40 characters.

Updating a project needs hookdeck login, or hookdeck ci with an organization
API key that holds the projects.write scope.`,
		Example: `  # Rename a project
  hookdeck project update Staging --name "Staging (EU)"

  # Make a project private, then public again
  hookdeck project update tm_1a2b3c4d5e6f --private
  hookdeck project update tm_1a2b3c4d5e6f --private=false`,
		Annotations: map[string]string{
			"cli.arguments": `[
				{"name":"id-or-name","type":"string","description":"The ID or name of the project to update.","required":true}
			]`,
		},
		PreRunE: uc.validateFlags,
		RunE:    uc.run,
	}

	uc.cmd.Flags().StringVar(&uc.name, "name", "", "New project name")
	uc.cmd.Flags().BoolVar(&uc.private, "private", false, "Make the project private; --private=false makes it public")
	uc.cmd.Flags().Var(newOutputFormatValue(&uc.output), "output", "Output format (json)")

	return uc
}

func (uc *projectUpdateCmd) buildRequest() (hookdeck.ProjectUpdateRequest, error) {
	var req hookdeck.ProjectUpdateRequest
	if uc.cmd.Flags().Changed("name") {
		name := strings.TrimSpace(uc.name)
		if name == "" {
			return req, errors.New("--name can't be empty")
		}
		req.Name = &name
	}
	if uc.cmd.Flags().Changed("private") {
		private := uc.private
		req.Private = &private
	}
	if req.Name == nil && req.Private == nil {
		return req, errors.New("no updates specified (set at least one of --name, --private)")
	}
	return req, nil
}

func (uc *projectUpdateCmd) validateFlags(cmd *cobra.Command, args []string) error {
	if _, err := uc.buildRequest(); err != nil {
		return err
	}
	return Config.Profile.ValidateAPIKey()
}

func (uc *projectUpdateCmd) run(cmd *cobra.Command, args []string) error {
	req, err := uc.buildRequest()
	if err != nil {
		return err
	}
	ctx := context.Background()
	client := Config.GetAPIClient()
	id, err := resolveProjectArg(ctx, client, args[0])
	if err != nil {
		return err
	}
	p, err := client.UpdateProject(ctx, id, req)
	if err != nil {
		return projectRouteError("update project", "projects.write", err)
	}
	if uc.output == "json" {
		return printJSONIndented(toProjectJSON(p))
	}
	fmt.Printf("%s Project updated\n\n", SuccessCheck)
	printProject(os.Stdout, p)
	return nil
}
