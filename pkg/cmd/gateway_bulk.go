package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

// bulkFamilySpec describes one of the five bulk operation families and carries
// everything that differs between them. The commands are built from it, so the
// five families cannot drift apart in flags or behaviour.
//
// Naming: the command is `<noun>-<verb>` (event-retry), the order the API's own
// operation names use (createEventBulkRetry, "events bulk retry") and the order
// of `gateway event retry <id>`, the single-record command each one scales up.
type bulkFamilySpec struct {
	use     string
	aliases []string
	family  string

	noun       string // singular: "event", "ignored event", "request"
	nounPlural string
	verb       string // "retry", "cancel", "replay"
	verbPast   string
	// listCommand is the list command whose filters this family takes, or "".
	listCommand string
	// filterExample is a sample filter for help text.
	filterExample string
	newFilters    func() bulkFilters
	// replay families take a target to replay onto.
	replay bool
	// extra is a sentence or two on what the verb does, for the create help.
	extra string
}

var bulkFamilySpecs = []bulkFamilySpec{
	{
		use: "event-retry", aliases: []string{"event-retries"}, family: hookdeck.BulkEventsRetry,
		noun: "event", nounPlural: "events", verb: "retry", verbPast: "retried",
		listCommand: "hookdeck gateway event list", filterExample: "--status FAILED --connection-id web_abc123",
		newFilters: func() bulkFilters { return &eventFilters{} },
		extra:      "Each matching event is retried on its own connection, the same as `hookdeck gateway event retry <event-id>` for one event.",
	},
	{
		use: "event-cancel", aliases: []string{"event-cancels"}, family: hookdeck.BulkEventsCancel,
		noun: "event", nounPlural: "events", verb: "cancel", verbPast: "cancelled",
		listCommand: "hookdeck gateway event list", filterExample: "--status QUEUED --connection-id web_abc123",
		newFilters: func() bulkFilters { return &eventFilters{} },
		extra:      "Cancelled events are not retried, the same as `hookdeck gateway event cancel <event-id>` for one event. The API offers no way to stop a bulk cancel once it has started, so there is no cancel command for this family.",
	},
	{
		use: "ignored-event-retry", aliases: []string{"ignored-event-retries"}, family: hookdeck.BulkIgnoredEventsRetry,
		noun: "ignored event", nounPlural: "ignored events", verb: "retry", verbPast: "retried",
		listCommand: "", filterExample: "--cause TRANSFORMATION_FAILED --connection-id web_abc123",
		newFilters: func() bulkFilters { return &ignoredEventFilters{} },
		extra:      "An ignored event is a request Hookdeck received but did not turn into a delivery, for example because a filter rule dropped it or its transformation failed (see `hookdeck gateway request ignored-events <request-id>`). Retrying one runs it through the connection again. This family takes only --cause, --connection-id and --transformation-id.",
	},
	{
		use: "request-retry", aliases: []string{"request-retries"}, family: hookdeck.BulkRequestsRetry,
		noun: "request", nounPlural: "requests", verb: "retry", verbPast: "retried",
		listCommand: "hookdeck gateway request list", filterExample: "--status rejected --source-id src_abc123",
		newFilters: func() bulkFilters { return &requestFilters{} },
		extra:      "Each matching request is retried on its connections, the same as `hookdeck gateway request retry <request-id>` for one request.",
	},
	{
		use: "request-replay", aliases: []string{"request-replays"}, family: hookdeck.BulkRequestsReplay,
		noun: "request", nounPlural: "requests", verb: "replay", verbPast: "replayed",
		listCommand: "hookdeck gateway request list", filterExample: "--status rejected --source-id src_abc123",
		newFilters: func() bulkFilters { return &requestFilters{} }, replay: true,
		extra: "A replay sends each request back through the whole pipeline as a new request, with the current connection rules, and leaves the original in place; a retry reuses the original. Unlike the single-request command, a bulk replay has no default destination: the API requires a target, so give --target-source-id (all of that source's active connections), --target-connection-ids, or both.",
	},
}

func (s bulkFamilySpec) jobName() string {
	return s.noun + " bulk " + s.verb
}

func (s bulkFamilySpec) cancellable() bool {
	return hookdeck.BulkCancellable(s.family)
}

const bulkIDArgument = `[{"name":"bulk-operation-id","type":"string","description":"Bulk operation ID","required":true}]`

type bulkCmd struct {
	cmd *cobra.Command
}

func newBulkCmd() *bulkCmd {
	bc := &bulkCmd{}
	bc.cmd = &cobra.Command{
		Use:   "bulk",
		Args:  validators.NoArgs,
		Short: "Retry, cancel or replay many events or requests at once",
		Long: `Run one operation over every event or request that matches a set of filters.

There are five families, named for what they act on and what they do:

  event-retry           retry events
  event-cancel          cancel events
  ignored-event-retry   retry ignored events
  request-retry         retry requests
  request-replay        replay requests onto their own or another source

Each family has plan (count what would be touched, changing nothing), create
(plan, confirm, then start), list, get and cancel. The event and request
families take the same filters as 'hookdeck gateway event list' and
'hookdeck gateway request list', under the same flag names, so a list you have
checked becomes a bulk operation by changing the verb.`,
		Example: `  # See what would be touched, then do it
  hookdeck gateway event list --status FAILED --connection-id web_abc123
  hookdeck gateway bulk event-retry plan --status FAILED --connection-id web_abc123
  hookdeck gateway bulk event-retry create --status FAILED --connection-id web_abc123

  # Follow it
  hookdeck gateway bulk event-retry get bulk_abc123`,
	}
	for _, spec := range bulkFamilySpecs {
		bc.cmd.AddCommand(newBulkFamilyCmd(spec))
	}
	return bc
}

func addBulkCmdTo(parent *cobra.Command) {
	parent.AddCommand(newBulkCmd().cmd)
}

func newBulkFamilyCmd(spec bulkFamilySpec) *cobra.Command {
	cmd := &cobra.Command{
		Use:     spec.use,
		Aliases: spec.aliases,
		Args:    validators.NoArgs,
		Short:   "Bulk " + spec.verb + " " + spec.nounPlural,
		Long:    "Bulk " + spec.verb + " " + spec.nounPlural + ": plan, create, list, get" + map[bool]string{true: " and cancel", false: ""}[spec.cancellable()] + " operations.",
	}
	cmd.AddCommand(newBulkPlanCmd(spec))
	cmd.AddCommand(newBulkCreateCmd(spec))
	cmd.AddCommand(newBulkListCmd(spec))
	cmd.AddCommand(newBulkGetCmd(spec))
	if spec.cancellable() {
		cmd.AddCommand(newBulkCancelCmd(spec))
	}
	return cmd
}

// bulkTargetFlags are the flags that say where a replay goes.
type bulkTargetFlags struct {
	sourceID      string
	connectionIDs string
}

func (t *bulkTargetFlags) addFlags(cmd *cobra.Command, noun string) {
	cmd.Flags().StringVar(&t.sourceID, "target-source-id", "", "Replay onto this source. Alone, it goes to all of that source's active connections")
	cmd.Flags().StringVar(&t.connectionIDs, "target-connection-ids", "", "Comma-separated connection IDs to replay to. With --target-source-id they must belong to that source")
}

func (t *bulkTargetFlags) body() *hookdeck.ReplayRequestBody {
	if t.sourceID == "" && t.connectionIDs == "" {
		return nil
	}
	return &hookdeck.ReplayRequestBody{SourceID: t.sourceID, WebhookIDs: splitFilterList(t.connectionIDs)}
}

// ---- plan ----

// resolveBulkQuery builds the query plan and create send, so the two cannot
// disagree about what no filter means.
//
// With filters it is exactly those filters. With none it refuses unless --all
// was passed, because no filter touches every record in the project. With --all
// and none, it sends hookdeck.BulkMatchAllQuery: the API refuses an empty query,
// so "all" has to be a filter that always matches. --all with filters is an
// error, since "all" and "these" contradict each other.
func resolveBulkQuery(spec bulkFamilySpec, filters bulkFilters, all bool) (params map[string]string, query map[string]interface{}, err error) {
	params, err = filters.params()
	if err != nil {
		return nil, nil, err
	}
	query, err = bulkQueryFromParams(params)
	if err != nil {
		return nil, nil, err
	}
	// Decide "no filter" from the built query, not the raw flags: a flag that
	// held only separators is rejected by bulkQueryFromParams, so what is
	// checked here is exactly what would be sent.
	noFilter := len(query) == 0
	if all && !noFilter {
		return nil, nil, fmt.Errorf("--all selects every %s, so it cannot be combined with filters", spec.noun)
	}
	if !all && noFilter {
		return nil, nil, fmt.Errorf("no filters given: a bulk %s with none touches every %s in the project. "+
			"Add filters (see %s) or pass --all to mean it",
			spec.verb, spec.noun, filterHelpTarget(spec))
	}
	if all {
		query = hookdeck.BulkMatchAllQuery(spec.family)
	}
	return params, query, nil
}

func newBulkPlanCmd(spec bulkFamilySpec) *cobra.Command {
	filters := spec.newFilters()
	var output string
	var all bool
	cmd := &cobra.Command{
		Use:   "plan",
		Args:  validators.NoArgs,
		Short: "Count the " + spec.nounPlural + " a bulk " + spec.verb + " would touch",
		Long: "Count the " + spec.nounPlural + " a bulk " + spec.verb + ` would touch, without touching any.

Takes the same filters as create. Run it first: the count is the size of what
create would start.

With no filters it would count every ` + spec.noun + ` in the project, so plan
refuses unless you pass --all, the same as create.` + listParity(spec),
		Example: "  hookdeck gateway bulk " + spec.use + " plan " + spec.filterExample + "\n" +
			"  hookdeck gateway bulk " + spec.use + " plan --all",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := Config.Profile.ValidateAPIKey(); err != nil {
				return err
			}
			_, query, err := resolveBulkQuery(spec, filters, all)
			if err != nil {
				return err
			}
			plan, err := Config.GetAPIClient().PlanBulk(context.Background(), spec.family, query)
			if err != nil {
				return fmt.Errorf("failed to plan %s: %w", spec.jobName(), err)
			}
			if output == "json" {
				return printJSON(plan)
			}
			fmt.Println(describePlan(spec, plan))
			return nil
		},
	}
	filters.addFlags(cmd)
	cmd.Flags().BoolVar(&all, "all", false, "Count every "+spec.noun+" in the project; required when no filter is given")
	cmd.Flags().Var(newOutputFormatValue(&output), "output", "Output format (json)")
	return cmd
}

func listParity(spec bulkFamilySpec) string {
	if spec.listCommand == "" {
		return ""
	}
	return "\n\nThe filters are the same as `" + spec.listCommand + "`."
}

func describePlan(spec bulkFamilySpec, plan *hookdeck.BulkPlan) string {
	if plan.EstimatedCount == nil {
		return "The API gave no estimate of how many " + spec.nounPlural + " match."
	}
	return fmt.Sprintf("A bulk %s would touch %d %s.", spec.verb, *plan.EstimatedCount, pluralise(spec, *plan.EstimatedCount))
}

func pluralise(spec bulkFamilySpec, n int) string {
	if n == 1 {
		return spec.noun
	}
	return spec.nounPlural
}

func printJSON(v interface{}) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal to json: %w", err)
	}
	fmt.Println(string(b))
	return nil
}

// ---- create ----

func newBulkCreateCmd(spec bulkFamilySpec) *cobra.Command {
	filters := spec.newFilters()
	var target bulkTargetFlags
	var force, all bool
	var output string

	cmd := &cobra.Command{
		Use:   "create",
		Args:  validators.NoArgs,
		Short: "Start a bulk " + spec.verb + " of " + spec.nounPlural,
		Long: "Start a bulk " + spec.verb + " of every " + spec.noun + ` matching the filters.

` + spec.extra + `

The command first asks the API how many ` + spec.nounPlural + ` match, shows the count and
asks you to confirm. Use --force to skip the question; it is required when no
terminal is attached. If nothing matches, nothing is started. The prompt goes to
stderr, so --output json stays clean on stdout.

With no filters this would touch every ` + spec.noun + ` in the project, so create
refuses unless you pass --all. --all cannot be combined with filters. It still
plans first, shows the count and asks for confirmation, and starts nothing when
nothing matches.

The operation runs in the background. Follow it with
'hookdeck gateway bulk ` + spec.use + ` get <id>'.` + listParity(spec),
		Example: "  hookdeck gateway bulk " + spec.use + " create " + spec.filterExample + "\n" +
			"  hookdeck gateway bulk " + spec.use + " create " + spec.filterExample + " --force --output json",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := Config.Profile.ValidateAPIKey(); err != nil {
				return err
			}
			params, query, err := resolveBulkQuery(spec, filters, all)
			if err != nil {
				return err
			}
			if spec.replay && target.body() == nil {
				return fmt.Errorf("a bulk replay needs a target: pass --target-source-id, --target-connection-ids, or both")
			}

			ctx := context.Background()
			client := Config.GetAPIClient()

			// The plan is a read. Ask it before anything is written, so the
			// confirmation can say how much is about to happen.
			plan, err := client.PlanBulk(ctx, spec.family, query)
			if err != nil {
				return fmt.Errorf("failed to plan %s: %w", spec.jobName(), err)
			}
			if plan.EstimatedCount != nil && *plan.EstimatedCount == 0 {
				if output == "json" {
					return printJSON(plan)
				}
				fmt.Printf("No %s match, so no bulk %s was started.\n", spec.nounPlural, spec.verb)
				return nil
			}

			body := (*hookdeck.ReplayRequestBody)(nil)
			if spec.replay {
				body = target.body()
				if body != nil {
					t := map[string]interface{}{}
					if body.SourceID != "" {
						t["source_id"] = body.SourceID
					}
					if len(body.WebhookIDs) > 0 {
						ids := make([]interface{}, len(body.WebhookIDs))
						for i, id := range body.WebhookIDs {
							ids[i] = id
						}
						t["webhook_ids"] = ids
					}
					query["target"] = t
				}
			}

			if !force {
				proceed, err := confirmDestructiveActionTo(os.Stderr,
					confirmBulkPrompt(spec, plan, params, body, all),
					"Cancelled. Nothing was started.", "force")
				if err != nil {
					return err
				}
				if !proceed {
					return nil
				}
			}

			job, err := client.CreateBulk(ctx, spec.family, query)
			if err != nil {
				return fmt.Errorf("failed to create %s: %w", spec.jobName(), err)
			}
			if output == "json" {
				return printJSON(job)
			}
			fmt.Printf("Started %s %s", spec.jobName(), job.ID)
			if job.EstimatedCount > 0 {
				fmt.Printf(" (about %d %s)", job.EstimatedCount, spec.nounPlural)
			}
			fmt.Printf(".\nFollow it with: hookdeck gateway bulk %s get %s\n", spec.use, job.ID)
			return nil
		},
	}
	filters.addFlags(cmd)
	if spec.replay {
		target.addFlags(cmd, spec.noun)
	}
	cmd.Flags().BoolVar(&all, "all", false, "Apply to every "+spec.noun+" in the project; required when no filter is given")
	cmd.Flags().BoolVar(&force, "force", false, "Start without asking for confirmation")
	cmd.Flags().Var(newOutputFormatValue(&output), "output", "Output format (json)")
	return cmd
}

func filterHelpTarget(spec bulkFamilySpec) string {
	if spec.listCommand != "" {
		return "'" + spec.listCommand + " --help'"
	}
	return "'hookdeck gateway bulk " + spec.use + " create --help'"
}

func confirmBulkPrompt(spec bulkFamilySpec, plan *hookdeck.BulkPlan, params map[string]string, target *hookdeck.ReplayRequestBody, all bool) string {
	// --all sends a synthetic always-true filter; say "all", not the filter.
	how := "matching " + describeBulkQuery(params)
	if all {
		how = "(all of them)"
	}
	count := "an unknown number of " + spec.nounPlural + " (the API gave no estimate)"
	if plan.EstimatedCount != nil {
		count = fmt.Sprintf("%d %s", *plan.EstimatedCount, pluralise(spec, *plan.EstimatedCount))
	}
	suffix := ""
	if target != nil {
		var parts []string
		if target.SourceID != "" {
			parts = append(parts, "source "+target.SourceID)
		}
		if len(target.WebhookIDs) > 0 {
			parts = append(parts, "connections "+strings.Join(target.WebhookIDs, ","))
		}
		suffix = ", onto " + strings.Join(parts, " / ")
	}
	return fmt.Sprintf("%s %s %s%s. Continue?", capitalise(spec.verb), count, how, suffix)
}

func capitalise(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// ---- list ----

type bulkListFlags struct {
	id, inProgress                  string
	createdAfter, createdBefore     string
	completedAfter, completedBefore string
	cancelledAfter, cancelledBefore string
	dir, next, prev, output         string
	limit                           int
}

func newBulkListCmd(spec bulkFamilySpec) *cobra.Command {
	var f bulkListFlags
	cmd := &cobra.Command{
		Use:   "list",
		Args:  validators.NoArgs,
		Short: "List " + spec.noun + " bulk " + pluralVerb(spec),
		Long:  "List " + spec.noun + " bulk " + pluralVerb(spec) + ", newest first by default.",
		Example: "  hookdeck gateway bulk " + spec.use + " list\n" +
			"  hookdeck gateway bulk " + spec.use + " list --in-progress true --output json",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := Config.Profile.ValidateAPIKey(); err != nil {
				return err
			}
			params := filterParams{}
			params.set("id", f.id)
			params.set("in_progress", f.inProgress)
			params.set("created_at[gte]", f.createdAfter)
			params.set("created_at[lte]", f.createdBefore)
			params.set("completed_at[gte]", f.completedAfter)
			params.set("completed_at[lte]", f.completedBefore)
			params.set("cancelled_at[gte]", f.cancelledAfter)
			params.set("cancelled_at[lte]", f.cancelledBefore)
			params.set("dir", f.dir)
			params.set("next", f.next)
			params.set("prev", f.prev)
			params["limit"] = strconv.Itoa(f.limit)
			if f.inProgress != "" {
				if _, err := strconv.ParseBool(f.inProgress); err != nil {
					return fmt.Errorf("--in-progress must be true or false, got %q", f.inProgress)
				}
			}

			resp, err := Config.GetAPIClient().ListBulk(context.Background(), spec.family, params)
			if err != nil {
				return fmt.Errorf("failed to list %s operations: %w", spec.jobName(), err)
			}
			if f.output == "json" {
				b, err := marshalListResponseWithPagination(resp.Models, resp.Pagination)
				if err != nil {
					return fmt.Errorf("failed to marshal bulk operations to json: %w", err)
				}
				fmt.Println(string(b))
				return nil
			}
			if len(resp.Models) == 0 {
				fmt.Printf("No %s operations found.\n", spec.jobName())
				return nil
			}
			for _, j := range resp.Models {
				fmt.Println(bulkJobLine(j))
			}
			printPaginationInfo(cmd, args, resp.Pagination)
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.id, "id", "", "Filter by bulk operation ID(s) (comma-separated)")
	fl.StringVar(&f.inProgress, "in-progress", "", "Filter by whether the operation is still running (true/false)")
	fl.StringVar(&f.createdAfter, "created-after", "", "Filter operations created after (ISO date-time)")
	fl.StringVar(&f.createdBefore, "created-before", "", "Filter operations created before (ISO date-time)")
	fl.StringVar(&f.completedAfter, "completed-after", "", "Filter operations completed after (ISO date-time)")
	fl.StringVar(&f.completedBefore, "completed-before", "", "Filter operations completed before (ISO date-time)")
	fl.StringVar(&f.cancelledAfter, "cancelled-after", "", "Filter operations cancelled after (ISO date-time)")
	fl.StringVar(&f.cancelledBefore, "cancelled-before", "", "Filter operations cancelled before (ISO date-time)")
	fl.StringVar(&f.dir, "dir", "", "Sort direction (asc, desc)")
	fl.IntVar(&f.limit, "limit", 100, "Limit number of results")
	fl.StringVar(&f.next, "next", "", "Pagination cursor for next page")
	fl.StringVar(&f.prev, "prev", "", "Pagination cursor for previous page")
	fl.Var(newOutputFormatValue(&f.output), "output", "Output format (json)")
	return cmd
}

func pluralVerb(spec bulkFamilySpec) string {
	switch spec.verb {
	case "retry":
		return "retries"
	default:
		return spec.verb + "s"
	}
}

func bulkJobLine(j hookdeck.BulkJob) string {
	line := fmt.Sprintf("%s  %s", j.ID, j.Status())
	if j.EstimatedCount > 0 || j.CompletedCount > 0 {
		line += fmt.Sprintf("  %d/%d done", j.CompletedCount, j.EstimatedCount)
	}
	if j.FailedCount > 0 {
		line += fmt.Sprintf("  %d failed", j.FailedCount)
	}
	if j.CreatedAt != "" {
		line += "  created " + j.CreatedAt
	}
	return line
}

// ---- get / cancel ----

func newBulkGetCmd(spec bulkFamilySpec) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:         "get <bulk-operation-id>",
		Args:        validators.ExactArgs(1),
		Annotations: map[string]string{"cli.arguments": bulkIDArgument},
		Short:       "Get " + article(spec.noun) + " bulk " + spec.verb,
		Long:        "Show where " + article(spec.jobName()) + "" + " stands: how many were done, how many failed, and whether it finished or was cancelled.",
		Example:     "  hookdeck gateway bulk " + spec.use + " get bulk_abc123",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := Config.Profile.ValidateAPIKey(); err != nil {
				return err
			}
			job, err := Config.GetAPIClient().GetBulk(context.Background(), spec.family, args[0])
			if err != nil {
				return fmt.Errorf("failed to get %s: %w", spec.jobName(), err)
			}
			return printBulkJob(job, output)
		},
	}
	cmd.Flags().Var(newOutputFormatValue(&output), "output", "Output format (json)")
	return cmd
}

func newBulkCancelCmd(spec bulkFamilySpec) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:         "cancel <bulk-operation-id>",
		Args:        validators.ExactArgs(1),
		Annotations: map[string]string{"cli.arguments": bulkIDArgument},
		Short:       "Cancel " + article(spec.noun) + " bulk " + spec.verb,
		Long: "Stop a pending or running " + spec.jobName() + `. Work already done is not undone.

Cancelling does not ask for confirmation: it only stops further work.`,
		Example: "  hookdeck gateway bulk " + spec.use + " cancel bulk_abc123",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := Config.Profile.ValidateAPIKey(); err != nil {
				return err
			}
			job, err := Config.GetAPIClient().CancelBulk(context.Background(), spec.family, args[0])
			if err != nil {
				return fmt.Errorf("failed to cancel %s: %w", spec.jobName(), err)
			}
			return printBulkJob(job, output)
		},
	}
	cmd.Flags().Var(newOutputFormatValue(&output), "output", "Output format (json)")
	return cmd
}

func printBulkJob(job *hookdeck.BulkJob, output string) error {
	if output == "json" {
		return printJSON(job)
	}
	fmt.Printf("%s\n", job.ID)
	fmt.Printf("  Status:     %s\n", job.Status())
	if job.EstimatedCount > 0 || job.CompletedCount > 0 {
		fmt.Printf("  Done:       %d of about %d\n", job.CompletedCount, job.EstimatedCount)
	}
	if job.FailedCount > 0 {
		fmt.Printf("  Failed:     %d\n", job.FailedCount)
	}
	if job.CreatedAt != "" {
		fmt.Printf("  Created:    %s\n", job.CreatedAt)
	}
	if job.CompletedAt != nil {
		fmt.Printf("  Completed:  %s\n", *job.CompletedAt)
	}
	if job.CancelledAt != nil {
		fmt.Printf("  Cancelled:  %s\n", *job.CancelledAt)
	}
	return nil
}

// article puts "a" or "an" in front of a noun phrase.
func article(phrase string) string {
	if phrase != "" && strings.ContainsRune("aeiou", rune(phrase[0])) {
		return "an " + phrase
	}
	return "a " + phrase
}
