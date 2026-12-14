package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

// webhookNotificationTopics is documented in help only. The CLI does not check
// topics itself: the API names the valid ones in its 422, and a list copied here
// would drift from it.
const webhookNotificationTopics = "issue.opened, issue.updated, event.successful, deprecated.attempt-failed"

type notificationWebhookCmd struct {
	cmd *cobra.Command
}

func newNotificationWebhookCmd() *notificationWebhookCmd {
	nc := &notificationWebhookCmd{}

	nc.cmd = &cobra.Command{
		Use:     "webhook",
		Aliases: []string{"webhooks"},
		Args:    validators.NoArgs,
		Short:   "Manage webhook notifications for the project",
		Long: `Send the project's notifications as webhooks to one of its sources.

The API has one operation for this, and it has no read counterpart: every call
sets enabled, topics and source together, and the current settings cannot be
fetched. 'disable' therefore still needs --source-id.

Topics: ` + webhookNotificationTopics + `.`,
	}

	nc.cmd.AddCommand(newNotificationWebhookToggleCmd(true).cmd)
	nc.cmd.AddCommand(newNotificationWebhookToggleCmd(false).cmd)

	return nc
}

type notificationWebhookToggleCmd struct {
	cmd *cobra.Command

	enable   bool
	topics   string
	sourceID string
	output   string
}

func newNotificationWebhookToggleCmd(enable bool) *notificationWebhookToggleCmd {
	nc := &notificationWebhookToggleCmd{enable: enable}

	if enable {
		nc.cmd = &cobra.Command{
			Use:   "enable",
			Args:  validators.NoArgs,
			Short: "Enable webhook notifications, or change their topics or source",
			Long: `Enable webhook notifications for the project and set the topics and the source
they are delivered to. Run it again with different flags to change either.

Topics: ` + webhookNotificationTopics + `.

Examples:
  hookdeck gateway notification webhook enable --source-id src_abc123 --topics issue.opened,issue.updated`,
		}
		nc.cmd.Flags().StringVar(&nc.topics, "topics", "", "Topics to deliver (comma-separated) [required]")
		nc.cmd.MarkFlagRequired("topics")
	} else {
		nc.cmd = &cobra.Command{
			Use:   "disable",
			Args:  validators.NoArgs,
			Short: "Disable webhook notifications",
			Long: `Disable webhook notifications for the project.

The API requires a source and a topics list even to disable, so --source-id is
required. --topics is optional and is stored as given (empty by default).

Examples:
  hookdeck gateway notification webhook disable --source-id src_abc123`,
		}
		nc.cmd.Flags().StringVar(&nc.topics, "topics", "", "Topics to keep stored while disabled (comma-separated, optional)")
	}
	nc.cmd.PreRunE = nc.validateFlags
	nc.cmd.RunE = nc.runCmd

	nc.cmd.Flags().StringVar(&nc.sourceID, "source-id", "", "ID of the source notifications are delivered to [required]")
	nc.cmd.MarkFlagRequired("source-id")
	nc.cmd.Flags().Var(newOutputFormatValue(&nc.output), "output", "Output format (json)")

	return nc
}

func (nc *notificationWebhookToggleCmd) validateFlags(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	return rejectEmptyFlags(cmd)
}

// buildRequest maps the flags to the request. Topics is always a non-nil slice
// so that "no topics" is sent as [] rather than null; the API requires the field.
func (nc *notificationWebhookToggleCmd) buildRequest() *hookdeck.WebhookNotificationsRequest {
	topics := splitIssueTriggerList(nc.topics)
	if topics == nil {
		topics = []string{}
	}
	return &hookdeck.WebhookNotificationsRequest{
		Enabled:  nc.enable,
		Topics:   topics,
		SourceID: nc.sourceID,
	}
}

func (nc *notificationWebhookToggleCmd) runCmd(cmd *cobra.Command, args []string) error {
	res, err := Config.GetAPIClient().SetWebhookNotifications(context.Background(), nc.buildRequest())
	if err != nil {
		verb := "disable"
		if nc.enable {
			verb = "enable"
		}
		return fmt.Errorf("failed to %s webhook notifications: %w", verb, err)
	}

	if nc.output == "json" {
		return printIssueTriggerJSON(res)
	}

	if res.Enabled {
		fmt.Printf(SuccessCheck+" Webhook notifications enabled: %s -> %s\n", strings.Join(res.Topics, ","), res.SourceID)
	} else {
		fmt.Printf(SuccessCheck+" Webhook notifications disabled (source %s)\n", res.SourceID)
	}
	return nil
}
