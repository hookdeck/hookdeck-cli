package cmd

import (
	"context"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type apiKeyListCmd struct {
	cmd    *cobra.Command
	output string
}

func newAPIKeyListCmd() *apiKeyListCmd {
	lc := &apiKeyListCmd{}

	lc.cmd = &cobra.Command{
		Use:   "list",
		Args:  validators.NoArgs,
		Short: ShortList(ResourceAPIKey),
		Long: `List the active API keys of the current organization.

Secrets are never listed, in either output format: a key's secret is shown only
when it is created or rolled. Keys are identified by ID, label and fingerprint.`,
		Example: `  $ hookdeck api-key list
  ID                 LABEL         TYPE           PROJECT   SCOPES                FINGERPRINT   EXPIRES
  apk_1a2b3c4d5e6f   CI pipeline   organization   -         * (full access)       1a2b3c4d      -
  apk_4d5e6f7a8b9c   Staging app   project        tm_9z8y   gateway.events.read   5e6f7a8b      -

  $ hookdeck api-key list --output json`,
		RunE: lc.run,
	}

	lc.cmd.Flags().Var(newOutputFormatValue(&lc.output), "output", "Output format (json)")

	return lc
}

func (lc *apiKeyListCmd) run(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	keys, err := Config.GetAPIClient().ListAPIKeys(context.Background())
	if err != nil {
		return orgRouteError("list API keys", "admin", err)
	}
	// The API includes project-key secrets in the list. They are dropped here
	// so the list is safe to paste into a ticket or a log.
	for i := range keys {
		keys[i].Key = ""
	}

	if lc.output == "json" {
		return printJSONIndented(keys)
	}
	if len(keys) == 0 {
		fmt.Println("No API keys found.")
		return nil
	}
	printAPIKeyTable(keys)
	return nil
}

func printAPIKeyTable(keys []hookdeck.APIKey) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "ID\tLABEL\tTYPE\tPROJECT\tSCOPES\tFINGERPRINT\tEXPIRES")
	for _, k := range keys {
		projectCol := "-"
		if k.TeamID != "" {
			projectCol = k.TeamID
		} else if len(k.Grants) > 0 {
			projectCol = strings.Join(grantedProjects(k.Grants), ",")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			k.ID, k.Label, k.Type(), projectCol, describeScopes(k.Scopes), orDash(k.KeyFingerprint), orDash(k.ExpiresAt))
	}
	w.Flush()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
