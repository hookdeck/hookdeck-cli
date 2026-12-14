package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

const issueTriggerCreateExamples = `
Examples:
  # Email every eligible member when a delivery fails for the last time
  hookdeck gateway issue-trigger create --type delivery --strategy final_attempt --connections "*" --email

  # Slack and PagerDuty for transformation errors on one transformation
  hookdeck gateway issue-trigger create --type transformation --log-level error \
    --transformations trs_abc123 --slack-channel "#alerts" --pagerduty

  # Backpressure: delay over 10 minutes (600000 ms) on any destination
  hookdeck gateway issue-trigger create --type backpressure --delay 600000 --destinations "*" --email

  # Rejected requests, except sources that have no connection
  hookdeck gateway issue-trigger create --type request --rejection-causes "*" \
    --excluded-rejection-causes NO_CONNECTION --sources "*" --email`

type issueTriggerCreateCmd struct {
	cmd *cobra.Command

	flags     issueTriggerFlags
	name      string
	issueType string
	output    string
}

func newIssueTriggerCreateCmd() *issueTriggerCreateCmd {
	ic := &issueTriggerCreateCmd{}

	ic.cmd = &cobra.Command{
		Use:     "create",
		Args:    validators.NoArgs,
		Short:   ShortCreate(ResourceIssueTrigger),
		Long:    "Create a new issue trigger.\n" + issueTriggerCreateExamples,
		PreRunE: ic.validateFlags,
		RunE:    ic.runIssueTriggerCreateCmd,
	}

	ic.cmd.Flags().StringVar(&ic.name, "name", "", "Unique name to reference the trigger by (optional)")
	ic.cmd.Flags().StringVar(&ic.issueType, "type", "", "Issue trigger type (delivery, transformation, backpressure, request) [required]")
	ic.cmd.MarkFlagRequired("type")
	ic.flags.addFlags(ic.cmd)
	ic.cmd.Flags().Var(newOutputFormatValue(&ic.output), "output", "Output format (json)")

	return ic
}

func (ic *issueTriggerCreateCmd) validateFlags(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	return rejectEmptyFlags(cmd)
}

// buildRequest maps the flags to the create/upsert request body.
func (ic *issueTriggerCreateCmd) buildRequest() (*hookdeck.IssueTriggerCreateRequest, error) {
	return buildIssueTriggerCreateRequest(ic.cmd, &ic.flags, ic.name, ic.issueType)
}

func buildIssueTriggerCreateRequest(cmd *cobra.Command, f *issueTriggerFlags, name, rawType string) (*hookdeck.IssueTriggerCreateRequest, error) {
	typ, err := parseIssueTriggerType(rawType)
	if err != nil {
		return nil, err
	}
	configs, err := f.buildConfigs(cmd, typ)
	if err != nil {
		return nil, err
	}
	channels, err := f.buildChannels(cmd)
	if err != nil {
		return nil, err
	}
	req := &hookdeck.IssueTriggerCreateRequest{
		Name:     name,
		Type:     typ,
		Channels: channels,
	}
	if len(configs) > 0 {
		req.Configs = configs
	}
	return req, nil
}

func (ic *issueTriggerCreateCmd) runIssueTriggerCreateCmd(cmd *cobra.Command, args []string) error {
	req, err := ic.buildRequest()
	if err != nil {
		return err
	}

	t, err := Config.GetAPIClient().CreateIssueTrigger(context.Background(), req)
	if err != nil {
		return fmt.Errorf("failed to create issue trigger: %w", err)
	}

	if ic.output == "json" {
		return printIssueTriggerJSON(t)
	}
	fmt.Println(SuccessCheck + " Issue trigger created successfully")
	fmt.Println()
	printIssueTrigger(t)
	return nil
}
