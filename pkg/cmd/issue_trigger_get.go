package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type issueTriggerGetCmd struct {
	cmd    *cobra.Command
	output string
}

func newIssueTriggerGetCmd() *issueTriggerGetCmd {
	ic := &issueTriggerGetCmd{}

	ic.cmd = &cobra.Command{
		Use:   "get <issue-trigger-id-or-name>",
		Args:  validators.ExactArgs(1),
		Short: ShortGet(ResourceIssueTrigger),
		Long: LongGetIntro(ResourceIssueTrigger) + `

Examples:
  hookdeck gateway issue-trigger get it_abc123
  hookdeck gateway issue-trigger get prod-delivery --output json`,
		RunE: ic.runIssueTriggerGetCmd,
	}

	ic.cmd.Flags().Var(newOutputFormatValue(&ic.output), "output", "Output format (json)")

	return ic
}

func (ic *issueTriggerGetCmd) runIssueTriggerGetCmd(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	client := Config.GetAPIClient()
	ctx := context.Background()

	id, err := resolveIssueTriggerID(ctx, client, args[0])
	if err != nil {
		return err
	}
	t, err := client.GetIssueTrigger(ctx, id)
	if err != nil {
		return fmt.Errorf("failed to get issue trigger: %w", err)
	}

	if ic.output == "json" {
		return printIssueTriggerJSON(t)
	}
	fmt.Println()
	printIssueTrigger(t)
	fmt.Printf("  Created:  %s\n", t.CreatedAt.Format("2006-01-02 15:04:05"))
	fmt.Printf("  Updated:  %s\n", t.UpdatedAt.Format("2006-01-02 15:04:05"))
	fmt.Println()
	return nil
}
