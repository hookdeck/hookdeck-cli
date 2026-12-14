package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type issueTriggerUpdateCmd struct {
	cmd *cobra.Command

	flags  issueTriggerFlags
	name   string
	output string
}

func newIssueTriggerUpdateCmd() *issueTriggerUpdateCmd {
	ic := &issueTriggerUpdateCmd{}

	ic.cmd = &cobra.Command{
		Use:   "update <issue-trigger-id-or-name>",
		Args:  validators.ExactArgs(1),
		Short: ShortUpdate(ResourceIssueTrigger),
		Long: LongUpdateIntro(ResourceIssueTrigger) + `

The trigger's type cannot change. Config flags are merged into the stored
configs, so --delay alone changes only the delay. Channel flags replace the
whole channel set: to keep email and add Slack, pass both --email and
--slack-channel.

Examples:
  hookdeck gateway issue-trigger update it_abc123 --name prod-delivery
  hookdeck gateway issue-trigger update prod-delivery --strategy first_attempt
  hookdeck gateway issue-trigger update it_abc123 --slack-channel "#alerts" --pagerduty`,
		PreRunE: ic.validateFlags,
		RunE:    ic.runIssueTriggerUpdateCmd,
	}

	ic.cmd.Flags().StringVar(&ic.name, "name", "", "New unique name")
	ic.flags.addFlags(ic.cmd)
	ic.cmd.Flags().Var(newOutputFormatValue(&ic.output), "output", "Output format (json)")

	return ic
}

func (ic *issueTriggerUpdateCmd) validateFlags(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	return rejectEmptyFlags(cmd)
}

// buildUpdateRequest maps flags to the update body. Config flags need the
// stored trigger: the API replaces configs as a whole and requires every field
// of the type's config object, so a single changed field is merged over the
// existing configs. existing is nil when no config flag was set.
func buildIssueTriggerUpdateRequest(cmd *cobra.Command, f *issueTriggerFlags, name string, existing *hookdeck.IssueTrigger) (*hookdeck.IssueTriggerUpdateRequest, error) {
	req := &hookdeck.IssueTriggerUpdateRequest{Name: name}

	if existing != nil {
		patch, err := f.buildConfigs(cmd, existing.Type)
		if err != nil {
			return nil, err
		}
		merged := map[string]interface{}{}
		for k, v := range existing.Configs {
			merged[k] = v
		}
		for k, v := range patch {
			merged[k] = v
		}
		req.Configs = merged
	}

	channels, err := f.buildChannels(cmd)
	if err != nil {
		return nil, err
	}
	if len(channels) > 0 {
		req.Channels = channels
	}

	if req.Name == "" && req.Configs == nil && req.Channels == nil {
		return nil, fmt.Errorf("no updates specified (set at least one of --name, a config flag such as --strategy or --delay, or a channel flag such as --email)")
	}
	return req, nil
}

func (ic *issueTriggerUpdateCmd) runIssueTriggerUpdateCmd(cmd *cobra.Command, args []string) error {
	client := Config.GetAPIClient()
	ctx := context.Background()

	id, err := resolveIssueTriggerID(ctx, client, args[0])
	if err != nil {
		return err
	}

	var existing *hookdeck.IssueTrigger
	if len(ic.flags.configFlagsSet(cmd)) > 0 {
		existing, err = client.GetIssueTrigger(ctx, id)
		if err != nil {
			return fmt.Errorf("failed to load issue trigger for merge: %w", err)
		}
	}

	req, err := buildIssueTriggerUpdateRequest(cmd, &ic.flags, ic.name, existing)
	if err != nil {
		return err
	}

	t, err := client.UpdateIssueTrigger(ctx, id, req)
	if err != nil {
		return fmt.Errorf("failed to update issue trigger: %w", err)
	}

	if ic.output == "json" {
		return printIssueTriggerJSON(t)
	}
	fmt.Println(SuccessCheck + " Issue trigger updated successfully")
	fmt.Println()
	printIssueTrigger(t)
	return nil
}
