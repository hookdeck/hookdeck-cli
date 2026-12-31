package cmd

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

// printMetricsResponse prints data as JSON or a human-readable table.
//
// Dimension keys are translated back to the caller's vocabulary first: the API
// answers with webhook_id, and a user who asked for connection_id should not
// have to know the internal name to read their own result (#442). Every metrics
// command prints through here, so this is the one place it has to happen.
func printMetricsResponse(data hookdeck.MetricsResponse, output string) error {
	data = hookdeck.RestoreDimensionNames(data)
	if output == "json" {
		bytes, err := json.MarshalIndent(data, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal metrics: %w", err)
		}
		fmt.Println(string(bytes))
		return nil
	}
	if len(data) == 0 {
		fmt.Println("No data points.")
		return nil
	}
	for i, pt := range data {
		tb := "<none>"
		if pt.TimeBucket != nil {
			tb = *pt.TimeBucket
		}
		fmt.Printf("time_bucket: %s\n", tb)
		if len(pt.Dimensions) > 0 {
			for k, v := range pt.Dimensions {
				fmt.Printf("  %s: %v\n", k, v)
			}
		}
		if len(pt.Metrics) > 0 {
			for k, v := range pt.Metrics {
				fmt.Printf("  %s: %v\n", k, v)
			}
		}
		if i < len(data)-1 {
			fmt.Println("---")
		}
	}
	return nil
}

const granularityHelp = `Time bucket size. Format: <number><unit> (e.g. 1h, 5m, 1d).
Units: s (seconds), m (minutes), h (hours), d (days), w (weeks), M (months).`

// granularityPattern is the format granularityHelp describes, with a count of at least one.
var granularityPattern = regexp.MustCompile(`^0*[1-9]\d*[smhdwM]$`)

// validateMetricsTimeArgs catches a bad bucket size or a reversed range before
// the request is sent. The API answers a reversed range as if it were forwards.
func validateMetricsTimeArgs(f *metricsCommonFlags) error {
	if f.granularity != "" && !granularityPattern.MatchString(f.granularity) {
		return fmt.Errorf("invalid --granularity %q: use a number followed by s, m, h, d, w or M, for example 1h", f.granularity)
	}
	start, startErr := time.Parse(time.RFC3339, f.start)
	end, endErr := time.Parse(time.RFC3339, f.end)
	if startErr == nil && endErr == nil && start.After(end) {
		return fmt.Errorf("--start must not be after --end (got %s and %s)", f.start, f.end)
	}
	return nil
}

// metricsCommonFlags holds the common flags for all metrics subcommands.
// Used by addMetricsCommonFlags and to build hookdeck.MetricsQueryParams.
type metricsCommonFlags struct {
	start         string
	end           string
	granularity   string
	measures      string
	dimensions    string
	sourceID      string
	destinationID string
	deliveryGroup string
	connectionID  string
	status        string
	issueID       string
	output        string
}

// addMetricsCommonFlags adds the time-range flags every metrics subcommand
// takes, plus only those filter flags the endpoint honours.
func addMetricsCommonFlags(cmd *cobra.Command, f *metricsCommonFlags, filters hookdeck.MetricsFilters, dimensions, statusValues string) {
	cmd.Flags().StringVar(&f.start, "start", "", "Start of time range (ISO 8601 date-time, required)")
	cmd.Flags().StringVar(&f.end, "end", "", "End of time range (ISO 8601 date-time, required)")
	cmd.Flags().StringVar(&f.granularity, "granularity", "", granularityHelp)
	cmd.Flags().StringVar(&f.measures, "measures", "", "Comma-separated list of measures to return")
	cmd.Flags().StringVar(&f.dimensions, "dimensions", "", "Comma-separated dimensions to group by (one of: "+dimensions+")")
	if filters.SourceID {
		cmd.Flags().StringVar(&f.sourceID, "source-id", "", "Filter by source ID")
	}
	if filters.DestinationID {
		cmd.Flags().StringVar(&f.destinationID, "destination-id", "", "Filter by destination ID")
	}
	if filters.DeliveryGroup {
		cmd.Flags().StringVar(&f.deliveryGroup, "delivery-group", "", "Filter by delivery group")
	}
	if filters.ConnectionID {
		cmd.Flags().StringVar(&f.connectionID, "connection-id", "", "Filter by connection ID")
	}
	if filters.Status {
		cmd.Flags().StringVar(&f.status, "status", "", "Filter by status (one of: "+statusValues+")")
	}
	if filters.IssueID {
		cmd.Flags().StringVar(&f.issueID, "issue-id", "", "Filter by issue ID (required for per-issue metrics, e.g. when using --dimensions issue_id)")
	}
	cmd.Flags().Var(newOutputFormatValue(&f.output), "output", "Output format (json)")
	_ = cmd.MarkFlagRequired("start")
	_ = cmd.MarkFlagRequired("end")
	// Every metrics endpoint rejects a request without measures, so catch it
	// here rather than letting it become an API 422. MCP already enforces this.
	_ = cmd.MarkFlagRequired("measures")
	cmd.PreRunE = func(*cobra.Command, []string) error { return validateMetricsTimeArgs(f) }
}

// rejectUnsupportedFilters names the flags the way the user typed them.
func rejectUnsupportedFilters(params hookdeck.MetricsQueryParams, allowed hookdeck.MetricsFilters, route string) error {
	return hookdeck.RejectUnsupportedFilters(params, allowed, route, hookdeck.CLIFilterNames)
}

// rejectUnsupportedDimensions is the dimension counterpart, reading the same
// shared matrix as the MCP layer so the two cannot drift.
func rejectUnsupportedDimensions(params hookdeck.MetricsQueryParams, allowed []string, route string) error {
	return hookdeck.RejectUnsupportedDimensions(params, allowed, route, hookdeck.CLIFilterNames, "--dimensions")
}

// metricsParamsFromFlags builds hookdeck.MetricsQueryParams from common flags.
// Measures and dimensions are split from comma-separated strings.
func metricsParamsFromFlags(f *metricsCommonFlags) hookdeck.MetricsQueryParams {
	var measures, dimensions []string
	if f.measures != "" {
		for _, s := range strings.Split(f.measures, ",") {
			if t := strings.TrimSpace(s); t != "" {
				measures = append(measures, t)
			}
		}
	}
	if f.dimensions != "" {
		for _, s := range strings.Split(f.dimensions, ",") {
			if t := strings.TrimSpace(s); t != "" {
				// The API spells this webhook_id; the CLI accepts the
				// user-facing connection_id (and the flag-style spelling) and
				// translates. printMetricsResponse translates the response keys
				// back, so the answer uses the name that was asked for (#442).
				if t == "connection-id" {
					t = hookdeck.ConnectionDimension
				}
				dimensions = append(dimensions, t)
			}
		}
		dimensions = hookdeck.MapDimensionsToAPI(dimensions)
	}
	return hookdeck.MetricsQueryParams{
		Start:         f.start,
		End:           f.end,
		Granularity:   f.granularity,
		Measures:      measures,
		Dimensions:    dimensions,
		SourceID:      f.sourceID,
		DestinationID: f.destinationID,
		DeliveryGroup: f.deliveryGroup,
		ConnectionID:  f.connectionID,
		Status:        f.status,
		IssueID:       f.issueID,
	}
}

type metricsCmd struct {
	cmd *cobra.Command
}

func newMetricsCmd() *metricsCmd {
	mc := &metricsCmd{}

	mc.cmd = &cobra.Command{
		Use:   "metrics",
		Args:  validators.NoArgs,
		Short: "Query Event Gateway metrics",
		Long: `Query metrics for events, requests, attempts, and transformations.
Requires --start and --end (ISO 8601 date-time). Use subcommands to choose the metric type.

For event metrics you can query volume, queue depth, pending over time, or per-issue;
use --measures, --dimensions, and --issue-id on the events subcommand.`,
	}

	mc.cmd.AddCommand(newMetricsEventsCmd().cmd)
	mc.cmd.AddCommand(newMetricsRequestsCmd().cmd)
	mc.cmd.AddCommand(newMetricsAttemptsCmd().cmd)
	mc.cmd.AddCommand(newMetricsTransformationsCmd().cmd)

	return mc
}

func addMetricsCmdTo(parent *cobra.Command) {
	parent.AddCommand(newMetricsCmd().cmd)
}
