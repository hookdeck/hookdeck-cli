package cmd

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type issueTriggerUpsertCmd struct {
	cmd *cobra.Command

	flags     issueTriggerFlags
	name      string
	issueType string
	dryRun    bool
	output    string
}

func newIssueTriggerUpsertCmd() *issueTriggerUpsertCmd {
	ic := &issueTriggerUpsertCmd{}

	ic.cmd = &cobra.Command{
		Use:   "upsert <name>",
		Args:  validators.ExactArgs(1),
		Short: ShortUpsert(ResourceIssueTrigger),
		Long: LongUpsertIntro(ResourceIssueTrigger) + `

The API replaces the trigger's type, configs and channels on every upsert, so
each call must carry --type and at least one channel flag, whether the trigger
exists or not.

Examples:
  hookdeck gateway issue-trigger upsert prod-delivery --type delivery --strategy final_attempt --connections "*" --email
  hookdeck gateway issue-trigger upsert prod-delivery --type delivery --strategy first_attempt --connections "*" --slack-channel "#alerts" --dry-run`,
		PreRunE: ic.validateFlags,
		RunE:    ic.runIssueTriggerUpsertCmd,
	}

	ic.cmd.Flags().StringVar(&ic.issueType, "type", "", "Issue trigger type (delivery, transformation, backpressure, request) [required]")
	ic.cmd.MarkFlagRequired("type")
	ic.flags.addFlags(ic.cmd)
	ic.cmd.Flags().BoolVar(&ic.dryRun, "dry-run", false, "Preview changes without applying")
	ic.cmd.Flags().Var(newOutputFormatValue(&ic.output), "output", "Output format (json)")

	return ic
}

func (ic *issueTriggerUpsertCmd) validateFlags(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	ic.name = args[0]
	return rejectEmptyFlags(cmd)
}

func (ic *issueTriggerUpsertCmd) runIssueTriggerUpsertCmd(cmd *cobra.Command, args []string) error {
	req, err := buildIssueTriggerCreateRequest(ic.cmd, &ic.flags, ic.name, ic.issueType)
	if err != nil {
		return err
	}
	if len(req.Channels) == 0 {
		return fmt.Errorf("upsert replaces the trigger's channels, so at least one channel flag is required (e.g. --email, --slack-channel)")
	}

	client := Config.GetAPIClient()
	ctx := context.Background()

	if ic.dryRun {
		existing, err := client.ListIssueTriggers(ctx, map[string]string{"name": ic.name})
		if err != nil {
			return fmt.Errorf("dry-run: failed to check existing issue trigger: %w", err)
		}
		// The name filter is not trusted to be an exact match (the resolver
		// checks it too), so a trigger with a similar name is not reported as
		// the one that would be updated.
		var existingID string
		for i := range existing.Models {
			if m := &existing.Models[i]; m.Name != nil && *m.Name == ic.name {
				existingID = m.ID
				break
			}
		}
		if ic.output == "json" {
			preview := map[string]interface{}{"dry_run": true, "action": "create", "name": ic.name, "request": req}
			if existingID != "" {
				preview["action"] = "update"
				preview["id"] = existingID
			}
			b, err := json.MarshalIndent(preview, "", "  ")
			if err != nil {
				return fmt.Errorf("failed to marshal to json: %w", err)
			}
			fmt.Println(string(b))
			return nil
		}
		if existingID != "" {
			fmt.Printf("-- Dry Run: UPDATE --\nIssue trigger '%s' (%s) would be updated.\n", ic.name, existingID)
		} else {
			fmt.Printf("-- Dry Run: CREATE --\nIssue trigger '%s' would be created.\n", ic.name)
		}
		return nil
	}

	t, err := client.UpsertIssueTrigger(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to upsert issue trigger: %w", err)
	}

	if ic.output == "json" {
		return printIssueTriggerJSON(t)
	}
	fmt.Println(SuccessCheck + " Issue trigger upserted successfully")
	fmt.Println()
	printIssueTrigger(t)
	return nil
}
