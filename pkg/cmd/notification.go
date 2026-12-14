package cmd

import (
	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type notificationCmd struct {
	cmd *cobra.Command
}

func newNotificationCmd() *notificationCmd {
	nc := &notificationCmd{}

	nc.cmd = &cobra.Command{
		Use:     "notification",
		Aliases: []string{"notifications"},
		Args:    validators.NoArgs,
		Short:   "Manage project notifications",
		Long: `Manage how the current project sends notifications.

Notifications are project-wide: they are delivered to one of the project's own
sources, so a connection from that source decides where they go.`,
	}

	nc.cmd.AddCommand(newNotificationWebhookCmd().cmd)

	return nc
}

// addNotificationCmdTo registers the notification command tree on the given parent (e.g. gateway).
func addNotificationCmdTo(parent *cobra.Command) {
	parent.AddCommand(newNotificationCmd().cmd)
}
