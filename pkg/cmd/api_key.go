package cmd

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/ansi"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/project"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

// ResourceAPIKey is the resource name for shared help text.
const ResourceAPIKey = "API key"

type apiKeyCmd struct {
	cmd *cobra.Command
}

// newAPIKeyCmd is `hookdeck api-key`. It is top level, beside `project`,
// because API keys belong to the organization rather than to one product.
func newAPIKeyCmd() *apiKeyCmd {
	ac := &apiKeyCmd{}

	ac.cmd = &cobra.Command{
		Use:     "api-key",
		Aliases: []string{"api-keys"},
		Args:    validators.NoArgs,
		Short:   "Manage the organization's API keys",
		Long: `Manage the API keys of the current organization: organization keys, which work
in every project or in the projects their grants name, and project keys, which
work in one project.

These commands need a sign-in that can manage keys: hookdeck login as an
organization admin, or hookdeck ci with an organization API key. An organization
API key needs the api-keys.read scope to list keys and api-keys.write to change
them, and can only manage project keys, with scopes it holds itself.

A key's secret is shown once, when it is created or rolled. Store it then.`,
	}

	ac.cmd.AddCommand(newAPIKeyListCmd().cmd)
	ac.cmd.AddCommand(newAPIKeyCreateCmd().cmd)
	ac.cmd.AddCommand(newAPIKeyUpdateCmd().cmd)
	ac.cmd.AddCommand(newAPIKeyRollCmd().cmd)
	ac.cmd.AddCommand(newAPIKeyDeleteCmd().cmd)

	return ac
}

// resolveGrants turns --grants into the API's grants object: project IDs as
// keys, true as the value. Names are looked up in the projects the key can
// list; IDs are sent as given, so a list of IDs costs no request.
func resolveGrants(client *hookdeck.Client, refs []string) (map[string]bool, error) {
	grants := make(map[string]bool, len(refs))
	var projects []hookdeck.Project
	listed := false
	for _, ref := range refs {
		if looksLikeProjectID(ref) {
			grants[ref] = true
			continue
		}
		if !listed {
			var err error
			projects, err = client.ListProjects()
			if err != nil {
				return nil, fmt.Errorf("could not list projects to resolve --grants %q: %w", ref, err)
			}
			listed = true
		}
		item, err := project.ResolveProjectRef(projects, ref)
		if err != nil {
			return nil, fmt.Errorf("--grants: %w", err)
		}
		grants[item.Id] = true
	}
	return grants, nil
}

// printAPIKey prints one key for people. The secret is printed only when
// showSecret is set, which create and roll do: it is the one time it is shown.
func printAPIKey(w io.Writer, key *hookdeck.APIKey, showSecret bool) {
	color := ansi.Color(w)
	fmt.Fprintf(w, "%s (%s)\n", color.Bold(key.Label), key.ID)
	fmt.Fprintf(w, "  Type:        %s\n", key.Type())
	if key.TeamID != "" {
		fmt.Fprintf(w, "  Project:     %s\n", key.TeamID)
	}
	fmt.Fprintf(w, "  Scopes:      %s\n", describeScopes(key.Scopes))
	if len(key.Grants) > 0 {
		fmt.Fprintf(w, "  Projects:    %s\n", strings.Join(grantedProjects(key.Grants), ", "))
	}
	if key.KeyFingerprint != "" {
		fmt.Fprintf(w, "  Fingerprint: %s\n", key.KeyFingerprint)
	}
	if key.ExpiresAt != "" {
		fmt.Fprintf(w, "  Expires:     %s\n", key.ExpiresAt)
	}
	if showSecret && key.Key != "" {
		fmt.Fprintf(w, "\n  Secret: %s\n", key.Key)
		fmt.Fprintln(w, "  This is the only time the secret is shown. Store it now.")
	}
}

func describeScopes(scopes []string) string {
	if len(scopes) == 0 {
		return "-"
	}
	if len(scopes) == 1 && scopes[0] == "*" {
		return "* (full access)"
	}
	return strings.Join(scopes, ", ")
}

func grantedProjects(grants map[string]hookdeck.APIKeyGrant) []string {
	ids := make([]string, 0, len(grants))
	for id := range grants {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
