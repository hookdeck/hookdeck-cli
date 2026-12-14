package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type issueTriggerToggleCmd struct {
	cmd    *cobra.Command
	output string
}

func newIssueTriggerEnableCmd() *issueTriggerToggleCmd {
	return newIssueTriggerToggleCmd("enable", ShortEnable(ResourceIssueTrigger),
		"Enable a disabled issue trigger so it opens issues and notifies its channels again.",
		(*hookdeck.Client).EnableIssueTrigger, "enabled")
}

func newIssueTriggerDisableCmd() *issueTriggerToggleCmd {
	return newIssueTriggerToggleCmd("disable", ShortDisable(ResourceIssueTrigger),
		"Disable an active issue trigger. It stops opening issues and notifying channels until re-enabled.",
		(*hookdeck.Client).DisableIssueTrigger, "disabled")
}

func newIssueTriggerToggleCmd(verb, short, long string, call func(*hookdeck.Client, context.Context, string) (*hookdeck.IssueTrigger, error), past string) *issueTriggerToggleCmd {
	ic := &issueTriggerToggleCmd{}

	ic.cmd = &cobra.Command{
		Use:   verb + " <issue-trigger-id-or-name>",
		Args:  validators.ExactArgs(1),
		Short: short,
		Long: long + fmt.Sprintf(`

Examples:
  hookdeck gateway issue-trigger %s it_abc123
  hookdeck gateway issue-trigger %s prod-delivery --output json`, verb, verb),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := Config.Profile.ValidateAPIKey(); err != nil {
				return err
			}
			client := Config.GetAPIClient()
			ctx := context.Background()

			id, err := resolveIssueTriggerID(ctx, client, args[0])
			if err != nil {
				return err
			}
			t, err := call(client, ctx, id)
			if err != nil {
				return fmt.Errorf("failed to %s issue trigger: %w", verb, err)
			}
			if ic.output == "json" {
				return printIssueTriggerJSON(t)
			}
			fmt.Printf(SuccessCheck+" Issue trigger %s: %s (%s)\n", past, issueTriggerLabel(t), t.ID)
			return nil
		},
	}

	ic.cmd.Flags().Var(newOutputFormatValue(&ic.output), "output", "Output format (json)")
	return ic
}
