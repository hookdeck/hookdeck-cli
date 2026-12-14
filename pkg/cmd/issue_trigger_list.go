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

type issueTriggerListCmd struct {
	cmd *cobra.Command

	name      string
	issueType string
	disabled  bool
	orderBy   string
	dir       string
	limit     int
	next      string
	prev      string
	output    string
}

func newIssueTriggerListCmd() *issueTriggerListCmd {
	ic := &issueTriggerListCmd{}

	ic.cmd = &cobra.Command{
		Use:   "list",
		Args:  validators.NoArgs,
		Short: ShortList(ResourceIssueTrigger),
		Long: `List issue triggers, enabled and disabled alike, or filter by name, type or disabled state.

Examples:
  hookdeck gateway issue-trigger list
  hookdeck gateway issue-trigger list --type delivery
  hookdeck gateway issue-trigger list --disabled
  hookdeck gateway issue-trigger list --limit 10 --output json`,
		RunE: ic.runIssueTriggerListCmd,
	}

	ic.cmd.Flags().StringVar(&ic.name, "name", "", "Filter by issue trigger name")
	ic.cmd.Flags().StringVar(&ic.issueType, "type", "", "Filter by type (delivery, transformation, backpressure, request)")
	ic.cmd.Flags().BoolVar(&ic.disabled, "disabled", false, "Show only disabled issue triggers (default: all, enabled and disabled)")
	ic.cmd.Flags().StringVar(&ic.orderBy, "order-by", "", "Sort key (created_at, type)")
	ic.cmd.Flags().StringVar(&ic.dir, "dir", "", "Sort direction (asc, desc)")
	ic.cmd.Flags().IntVar(&ic.limit, "limit", 100, "Limit number of results")
	ic.cmd.Flags().StringVar(&ic.next, "next", "", "Pagination cursor for next page")
	ic.cmd.Flags().StringVar(&ic.prev, "prev", "", "Pagination cursor for previous page")
	ic.cmd.Flags().Var(newOutputFormatValue(&ic.output), "output", "Output format (json)")

	return ic
}

// buildParams maps the flags to the list query. disabled_at[any]=true is the
// API's "has a disabled_at value" filter; sending [any]=false does not select
// the enabled triggers (it returns the disabled ones too), so there is no
// --enabled flag and the filter is only ever sent as true.
func (ic *issueTriggerListCmd) buildParams() (map[string]string, error) {
	params := map[string]string{"limit": strconv.Itoa(ic.limit)}
	if ic.name != "" {
		params["name"] = ic.name
	}
	if ic.issueType != "" {
		t, err := parseIssueTriggerType(ic.issueType)
		if err != nil {
			return nil, err
		}
		params["type"] = string(t)
	}
	if ic.disabled {
		params["disabled_at[any]"] = "true"
	}
	if ic.orderBy != "" {
		params["order_by"] = ic.orderBy
	}
	if ic.dir != "" {
		params["dir"] = ic.dir
	}
	if ic.next != "" {
		params["next"] = ic.next
	}
	if ic.prev != "" {
		params["prev"] = ic.prev
	}
	return params, nil
}

func (ic *issueTriggerListCmd) runIssueTriggerListCmd(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	params, err := ic.buildParams()
	if err != nil {
		return err
	}

	resp, err := Config.GetAPIClient().ListIssueTriggers(context.Background(), params)
	if err != nil {
		return fmt.Errorf("failed to list issue triggers: %w", err)
	}

	if ic.output == "json" {
		b, err := marshalListResponseWithPagination(resp.Models, resp.Pagination)
		if err != nil {
			return fmt.Errorf("failed to marshal issue triggers to json: %w", err)
		}
		fmt.Println(string(b))
		return nil
	}

	if len(resp.Models) == 0 {
		fmt.Println("No issue triggers found.")
		return nil
	}

	color := ansi.Color(os.Stdout)
	for i := range resp.Models {
		t := &resp.Models[i]
		status := issueTriggerStatus(t)
		if status == "disabled" {
			status = color.Red(status).String()
		}
		fmt.Printf("%s %s  %s  %s\n", color.Green(issueTriggerLabel(t)), t.ID, t.Type, status)
	}

	printPaginationInfo(cmd, args, resp.Pagination)
	return nil
}
