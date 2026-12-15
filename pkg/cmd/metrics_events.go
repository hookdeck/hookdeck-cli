package cmd

import (
	"context"
	"errors"
	"fmt"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/spf13/cobra"
)

var metricsEventsDimensions = hookdeck.EventMetricsDimensions

type metricsEventsCmd struct {
	cmd   *cobra.Command
	flags metricsCommonFlags
}

func newMetricsEventsCmd() *metricsEventsCmd {
	c := &metricsEventsCmd{}
	c.cmd = &cobra.Command{
		Use:   "events",
		Args:  cobra.NoArgs,
		Short: "Query event metrics",
		Long: `Query event metrics: volume and success/failure counts, error rate, queue depth,
pending over time, or per-issue. Use --measures and --dimensions to choose what to query.
Requires --start and --end.

When querying per-issue (e.g. --dimensions issue_id), --issue-id is required.

Each query is answered by a single endpoint, so a request cannot span two of
them: queue_depth, max_depth, max_age and pending each select their own, and
none of them can be combined with per-issue (--dimensions issue_id, --issue-id).

Measures: ` + hookdeck.EventMetricsMeasures + `.
Dimensions: ` + metricsEventsDimensions + `.`,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			_, err := eventMetricsRoute(metricsParamsFromFlags(&c.flags))
			return err
		},
		RunE: c.runE,
	}
	addMetricsCommonFlags(c.cmd, &c.flags, hookdeck.EventMetricsFilters, hookdeck.EventMetricsDimensions, hookdeck.EventStatusValues)
	return c
}

// hasDimension checks whether any of the requested dimensions match the given name.
func hasDimension(params hookdeck.MetricsQueryParams, name string) bool {
	for _, d := range params.Dimensions {
		if d == name {
			return true
		}
	}
	return false
}

// Validate the complete query before Gateway login. Use the same routing
// decision when dispatching so a rejected filter can never be silently dropped.
func eventMetricsRoute(params hookdeck.MetricsQueryParams) (string, error) {
	if err := hookdeck.RejectCrossRouteEventQuery(params, "--measures", "--dimensions", hookdeck.CLIFilterNames); err != nil {
		return "", err
	}
	route := hookdeck.RouteForMeasures(params.Measures)
	var filters hookdeck.MetricsFilters
	var dimensions []string
	switch route {
	case hookdeck.EventRouteQueueDepth:
		filters, dimensions = hookdeck.QueueDepthRouteFilters, hookdeck.QueueDepthRouteDimensions
	case hookdeck.EventRoutePending:
		filters, dimensions = hookdeck.PendingTimeseriesRouteFilters, hookdeck.PendingTimeseriesRouteDimensions
	default:
		if hasDimension(params, "issue_id") || params.IssueID != "" {
			if params.IssueID == "" {
				return "", errors.New("per-issue metrics require --issue-id (required when using --dimensions issue_id)")
			}
			route = hookdeck.EventRouteByIssue
			filters, dimensions = hookdeck.EventsByIssueRouteFilters, hookdeck.EventsByIssueRouteDimensions
		} else {
			route = hookdeck.EventRouteDefault
			filters, dimensions = hookdeck.DefaultEventRouteFilters, hookdeck.DefaultEventRouteDimensions
		}
	}
	if err := rejectUnsupportedFilters(params, filters, route); err != nil {
		return "", err
	}
	return route, rejectUnsupportedDimensions(params, dimensions, route)
}

func queryEventMetricsConsolidated(ctx context.Context, client *hookdeck.Client, params hookdeck.MetricsQueryParams) (hookdeck.MetricsResponse, error) {
	route, err := eventMetricsRoute(params)
	if err != nil {
		return nil, err
	}
	switch route {
	case hookdeck.EventRouteQueueDepth:
		// queue_depth is the CLI spelling. The endpoint takes max_depth and max_age.
		params.Measures = hookdeck.TranslateQueueDepthMeasures(params.Measures)
		return client.QueryQueueDepth(ctx, params)
	case hookdeck.EventRoutePending:
		// Pending selects the route, whose measure is always count.
		params.Measures = []string{"count"}
		return client.QueryEventsPendingTimeseries(ctx, params)
	case hookdeck.EventRouteByIssue:
		return client.QueryEventsByIssue(ctx, params)
	default:
		return client.QueryEventMetrics(ctx, params)
	}
}

func (c *metricsEventsCmd) runE(cmd *cobra.Command, args []string) error {
	if err := Config.Profile.ValidateAPIKey(); err != nil {
		return err
	}
	params := metricsParamsFromFlags(&c.flags)
	data, err := queryEventMetricsConsolidated(context.Background(), Config.GetAPIClient(), params)
	if err != nil {
		return fmt.Errorf("query event metrics: %w", err)
	}
	return printMetricsResponse(data, c.flags.output)
}
