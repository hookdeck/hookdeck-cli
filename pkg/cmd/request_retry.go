package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type requestRetryCmd struct {
	cmd           *cobra.Command
	connectionIDs string
}

func newRequestRetryCmd() *requestRetryCmd {
	rc := &requestRetryCmd{}

	rc.cmd = &cobra.Command{
		Use:   "retry <request-id>",
		Args:  validators.ExactArgs(1),
		Short: "Retry a rejected request or its ignored events",
		Long: `Retry a request by ID. Retrying re-runs the same request: it is only
accepted for a request that was rejected, or that has ignored events (for
example, events a filter dropped). By default retries on all connections. Use
--connection-ids to retry only for specific connections.

To run an accepted request with no ignored events through your connections
again, for example after changing a rule, replay it with
'hookdeck gateway request replay <request-id>'.

` + retryVsReplayHelp + `

Examples:
  hookdeck gateway request retry req_abc123
  hookdeck gateway request retry req_abc123 --connection-ids web_1,web_2`,
		RunE: rc.runRequestRetryCmd,
	}

	rc.cmd.Flags().StringVar(&rc.connectionIDs, "connection-ids", "", "Comma-separated connection IDs to retry (omit to retry all)")

	return rc
}

func (rc *requestRetryCmd) runRequestRetryCmd(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}

	requestID := args[0]
	client := Config.GetAPIClient()
	ctx := context.Background()

	body := &hookdeck.RequestRetryRequest{WebhookIDs: splitIDList(rc.connectionIDs)}
	// As with replay, an empty value must not fall back to every connection:
	// "--connection-ids $CONN" with CONN unset would otherwise retry the
	// request on all of them, and a refusal would suggest an untargeted replay.
	if cmd.Flags().Changed("connection-ids") && len(body.WebhookIDs) == 0 {
		return fmt.Errorf("--connection-ids is empty; pass at least one connection ID, or omit the flag to retry on every connection")
	}

	result, err := client.RetryRequest(ctx, requestID, body)
	if err != nil {
		return fmt.Errorf("failed to retry request: %w", retryIneligibleHint(err, requestID, rc.connectionIDs))
	}
	// Say how many events the retry produced. A retry that matches no
	// connection is accepted and creates nothing, and "retry requested" reads
	// the same for both.
	if len(result.Events) == 0 {
		return fmt.Errorf("request %s was retried but matched no connection, so no events were created", requestID)
	}
	fmt.Printf("Request %s retried: %d event(s) created.\n", requestID, len(result.Events))
	return nil
}

// retryIneligibleHint points a refused retry at replay. The API refuses to
// retry a request that was accepted and has no ignored events, and says only
// that it is "not eligible for retry", which leaves the user with no way
// forward; replay is the operation that does what they were trying to do.
//
// The suggested command keeps the connections the retry was limited to. A
// replay with no targeting goes to every active connection on the source, so
// dropping them would turn a retry of one connection into a redelivery to all.
func retryIneligibleHint(err error, requestID, connectionIDs string) error {
	var apiErr *hookdeck.APIError
	if !errors.As(err, &apiErr) || !strings.Contains(apiErr.Message, "not eligible for retry") {
		return err
	}
	replay := "hookdeck gateway request replay " + requestID
	scope := "every active connection on its source"
	if ids := splitIDList(connectionIDs); len(ids) > 0 {
		replay += " --connection-ids " + strings.Join(ids, ",")
		scope = "the same connections"
	}
	return fmt.Errorf("%w\n\nRetry only re-runs a request that was rejected or that has ignored events. To run this request through %s again as a new request, replay it:\n  %s", err, scope, replay)
}
