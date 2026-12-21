package cmd

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

// rollDelays maps --delay to the API's delay_sec. These are the only three
// values the API accepts.
var rollDelays = map[string]int{"0": 0, "1h": 3600, "24h": 86400}

type apiKeyRollCmd struct {
	cmd    *cobra.Command
	delay  string
	force  bool
	output string
}

func newAPIKeyRollCmd() *apiKeyRollCmd {
	rc := &apiKeyRollCmd{}

	rc.cmd = &cobra.Command{
		Use:   "roll <api-key-id>",
		Args:  validators.ExactArgs(1),
		Short: "Replace an API key with a new one",
		Long: `Replace an API key with a new one: same label, type, scopes and projects, but a
new ID and a new secret. Use the new ID from now on.

The current key keeps working for --delay after the roll (1h by default), so
running integrations keep working while you deploy the new secret. Then it
expires. --delay 0 expires it at once.

If the key is the organization API key the CLI is signed in with, the CLI stops
working with it when it expires: save the new key with hookdeck ci --api-key.

The new secret is printed once, in both output formats. Rolling asks for
confirmation; pass --force to skip it in scripts.`,
		Example: `  hookdeck api-key roll apk_1a2b3c4d5e6f

  # The current key stops working at once
  hookdeck api-key roll apk_1a2b3c4d5e6f --delay 0 --force`,
		Annotations: map[string]string{
			"cli.arguments": `[
				{"name":"api-key-id","type":"string","description":"The ID of the API key to roll.","required":true}
			]`,
		},
		RunE: rc.run,
	}

	rc.cmd.Flags().StringVar(&rc.delay, "delay", "1h", "How long the current key keeps working after the roll: 0, 1h or 24h")
	rc.cmd.Flags().BoolVar(&rc.force, "force", false, "Roll without confirmation")
	rc.cmd.Flags().Var(newOutputFormatValue(&rc.output), "output", "Output format (json); includes the new secret")

	return rc
}

func (rc *apiKeyRollCmd) run(cmd *cobra.Command, args []string) error {
	delaySec, ok := rollDelays[rc.delay]
	if !ok {
		return fmt.Errorf("invalid --delay %q (must be 0, 1h or 24h)", rc.delay)
	}
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	id := args[0]

	when := "at once"
	if delaySec > 0 {
		when = "in " + rc.delay
	}
	// Rolling the key the CLI is signed in with takes the CLI's own access
	// away, so say so. This never blocks the roll.
	current := isCurrentAPIKey(context.Background(), id)

	if !rc.force {
		prompt := fmt.Sprintf("\nRoll API key %s? It stops working %s, and a new key replaces it.", id, when)
		if current {
			prompt += currentKeyNote
		}
		proceed, err := confirmDestructiveAction(prompt, "Roll cancelled.", "force")
		if err != nil || !proceed {
			return err
		}
	}

	key, err := Config.GetAPIClient().RollAPIKey(context.Background(), id, hookdeck.APIKeyRollRequest{DelaySec: delaySec})
	if err != nil {
		return orgRouteError("roll API key", "admin", err)
	}
	if rc.output == "json" {
		if err := printJSONIndented(key); err != nil {
			return err
		}
	} else {
		fmt.Printf("%s API key %s rolled. Its replacement is %s:\n\n", SuccessCheck, id, key.ID)
		printAPIKey(os.Stdout, key, true)
	}
	if current {
		reportCurrentKeyLost(currentKeyWriter, true, when)
	}
	return nil
}
