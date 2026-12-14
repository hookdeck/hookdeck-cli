package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type eventReplayCmd struct {
	cmd   *cobra.Command
	flags replayFlags
}

func newEventReplayCmd() *eventReplayCmd {
	ec := &eventReplayCmd{}

	ec.cmd = &cobra.Command{
		Use:   "replay <event-id>",
		Args:  validators.ExactArgs(1),
		Short: "Replay an event",
		Annotations: map[string]string{
			"cli.arguments": `[{"name":"event-id","type":"string","description":"Event ID","required":true}]`,
		},
		Long: `Replay an event by ID: its original request goes back through the whole pipeline,
creating a new request and new events. The original event is left as it was,
which is what separates a replay from a retry.

By default it replays to the same connection as the original event. Use
--target-connection-ids to replay to other connections, or --target-source-id
to replay onto another source (alone, onto all of that source's active
connections).

To replay many events at once, see 'hookdeck gateway bulk'.

Examples:
  hookdeck gateway event replay evt_abc123
  hookdeck gateway event replay evt_abc123 --target-connection-ids web_1,web_2
  hookdeck gateway event replay evt_abc123 --target-source-id src_abc123`,
		RunE: ec.runEventReplayCmd,
	}

	ec.flags.addFlags(ec.cmd, "event")
	return ec
}

func (ec *eventReplayCmd) runEventReplayCmd(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	res, err := Config.GetAPIClient().ReplayEvent(context.Background(), args[0], ec.flags.target.body())
	if err != nil {
		return fmt.Errorf("failed to replay event: %w", err)
	}
	return ec.flags.report(args[0], "event", res)
}
