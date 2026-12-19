package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/project"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type projectCreateCmd struct {
	cmd         *cobra.Command
	projectType string
	private     bool
	use         bool
	output      string
}

func newProjectCreateCmd() *projectCreateCmd {
	cc := &projectCreateCmd{}

	cc.cmd = &cobra.Command{
		Use:   "create <name>",
		Args:  validators.ExactArgs(1),
		Short: ShortCreate(ResourceProject),
		Long: `Create a project in your organization: the one that hookdeck organization get
shows, or the organization of the organization API key.

A project is either an Event Gateway project (--type event_gateway) or an
Outpost project (--type outpost). The type can't be changed afterwards.

Pass --use to switch to the new project straight away, the same as running
hookdeck project use for it.

Creating a project needs hookdeck login, or hookdeck ci with an organization
API key that holds the projects.write scope. A key from hookdeck ci with a
project API key can't create projects.`,
		Example: `  # Create an Event Gateway project
  hookdeck project create "Staging" --type event_gateway

  # Create an Outpost project and switch to it
  hookdeck project create "Outbound" --type outpost --use

  # Create a private project and print it as JSON
  hookdeck project create "Internal" --type event_gateway --private --output json`,
		Annotations: map[string]string{
			"cli.arguments": `[
				{"name":"name","type":"string","description":"The new project's name.","required":true}
			]`,
		},
		PreRunE: cc.validateFlags,
		RunE:    cc.run,
	}

	cc.cmd.Flags().StringVar(&cc.projectType, "type", "", "Project type: event_gateway or outpost (required)")
	cc.cmd.Flags().BoolVar(&cc.private, "private", false, "Make the project private, so only the members you add can see it")
	cc.cmd.Flags().BoolVar(&cc.use, "use", false, "Switch to the new project, as hookdeck project use does")
	cc.cmd.Flags().Var(newOutputFormatValue(&cc.output), "output", "Output format (json)")

	return cc
}

// createProjectType maps --type to the value the API takes. "gateway" is
// accepted for event_gateway because that is what project list prints and
// filters by.
func createProjectType(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "event_gateway", "gateway":
		return "event_gateway", nil
	case "outpost":
		return "outpost", nil
	case "":
		return "", errors.New("--type is required: use event_gateway or outpost")
	}
	return "", fmt.Errorf("invalid --type value: %q (must be one of: event_gateway, outpost)", value)
}

func (cc *projectCreateCmd) validateFlags(cmd *cobra.Command, args []string) error {
	if strings.TrimSpace(args[0]) == "" {
		return errors.New("the project name can't be empty")
	}
	if _, err := createProjectType(cc.projectType); err != nil {
		return err
	}
	return Config.Profile.ValidateAPIKey()
}

func (cc *projectCreateCmd) run(cmd *cobra.Command, args []string) error {
	apiType, err := createProjectType(cc.projectType)
	if err != nil {
		return err
	}
	// Check before creating, not after: a key that can create a project but
	// can't switch to one (a project API key) would leave a new project behind
	// and an error about --use.
	if cc.use {
		if err := project.EnsureUserAssociatedCredentials(&Config); err != nil {
			return fmt.Errorf("--use needs a sign-in that can switch projects, so no project was created: %w", err)
		}
	}

	ctx := context.Background()
	client := Config.GetAPIClient()
	req := hookdeck.ProjectCreateRequest{
		Name:    strings.TrimSpace(args[0]),
		Type:    apiType,
		Private: cc.private,
	}
	// An organization API key implies its organization. A login doesn't, so
	// name the one organization get shows.
	if !Config.Profile.IsOrgAPIKey() {
		org, err := client.GetOrganization(ctx)
		if err != nil {
			return projectRouteError("create project (looking up the organization)", "projects.write", err)
		}
		req.OrganizationID = org.ID
	}

	created, err := client.CreateProject(ctx, req)
	if err != nil {
		return projectRouteError("create project", "projects.write", err)
	}

	if cc.use {
		if err := Config.UseProject(created.Id, config.NormalizeProjectType(created.Type)); err != nil {
			return fmt.Errorf("created project %s (%s) but couldn't switch to it: %w", created.Name, created.Id, err)
		}
	}

	if cc.output == "json" {
		return printJSONIndented(toProjectJSON(created))
	}
	fmt.Printf("%s Project created\n\n", SuccessCheck)
	printProject(os.Stdout, created)
	if cc.use {
		fmt.Printf("\nSwitched to %s. Saved to: %s\n", created.Name, Config.GetConfigFile())
	}
	return nil
}
