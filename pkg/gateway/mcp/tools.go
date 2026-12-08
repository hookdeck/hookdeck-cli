package mcp

import (
	"io"
	"strconv"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/mcpcore"
)

// Tool names. The Event Gateway server namespaces its product tools with
// "gateway_" so it can be configured alongside the Outpost server without
// colliding, and so a tool name says which product it acts on.
//
// The platform tools (hookdeck_login, hookdeck_projects_*) deliberately do not
// take this prefix — see mcpcore.DefaultPlatformPrefix.
const (
	toolPrefix      = "gateway"
	helpToolName    = toolPrefix + "_help"
	helpTopicPrefix = toolPrefix + "_"
	// The sibling-pointer constants name the READ tools, because that is what
	// prose pointing at a sibling almost always means: "use gateway_event to
	// read one by id". Write references are spelled with the _write constants
	// below, so a reader is never sent to a tool that is not registered in the
	// mode they are in.
	eventsToolName   = toolPrefix + "_events_" + mcpcore.GroupRead
	eventToolName    = toolPrefix + "_event_" + mcpcore.GroupRead
	requestsToolName = toolPrefix + "_requests_" + mcpcore.GroupRead
	requestToolName  = toolPrefix + "_request_" + mcpcore.GroupRead

	eventWriteToolName   = toolPrefix + "_event_" + mcpcore.GroupWrite
	requestWriteToolName = toolPrefix + "_request_" + mcpcore.GroupWrite
	loginToolDesc        = "Authenticate the Hookdeck CLI or sign in again. Without arguments, returns a URL for browser login when not yet authenticated, or confirms if already signed in. Set reauth: true to clear the current session and start a new browser login (use when hookdeck_projects_read list fails and the stored key may be a single-project or dashboard API key)."
	projectsToolDesc     = "Always call this first when the user references a specific project by name. List available projects to find the matching project ID, then use the `use` action to switch to it before calling any other tools. All queries (events, issues, connections, metrics, requests) are scoped to the active project — if the wrong project is active, all results will be wrong. Also use this when unsure which project is currently active. If list or use fails (especially 401/403), the error may suggest hookdeck_login with reauth: true. JSON successes use a standard data/meta envelope; see gateway_help (overview or any tool topic)."
)

// ServerOptions configure the Event Gateway MCP server.
type ServerOptions struct {
	// Client is the Hookdeck API client shared by every tool handler. Handlers
	// mutate it in place (the projects and login tools set ProjectID).
	Client *hookdeck.Client

	// Config is the CLI configuration, used by the login tool.
	Config *config.Config

	// WriteEnabled turns on the actions that create, change or delete data.
	WriteEnabled bool

	// Stderr receives the deprecation notice at start. Defaults to os.Stderr.
	Stderr io.Writer
}

// NewServer creates an MCP server exposing the Event Gateway tools.
//
// The supplied client is shared across all tool handlers; changing its
// ProjectID (e.g. via the projects tool's use action) affects subsequent calls
// within the same session.
//
// hookdeck_login is always registered: it signs in when unauthenticated, or
// with reauth: true clears stored credentials and starts a fresh browser login.
func NewServer(opts ServerOptions) *mcpcore.Server {
	return mcpcore.NewServer(mcpcore.Options{
		Name:              "hookdeck-gateway",
		ToolPrefix:        toolPrefix,
		Client:            opts.Client,
		Config:            opts.Config,
		WriteEnabled:      opts.WriteEnabled,
		DeprecationNotice: mcpcore.GatewayDeprecationNotice,
		Stderr:            opts.Stderr,
		// A Gateway server can only act on Gateway projects; without this
		// filter `projects use` accepts an Outpost project and every later
		// call 404s.
		ProjectFilter: config.ProjectTypeEventGateway,
		ToolDefs:      toolDefs,
	})
}

// resourceSpecs lists every product tool the Event Gateway server exposes.
// Registration order is the order tools are advertised in.
//
// Events and requests are split into a plural collection tool and a singular
// single-record tool. Their actions share no parameters beyond an id: list
// carries ~20 filters that no by-id action can use, so a single tool would
// show every one of them to a caller that only has an id. The pairs are
// registered next to each other so the naming distinction is visible where an
// agent reads the tool list.
func resourceSpecs() []mcpcore.ToolSpec {
	return []mcpcore.ToolSpec{
		connectionsSpec,
		sourcesSpec,
		destinationsSpec,
		transformationsSpec,
		requestsSpec,
		requestSpec,
		eventsSpec,
		eventSpec,
		attemptsSpec,
		issuesSpec,
		metricsSpec,
		bulkSpec,
	}
}

// toolDefs builds the tool definitions for the current write mode. Each spec
// renders its own schema, so read-only sessions never advertise a write action.
func toolDefs(srv *mcpcore.Server) []mcpcore.ToolDef {
	// Platform tools: the organization and its projects. Both servers expose
	// them under the hookdeck_ prefix — it is the same operation whichever
	// product you are in.
	var defs []mcpcore.ToolDef
	for _, spec := range srv.PlatformSpecs(projectsToolDesc) {
		defs = append(defs, spec.Define(srv)...)
	}

	for _, spec := range resourceSpecs() {
		// Each group renders its own tool, read first and the gated one last,
		// so the pairing is visible where an agent reads the tool list.
		defs = append(defs, spec.Define(srv)...)
	}

	defs = append(defs,
		mcpcore.ToolDef{
			Tool: &mcpsdk.Tool{
				Name:        srv.HelpToolName(),
				Description: "Get an overview of all available Event Gateway tools or detailed help for a specific tool. Use this when unsure which tool to use for a task, or to find out which actions this session is allowed to perform. The overview reports the current mode (read-only or write) and documents the common JSON response shape (data + meta). Note: all tools operate on the active project — use `hookdeck_projects_read` to list projects and `hookdeck_projects_use` to switch before querying.",
				InputSchema: mcpcore.Schema(map[string]mcpcore.Prop{
					"topic": {Type: "string", Desc: "Tool name for detailed help (e.g. gateway_events_read). Omit for overview."},
				}),
				Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: true},
			},
			Handler: handleHelp(srv),
		},
		srv.LoginToolDef(loginToolDesc),
	)

	return defs
}

const (
	descDateAfter  = "ISO 8601 datetime lower bound (list). Maps to API field[gte]; do not pass bracket keys in MCP args. Combinable with the matching *_before param."
	descDateBefore = "ISO 8601 datetime upper bound (list). Maps to API field[lte]; do not pass bracket keys in MCP args."
	descJSONFilter = "Hookdeck JSON filter (object or string). Same syntax as hookdeck listen --filter-body."
	descPathFilter = "Partial URL path match (string)."

	// One filter that searches body, headers, parsed_query and path together,
	// for when the caller knows the value but not which field carries it.
	//
	// The API schema calls this a partial match. It is not: verified against the
	// live API, the term has to equal a complete field value. "foo.bar.baz"
	// matches a field holding exactly that; "bar" matches nothing. It is not
	// word-tokenised either — a field holding "quixotic wombat flugelhorn"
	// matches only the whole phrase, not "wombat". Describing it as partial
	// sends callers looking for substrings that can never match.
	descSearchTerm = "Match a complete value across the body, headers, parsed_query and path at once (minimum 3 characters). " +
		"The term must equal a whole field value, not a substring or a single word within one: a field holding " +
		"\"pat@example.test\" matches that exact string but not \"example\". " +
		"Use when you know the value but not which field holds it; use body/headers/parsed_query for a structured match."

	// The API schema is nullable and says null matches events with no delivery
	// group. A query string cannot carry a JSON null, and the string "null" is
	// read as a group name — verified against the live API, it returns nothing
	// in a project whose events all have no delivery group. Saying so here stops
	// an agent burning calls on a query that cannot work.
	descDeliveryGroup = "Filter by delivery group; comma-separate several. " +
		"The API documents null as matching events without a delivery group, but that null cannot be expressed " +
		"in a query string — passing \"null\" filters for a group of that name, so there is no way to search for ungrouped events."

	// A whole number only.
	//
	// The API does accept operator objects here — events_count[gte]=1 filters
	// and was verified against it — but the value goes on the wire as a bare
	// scalar, so there is no way to express one from here. Saying "or operator
	// syntax", as this used to, sent callers to a 422: ">0" and {"gt":0} are
	// both rejected as "must be one of [number, object, array]".
	descCountFilter = "A whole number, e.g. 0 to find records that produced none. Comparisons such as \">0\" are not supported here."
)

// descIncludeData describes include on the events and requests list tools.
//
// The API documents include on GET /events, GET /requests and
// GET /requests/{id}/events. It can return a lot of data, so the description
// warns about size where the agent chooses the argument. Without it, an agent
// that needs payloads has to fetch each event by ID, one call per event, and
// a fast agent can hit the rate limit doing so.
func descIncludeData(resource, singularTool string) string {
	return "Set to \"data\" to return each " + resource + "'s payload (headers, body, path, parsed_query) as a data object on every result, " +
		"instead of fetching each one with " + singularTool + ". " +
		"Responses grow with every payload and webhook bodies can be large: keep limit small and page with next. " +
		"When include is set and limit is not, limit defaults to " + strconv.Itoa(includeDataDefaultLimit) + " rather than the API's default page size, " +
		"so a page of " + strconv.Itoa(includeDataDefaultLimit) + " does not mean there are no more: check pagination.next. " +
		"For a bigger page, pass limit explicitly. " +
		"Omit include when IDs and metadata are enough."
}

// includeDataDefaultLimit is the page size sent when a list asks for payloads
// without saying how many.
//
// The warning in descIncludeData is advice; this is the backstop. Left to the
// API's default page size, {"action":"list","include":"data"} returns a full
// page of payloads, which can fill an agent's context in one call. An explicit
// limit is honoured as given: an agent that asks for more has chosen to.
const includeDataDefaultLimit = 10

// listLimit returns the limit to send for a list action, applying
// includeDataDefaultLimit when payloads are requested and no limit was given.
// A limit of 0 or less is treated as not given, as SetInt already does.
func listLimit(in mcpcore.Input) int {
	limit := in.Int("limit", 0)
	if limit <= 0 && in.String("include") != "" {
		return includeDataDefaultLimit
	}
	return limit
}

// measures, dimensions and status decide whether a metrics call succeeds, and
// each of the four actions has its own vocabulary. One flat schema cannot carry
// four enums, so the per-action lists go in the description - built from the
// same constants the CLI's --help reads, because a hand-written "Common:
// count, successful_count, failed_count, error_count" was the contract clients
// planned against and three quarters of it 422s on most actions.
var (
	descMetricsMeasures = "Metrics to retrieve (required). Valid values differ per action — " +
		"events: " + hookdeck.EventMetricsMeasures + "; " +
		"requests: " + hookdeck.RequestMetricsMeasures + "; " +
		"attempts: " + hookdeck.AttemptMetricsMeasures + "; " +
		"transformations: " + hookdeck.TransformationMetricsMeasures + ". " +
		"Only count is valid on all four."

	descMetricsDimensions = "Grouping dimensions. Valid values differ per action — " +
		"events: " + hookdeck.EventMetricsDimensions + "; " +
		"requests: " + hookdeck.RequestMetricsDimensions + "; " +
		"attempts: " + hookdeck.AttemptMetricsDimensions + "; " +
		"transformations: " + hookdeck.TransformationMetricsDimensions + ". " +
		"On events the accepted set narrows with the route the measures select " +
		"(queue_depth: " + hookdeck.DimensionList(hookdeck.QueueDepthRouteDimensions) + "; " +
		"pending: " + hookdeck.DimensionList(hookdeck.PendingTimeseriesRouteDimensions) + "; " +
		"issue_id: " + hookdeck.DimensionList(hookdeck.EventsByIssueRouteDimensions) + "). " +
		"Grouping by delivery_group also requires destination_id."

	descMetricsStatus = "Filter by status. Values differ per action — " +
		"events: " + hookdeck.EventStatusValues + "; " +
		"requests: " + hookdeck.RequestStatusValues + "; " +
		"attempts: " + hookdeck.AttemptStatusValues + ". " +
		"Not supported on transformations."
)
