package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type issueTriggerDeleteCmd struct {
	cmd    *cobra.Command
	force  bool
	output string
}

func newIssueTriggerDeleteCmd() *issueTriggerDeleteCmd {
	ic := &issueTriggerDeleteCmd{}

	ic.cmd = &cobra.Command{
		Use:   "delete <issue-trigger-id-or-name>",
		Args:  validators.ExactArgs(1),
		Short: ShortDelete(ResourceIssueTrigger),
		Long: LongDeleteIntro(ResourceIssueTrigger) + `

Asks for confirmation in a terminal. Without a terminal it refuses unless
--force is set.

Examples:
  hookdeck gateway issue-trigger delete it_abc123
  hookdeck gateway issue-trigger delete prod-delivery --force`,
		PreRunE: ic.validateFlags,
		RunE:    ic.runIssueTriggerDeleteCmd,
	}

	ic.cmd.Flags().BoolVar(&ic.force, "force", false, "Force delete without confirmation")
	ic.cmd.Flags().Var(newOutputFormatValue(&ic.output), "output", "Output format (json)")

	return ic
}

func (ic *issueTriggerDeleteCmd) validateFlags(cmd *cobra.Command, args []string) error {
	return Config.Profile.ValidateAPIKey()
}

func (ic *issueTriggerDeleteCmd) runIssueTriggerDeleteCmd(cmd *cobra.Command, args []string) error {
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

	if !ic.force {
		proceed, err := confirmDestructiveAction(
			fmt.Sprintf("\nAre you sure you want to delete issue trigger '%s' (%s)?", issueTriggerLabel(t), id),
			"Deletion cancelled.",
			"force",
		)
		if err != nil {
			return err
		}
		if !proceed {
			return nil
		}
	}

	if err := client.DeleteIssueTrigger(ctx, id); err != nil {
		return fmt.Errorf("failed to delete issue trigger: %w", err)
	}

	if ic.output == "json" {
		return printIssueTriggerJSON(map[string]string{"id": id})
	}
	fmt.Printf(SuccessCheck+" Issue trigger deleted: %s (%s)\n", issueTriggerLabel(t), id)
	return nil
}
