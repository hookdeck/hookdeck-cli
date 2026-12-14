package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type requestReplayCmd struct {
	cmd   *cobra.Command
	flags replayFlags
}

func newRequestReplayCmd() *requestReplayCmd {
	rc := &requestReplayCmd{}

	rc.cmd = &cobra.Command{
		Use:   "replay <request-id>",
		Args:  validators.ExactArgs(1),
		Short: "Replay a request",
		Annotations: map[string]string{
			"cli.arguments": `[{"name":"request-id","type":"string","description":"Request ID","required":true}]`,
		},
		Long: `Replay a request by ID: it goes back through the whole pipeline as a new request
with new events, using the current connection rules, filters and transformations.
The original request and its events are left as they were; 'retry' reuses the
original instead.

By default it replays to all active connections on the request's source, which
also backfills connections added after the request arrived. Use
--target-connection-ids to replay to specific connections, or
--target-source-id to replay onto another source.

To replay many requests at once, see 'hookdeck gateway bulk request-replay'.

Examples:
  hookdeck gateway request replay req_abc123
  hookdeck gateway request replay req_abc123 --target-connection-ids web_1,web_2
  hookdeck gateway request replay req_abc123 --target-source-id src_abc123`,
		RunE: rc.runRequestReplayCmd,
	}

	rc.flags.addFlags(rc.cmd, "request")
	return rc
}

func (rc *requestReplayCmd) runRequestReplayCmd(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	res, err := Config.GetAPIClient().ReplayRequest(context.Background(), args[0], rc.flags.target.body())
	if err != nil {
		return fmt.Errorf("failed to replay request: %w", err)
	}
	return rc.flags.report(args[0], "request", res)
}
