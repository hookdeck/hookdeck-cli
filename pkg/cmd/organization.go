package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/ansi"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type organizationCmd struct {
	cmd *cobra.Command
}

// newOrganizationCmd is `hookdeck organization`: the organization the signed-in
// key belongs to. Top level, like `project` and `api-key`.
func newOrganizationCmd() *organizationCmd {
	oc := &organizationCmd{}

	oc.cmd = &cobra.Command{
		Use:     "organization",
		Aliases: []string{"organizations", "org"},
		Args:    validators.NoArgs,
		Short:   "Manage the current organization",
		Long: `Show or rename the organization the CLI is signed in to: the organization of the
current project for hookdeck login, or of the key for hookdeck ci.`,
	}

	oc.cmd.AddCommand(newOrganizationGetCmd().cmd)
	oc.cmd.AddCommand(newOrganizationUpdateCmd().cmd)

	return oc
}

type organizationGetCmd struct {
	cmd    *cobra.Command
	output string
}

func newOrganizationGetCmd() *organizationGetCmd {
	gc := &organizationGetCmd{}

	gc.cmd = &cobra.Command{
		Use:   "get",
		Args:  validators.NoArgs,
		Short: "Get the current organization's details",
		Example: `  $ hookdeck organization get
  Acme (org_1a2b3c)
    Slug:            acme
    Sandbox:         false
    MFA required:    true
    SSO:             false
    Directory sync:  false
    Domains:         acme.com
    Created:         2024-03-01T10:00:00.000Z

  $ hookdeck org get --output json`,
		RunE: gc.run,
	}

	gc.cmd.Flags().Var(newOutputFormatValue(&gc.output), "output", "Output format (json)")

	return gc
}

func (gc *organizationGetCmd) run(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	org, err := Config.GetAPIClient().GetOrganization(context.Background())
	if err != nil {
		return orgRouteError("get organization", "viewer", err)
	}
	if gc.output == "json" {
		return printJSONIndented(org)
	}
	printOrganization(os.Stdout, org)
	return nil
}

type organizationUpdateCmd struct {
	cmd    *cobra.Command
	name   string
	output string
}

func newOrganizationUpdateCmd() *organizationUpdateCmd {
	uc := &organizationUpdateCmd{}

	uc.cmd = &cobra.Command{
		Use:   "update",
		Args:  validators.NoArgs,
		Short: "Rename the current organization",
		Long: `Rename the current organization. The name is the only setting the API lets the
CLI change. Needs an organization admin, or an organization API key with the
organizations.write scope.`,
		Example: `  $ hookdeck organization update --name "Acme Inc"`,
		RunE:    uc.run,
	}

	uc.cmd.Flags().StringVar(&uc.name, "name", "", "New organization name, at most 50 characters")
	uc.cmd.Flags().Var(newOutputFormatValue(&uc.output), "output", "Output format (json)")

	return uc
}

func (uc *organizationUpdateCmd) run(cmd *cobra.Command, args []string) error {
	name := strings.TrimSpace(uc.name)
	if name == "" {
		return errors.New("no updates specified (set --name)")
	}
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	org, err := Config.GetAPIClient().UpdateOrganization(context.Background(), hookdeck.OrganizationUpdateRequest{Name: name})
	if err != nil {
		return orgRouteError("update organization", "admin", err)
	}
	if uc.output == "json" {
		return printJSONIndented(org)
	}
	fmt.Printf("%s Organization renamed to %s\n", SuccessCheck, org.Name)
	return nil
}

func printOrganization(w io.Writer, org *hookdeck.Organization) {
	color := ansi.Color(w)
	fmt.Fprintf(w, "%s (%s)\n", color.Bold(org.Name), org.ID)
	if org.Slug != "" {
		fmt.Fprintf(w, "  Slug:            %s\n", org.Slug)
	}
	fmt.Fprintf(w, "  Sandbox:         %t\n", org.Sandbox)
	fmt.Fprintf(w, "  MFA required:    %t\n", org.MFARequired)
	fmt.Fprintf(w, "  SSO:             %t\n", org.SSOEnabled)
	fmt.Fprintf(w, "  Directory sync:  %t\n", org.DirectorySyncEnabled)
	if len(org.Domains) > 0 {
		fmt.Fprintf(w, "  Domains:         %s\n", strings.Join(org.Domains, ", "))
	}
	if org.CreatedAt != "" {
		fmt.Fprintf(w, "  Created:         %s\n", org.CreatedAt)
	}
}

// orgRouteError wraps a failure from an organization route. A 401 there almost
// always means the sign-in has no role in the organization, such as a key that
// hookdeck ci made from a project API key, rather than an expired key. Execute
// would otherwise rewrite it as "your API key is invalid or expired", which
// sends the reader to sign in again with the same kind of key.
func orgRouteError(action, role string, err error) error {
	if !hookdeck.IsUnauthorizedError(err) {
		return fmt.Errorf("failed to %s: %w", action, err)
	}
	return &actionableError{err: fmt.Errorf(
		"failed to %s: this sign-in can't manage the organization (%w).\n\n"+
			"This needs hookdeck login as an organization %s, or hookdeck ci with an organization API key. "+
			"A key from hookdeck ci with a project API key works in its project only. "+
			"If you are an organization %s, your sign-in may have expired: run hookdeck login",
		action, err, role, role)}
}
