package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// replayFlags are the flags shared by `gateway event replay` and
// `gateway request replay`, and by the target half of `gateway bulk
// request-replay create`.
//
// They are --target-source-id and --target-connection-ids rather than
// --source-id and --connection-ids because the bulk replay already uses
// --source-id as a filter for which requests to replay; one spelling for
// "where it goes" across single and bulk keeps the two from meaning different
// things under the same name.
type replayFlags struct {
	target bulkTargetFlags
	output string
}

func (r *replayFlags) addFlags(cmd *cobra.Command, noun string) {
	r.target.addFlags(cmd, noun)
	cmd.Flags().Var(newOutputFormatValue(&r.output), "output", "Output format (json)")
}

// report prints a replay's result. A replay that created no events is an
// error, as it is for `request retry`: the API accepts it (the new request is
// recorded as rejected, typically NO_CONNECTION when the target has no active
// connection) and "replayed" would read the same as a delivery that happened.
func (r *replayFlags) report(id, noun string, res *hookdeck.ReplayResponse) error {
	if r.output == "json" {
		if err := printJSON(res); err != nil {
			return err
		}
	} else if len(res.Events) > 0 {
		fmt.Printf("%s %s replayed: %d request(s), %d event(s) created.\n",
			capitalise(noun), id, len(res.Requests), len(res.Events))
	}
	if len(res.Events) == 0 {
		cause := ""
		for _, rq := range res.Requests {
			if rq.RejectionCause != nil {
				cause = " (rejected: " + *rq.RejectionCause + ")"
				break
			}
		}
		return fmt.Errorf("%s %s was replayed but created no events%s; check the target has an active connection", noun, id, cause)
	}
	return nil
}
