package cmd

import (
	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type issueTriggerCmd struct {
	cmd *cobra.Command
}

func newIssueTriggerCmd() *issueTriggerCmd {
	ic := &issueTriggerCmd{}

	ic.cmd = &cobra.Command{
		Use:     "issue-trigger",
		Aliases: []string{"issue-triggers"},
		Args:    validators.NoArgs,
		Short:   "Manage your issue triggers",
		Long: `Manage issue triggers: the rules that open an issue and notify channels.

An issue trigger has a type, which decides what it watches, and one or more
notification channels (email, Slack, Microsoft Teams, Discord, PagerDuty,
Opsgenie, Better Uptime, incident.io or Sentry).

Types and their flags:
  delivery        --strategy first_attempt|final_attempt --connections <pattern|ids>
  transformation  --log-level debug|info|warn|error|fatal --transformations <pattern|ids>
  backpressure    --delay <ms> --destinations <pattern|ids>
  request         --rejection-causes <*|list> --sources <pattern|ids>
                  [--excluded-rejection-causes <list>]

To receive issue notifications as webhooks, see 'hookdeck gateway notification webhook'.`,
	}

	ic.cmd.AddCommand(newIssueTriggerListCmd().cmd)
	ic.cmd.AddCommand(newIssueTriggerGetCmd().cmd)
	ic.cmd.AddCommand(newIssueTriggerCreateCmd().cmd)
	ic.cmd.AddCommand(newIssueTriggerUpsertCmd().cmd)
	ic.cmd.AddCommand(newIssueTriggerUpdateCmd().cmd)
	ic.cmd.AddCommand(newIssueTriggerDeleteCmd().cmd)
	ic.cmd.AddCommand(newIssueTriggerEnableCmd().cmd)
	ic.cmd.AddCommand(newIssueTriggerDisableCmd().cmd)

	return ic
}

// addIssueTriggerCmdTo registers the issue-trigger command tree on the given parent (e.g. gateway).
func addIssueTriggerCmdTo(parent *cobra.Command) {
	parent.AddCommand(newIssueTriggerCmd().cmd)
}
