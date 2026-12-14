package cmd

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/ansi"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type requestListCmd struct {
	cmd *cobra.Command

	filters requestFilters

	include string
	orderBy string
	dir     string
	limit   int
	next    string
	prev    string
	output  string
}

func newRequestListCmd() *requestListCmd {
	rc := &requestListCmd{}

	rc.cmd = &cobra.Command{
		Use:   "list",
		Args:  validators.NoArgs,
		Short: ShortList(ResourceRequest),
		Long: `List requests (raw inbound webhooks). Filter by source ID.

Use --search-term to find a complete value across the body, headers, parsed query or path
at once. --events-count 0 finds requests that produced no events, which is the usual reason a
webhook appears to have gone missing.

Use --include=data with --output=json to get each request's payload in the results, instead of
fetching requests one at a time. Without --limit, the limit is then 10 instead of 100.

Examples:
  hookdeck gateway request list
  hookdeck gateway request list --source-id src_abc123 --limit 20
  hookdeck gateway request list --search-term cus_1234
  hookdeck gateway request list --events-count 0
  hookdeck gateway request list --source-id src_abc123 --include data --output json`,
		RunE: rc.runRequestListCmd,
	}

	rc.filters.addFlags(rc.cmd)
	rc.cmd.Flags().StringVar(&rc.include, "include", "", includeFlagUsage("request"))
	rc.cmd.Flags().StringVar(&rc.orderBy, "order-by", "", "Sort key (e.g. created_at)")
	rc.cmd.Flags().StringVar(&rc.dir, "dir", "", "Sort direction (asc, desc)")
	rc.cmd.Flags().IntVar(&rc.limit, "limit", 100, "Limit number of results")
	rc.cmd.Flags().StringVar(&rc.next, "next", "", "Pagination cursor for next page")
	rc.cmd.Flags().StringVar(&rc.prev, "prev", "", "Pagination cursor for previous page")
	rc.cmd.Flags().Var(newOutputFormatValue(&rc.output), "output", "Output format (json)")

	return rc
}

func (rc *requestListCmd) runRequestListCmd(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}

	params, err := rc.filters.params()
	if err != nil {
		return err
	}

	client := Config.GetAPIClient()
	if rc.orderBy != "" {
		params["order_by"] = rc.orderBy
	}
	if rc.dir != "" {
		params["dir"] = rc.dir
	}
	limit, err := applyIncludeData(cmd, rc.include, rc.output, rc.limit, params)
	if err != nil {
		return err
	}
	params["limit"] = strconv.Itoa(limit)
	if rc.next != "" {
		params["next"] = rc.next
	}
	if rc.prev != "" {
		params["prev"] = rc.prev
	}

	resp, err := client.ListRequests(context.Background(), params)
	if err != nil {
		return fmt.Errorf("failed to list requests: %w", err)
	}

	if rc.output == "json" {
		jsonBytes, err := marshalListResponseWithPagination(resp.Models, resp.Pagination)
		if err != nil {
			return fmt.Errorf("failed to marshal requests to json: %w", err)
		}
		fmt.Println(string(jsonBytes))
		return nil
	}

	if len(resp.Models) == 0 {
		fmt.Println("No requests found.")
		return nil
	}

	color := ansi.Color(os.Stdout)
	for _, r := range resp.Models {
		fmt.Printf("%s %s (events: %d)\n", color.Green(r.ID), r.SourceID, r.EventsCount)
	}

	// Display pagination info
	printPaginationInfo(cmd, args, resp.Pagination)

	return nil
}
