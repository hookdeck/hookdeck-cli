package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

// retryVsReplayHelp is shared by the retry and replay commands, so the two
// explain the difference in the same words. Retry and replay are easy to
// confuse, and picking the wrong one fails in a way that does not say why:
// retry refuses an accepted request with no ignored events, and an event retry
// re-delivers the stored event without running the connection's rules again.
const retryVsReplayHelp = `Retry or replay:
  request replay  Creates a NEW request from the original and runs it through
                  the connections' current filters, transformations and
                  deduplication. Has no eligibility check, and can target
                  any connection. Use it to test a rule you just changed,
                  or to send a request to a connection added after it
                  arrived.
  request retry   Re-runs the SAME request. Only for a request that was
                  rejected or that has ignored events; the API refuses an
                  accepted request with no ignored events.
  event retry     Makes a new delivery attempt for an existing event, to the
                  same destination.`

type requestReplayCmd struct {
	cmd           *cobra.Command
	connectionIDs string
	sourceID      string
	output        string
}

func newRequestReplayCmd() *requestReplayCmd {
	rc := &requestReplayCmd{}

	rc.cmd = &cobra.Command{
		Use:   "replay <request-id>",
		Args:  validators.ExactArgs(1),
		Short: "Replay a request as a new request",
		Long: `Replay a request by ID. Replaying creates a new request from the original
request's headers, path, query and body, and runs it through the connections'
current filters, transformations and deduplication, creating new events. The
original request and its events are not changed. Verification is not run
again: the new request keeps the original's verified result.

By default the replay goes to every connection that is active on the original
request's source now, including connections added since the request arrived,
so a request that was delivered to several destinations is delivered to all of
them again. Use --connection-ids to replay to specific connections, on any
source in the project, or --source-id to replay onto another source's
connections. Given both, every connection must belong to that source. A replay
whose connections are on more than one source creates one new request per
source.

A replay can create no events: a filter, a failed transformation or a
deduplication rule can drop it (a replay inside a deduplication rule's window
is a duplicate of the original), or the new request can be rejected, for
example when the source has no active connections. The output says which, and
names the new request so you can inspect it.

A request whose payload is past your retention window cannot be replayed.

` + retryVsReplayHelp + `

Examples:
  hookdeck gateway request replay req_abc123
  hookdeck gateway request replay req_abc123 --connection-ids web_1,web_2
  hookdeck gateway request replay req_abc123 --source-id src_abc123`,
		RunE: rc.runRequestReplayCmd,
	}

	rc.cmd.Flags().StringVar(&rc.connectionIDs, "connection-ids", "", "Comma-separated connection IDs to replay to, on any source in the project; with --source-id, each must belong to that source (omit for every active connection on the target source)")
	rc.cmd.Flags().StringVar(&rc.sourceID, "source-id", "", "Source ID to replay onto (omit for the original request's source)")
	rc.cmd.Flags().Var(newOutputFormatValue(&rc.output), "output", "Output format (json)")

	return rc
}

func (rc *requestReplayCmd) runRequestReplayCmd(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}

	requestID := args[0]
	client := Config.GetAPIClient()
	ctx := context.Background()

	body := &hookdeck.RequestReplayRequest{
		SourceID:   strings.TrimSpace(rc.sourceID),
		WebhookIDs: splitIDList(rc.connectionIDs),
	}
	// An empty value must not fall back to the default target. Omitting both
	// fields replays to every active connection on the source, so a script
	// passing an unset variable ("--connection-ids $CONN") would redeliver to
	// every destination, production included, and report success.
	if cmd.Flags().Changed("connection-ids") && len(body.WebhookIDs) == 0 {
		return fmt.Errorf("--connection-ids is empty; pass at least one connection ID, or omit the flag to replay to every active connection on the source")
	}
	if cmd.Flags().Changed("source-id") && body.SourceID == "" {
		return fmt.Errorf("--source-id is empty; pass a source ID, or omit the flag to replay onto the original request's source")
	}

	result, err := client.ReplayRequest(ctx, requestID, body)
	if err != nil {
		return fmt.Errorf("failed to replay request: %w", err)
	}

	if rc.output == "json" {
		jsonBytes, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal replay result to json: %w", err)
		}
		fmt.Println(string(jsonBytes))
		return nil
	}

	fmt.Print(formatReplayResult(requestID, result))
	return nil
}

// formatReplayResult describes a replay in words. A replay that creates no
// events is a normal outcome rather than an error — it is what a filter or
// deduplication rule doing its job looks like — but it must not read like a
// replay that delivered, so it is said outright, with the request to inspect.
func formatReplayResult(requestID string, result *hookdeck.RequestReplayResponse) string {
	var b strings.Builder

	newIDs := make([]string, 0, len(result.Requests))
	for _, r := range result.Requests {
		newIDs = append(newIDs, r.ID)
	}

	switch len(newIDs) {
	case 0:
		fmt.Fprintf(&b, "Request %s replayed: no new request was returned.\n", requestID)
	case 1:
		fmt.Fprintf(&b, "Request %s replayed as %s: %d event(s) created.\n", requestID, newIDs[0], len(result.Events))
	default:
		fmt.Fprintf(&b, "Request %s replayed as %d new requests (%s): %d event(s) created.\n",
			requestID, len(newIDs), strings.Join(newIDs, ", "), len(result.Events))
	}

	var accepted []string
	for _, r := range result.Requests {
		if r.RejectionCause != nil && *r.RejectionCause != "" {
			fmt.Fprintf(&b, "  %s was rejected: %s\n", r.ID, *r.RejectionCause)
		} else {
			accepted = append(accepted, r.ID)
		}
	}

	for _, e := range result.Events {
		fmt.Fprintf(&b, "  %s  connection %s  %s\n", e.ID, e.WebhookID, e.Status)
	}

	// A rejected request has no ignored events to look at, so the pointer
	// goes only to the requests that were accepted and still made nothing.
	if len(result.Events) == 0 && len(accepted) > 0 {
		b.WriteString("No events were created. The new request's ignored events say why, such as a filter, a failed transformation or a duplicate inside a deduplication window:\n")
		for _, id := range accepted {
			fmt.Fprintf(&b, "  hookdeck gateway request ignored-events %s\n", id)
		}
	}

	return b.String()
}

// splitIDList splits a comma-separated list of IDs, trimming spaces and
// dropping empty entries, so "web_1, web_2," sends two IDs rather than three.
func splitIDList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var ids []string
	for _, id := range strings.Split(s, ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
