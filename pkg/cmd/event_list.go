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

type eventListCmd struct {
	cmd *cobra.Command

	filters eventFilters

	include string
	orderBy string
	dir     string
	limit   int
	next    string
	prev    string
	output  string
}

func newEventListCmd() *eventListCmd {
	ec := &eventListCmd{}

	ec.cmd = &cobra.Command{
		Use:   "list",
		Args:  validators.NoArgs,
		Short: ShortList(ResourceEvent),
		Long: `List events (processed webhook deliveries). Filter by connection ID, source, destination, or status.

Use --search-term to find a complete value across the body, headers, parsed query or path
at once, when you know the value but not which field carries it.

Use --include=data with --output=json to get each event's payload in the results, instead of
fetching events one at a time. Without --limit, the limit is then 10 instead of 100.

Examples:
  hookdeck gateway event list
  hookdeck gateway event list --connection-id web_abc123
  hookdeck gateway event list --status FAILED --limit 20
  hookdeck gateway event list --search-term cus_1234
  hookdeck gateway event list --status QUEUED --next-attempt-at-before 2026-01-01T00:00:00Z
  hookdeck gateway event list --status FAILED --include data --output json`,
		RunE: ec.runEventListCmd,
	}

	ec.filters.addFlags(ec.cmd)
	ec.cmd.Flags().StringVar(&ec.include, "include", "", includeFlagUsage("event"))
	ec.cmd.Flags().StringVar(&ec.orderBy, "order-by", "", "Sort key (e.g. created_at)")
	ec.cmd.Flags().StringVar(&ec.dir, "dir", "", "Sort direction (asc, desc)")
	ec.cmd.Flags().IntVar(&ec.limit, "limit", 100, "Limit number of results")
	ec.cmd.Flags().StringVar(&ec.next, "next", "", "Pagination cursor for next page")
	ec.cmd.Flags().StringVar(&ec.prev, "prev", "", "Pagination cursor for previous page")
	ec.cmd.Flags().Var(newOutputFormatValue(&ec.output), "output", "Output format (json)")

	return ec
}

func (ec *eventListCmd) runEventListCmd(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}

	params, err := ec.filters.params()
	if err != nil {
		return err
	}

	client := Config.GetAPIClient()
	if ec.orderBy != "" {
		params["order_by"] = ec.orderBy
	}
	if ec.dir != "" {
		params["dir"] = ec.dir
	}
	limit, err := applyIncludeData(cmd, ec.include, ec.output, ec.limit, params)
	if err != nil {
		return err
	}
	params["limit"] = strconv.Itoa(limit)
	if ec.next != "" {
		params["next"] = ec.next
	}
	if ec.prev != "" {
		params["prev"] = ec.prev
	}

	resp, err := client.ListEvents(context.Background(), params)
	if err != nil {
		return fmt.Errorf("failed to list events: %w", err)
	}

	if ec.output == "json" {
		jsonBytes, err := marshalListResponseWithPagination(resp.Models, resp.Pagination)
		if err != nil {
			return fmt.Errorf("failed to marshal events to json: %w", err)
		}
		fmt.Println(string(jsonBytes))
		return nil
	}

	if len(resp.Models) == 0 {
		fmt.Println("No events found.")
		return nil
	}

	color := ansi.Color(os.Stdout)
	for _, e := range resp.Models {
		fmt.Printf("%s  Status: %s  Connection: %s\n", color.Green(e.ID), e.Status, e.WebhookID)
	}

	// Display pagination info
	printPaginationInfo(cmd, args, resp.Pagination)

	return nil
}
