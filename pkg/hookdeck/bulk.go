package hookdeck

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Bulk operations: retry, cancel and replay applied to everything matching a
// filter, rather than to one record.
//
// Five families, all the same shape — POST {query} to start one, GET /plan to
// estimate what it would touch first, GET to list, GET /{id} to follow, and
// (with one exception) POST /{id}/cancel to stop it.
//
// The families do NOT accept the same filters, which is the trap here. An
// events family takes 23; ignored-events takes 3. A filter the family does not
// declare is ignored by the API, so the operation runs across everything the
// remaining filters match — an unfiltered bulk retry that reads as a filtered
// one, with real deliveries behind it. BulkFilters is the matrix that prevents
// that, and it is checked before anything is sent.

// Bulk operation families, spelled as the route spells them.
const (
	BulkEventsRetry        = "events_retry"
	BulkEventsCancel       = "events_cancel"
	BulkIgnoredEventsRetry = "ignored_events_retry"
	BulkRequestsRetry      = "requests_retry"
	BulkRequestsReplay     = "requests_replay"
)

// bulkRoutes maps a family onto its path segment.
var bulkRoutes = map[string]string{
	BulkEventsRetry:        "events/retry",
	BulkEventsCancel:       "events/cancel",
	BulkIgnoredEventsRetry: "ignored-events/retry",
	BulkRequestsRetry:      "requests/retry",
	BulkRequestsReplay:     "requests/replay",
}

// BulkFilters is the query filter each family declares, taken from the
// 2026-09-01 OpenAPI document. Pinned by TestBulkFiltersMatchTheSpec.
var BulkFilters = map[string][]string{
	BulkEventsRetry: eventBulkFilters,
	// The same collection, so the same filters.
	BulkEventsCancel: eventBulkFilters,
	// Far narrower than its siblings, and the reason this matrix exists.
	BulkIgnoredEventsRetry: {"cause", "webhook_id", "transformation_id"},
	BulkRequestsRetry:      requestBulkFilters,
	// The request filters plus target, which selects where to replay.
	BulkRequestsReplay: append(append([]string{}, requestBulkFilters...), "target"),
}

var eventBulkFilters = []string{
	"id", "status", "webhook_id", "destination_id", "delivery_group", "source_id",
	"attempts", "response_status", "successful_at", "created_at", "error_code",
	"cli_id", "last_attempt_at", "next_attempt_at", "search_term", "headers",
	"body", "parsed_query", "path", "cli_user_id", "issue_id", "event_data_id",
	"bulk_retry_id",
}

var requestBulkFilters = []string{
	"id", "status", "rejection_cause", "source_id", "verified", "search_term",
	"headers", "body", "parsed_query", "path", "ignored_count", "events_count",
	"cli_events_count", "created_at", "ingested_at", "bulk_retry_id",
}

// BulkMatchAllQuery is a query that matches every record of a family, for the
// caller that means "all" (--all).
//
// The API refuses an empty query ("Empty query object is not allowed"), on plan
// and on create, so "everything" has to be said as a filter. It is a date range
// reaching back past any record, on a date field every record of the family
// carries: created_at for events and requests. The ignored-events family
// declares no date field (cause, webhook_id and transformation_id only, and
// nothing else is accepted), so it names every cause in the spec's
// IgnoredEventCause enum instead; every ignored event has exactly one of them.
// Both were checked against a live project: the plan counted the same as the
// records there, not fewer.
func BulkMatchAllQuery(family string) map[string]interface{} {
	if family == BulkIgnoredEventsRetry {
		causes := make([]interface{}, len(IgnoredEventCauses))
		for i, c := range IgnoredEventCauses {
			causes[i] = c
		}
		return map[string]interface{}{"cause": causes}
	}
	return map[string]interface{}{"created_at": map[string]interface{}{"gte": "1970-01-01T00:00:00Z"}}
}

// IgnoredEventCauses is the spec's IgnoredEventCause enum.
//
// `bulk ignored-event-retry --all` sends this whole list as its match-all
// query, because the ignored-events bulk query has no date field to filter on.
// The query's cause field is a free string, not the enum, so the API will not
// reject a stale list: if Hookdeck adds a cause, --all silently skips events
// with it. Update this list whenever IgnoredEventCause changes in the OpenAPI.
var IgnoredEventCauses = []string{"DISABLED", "FILTERED", "TRANSFORMATION_FAILED", "CLI_DISCONNECTED"}

// BulkFamilies returns the family names, sorted, for an enum or an error.
func BulkFamilies() []string {
	out := make([]string, 0, len(bulkRoutes))
	for k := range bulkRoutes {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// BulkCancellable reports whether a family's jobs can be stopped once started.
//
// events_cancel cannot: it is the one family the API gives no /{id}/cancel.
// Saying so is more useful than a 404.
func BulkCancellable(family string) bool {
	return family != BulkEventsCancel && bulkRoutes[family] != ""
}

// CanonicalBulkQuery rewrites the caller's spelling of a filter into the API's.
//
// The connection dimension is webhook_id on the wire and connection_id
// everywhere a person or an agent types it — the same mapping the CLI commands
// and the metrics tools already apply on the way in. Bulk was the one surface
// that leaked the wire name, so an agent had to type connection_id for every
// other tool and webhook_id only here.
//
// webhook_id still works: it is what the API calls the field, and refusing it
// would be a second inconsistency rather than a fix.
func CanonicalBulkQuery(query map[string]interface{}) map[string]interface{} {
	if query == nil {
		return nil
	}
	out := make(map[string]interface{}, len(query))
	for k, v := range query {
		if k == "connection_id" {
			k = "webhook_id"
		}
		out[k] = v
	}
	return out
}

// RejectUnsupportedBulkFilters reports the filters this family does not declare.
func RejectUnsupportedBulkFilters(family string, query map[string]interface{}) error {
	allowed, ok := BulkFilters[family]
	if !ok {
		return fmt.Errorf("unknown bulk operation %q; expected one of: %s",
			family, strings.Join(BulkFamilies(), ", "))
	}
	set := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		set[a] = true
	}

	var bad []string
	for k := range query {
		if !set[k] {
			bad = append(bad, k)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	// Both halves render in the caller's spelling, not the API's. The rejected
	// names go through CanonicalBulkQuery on the way in, so reporting them raw
	// told someone who typed connection_id that "webhook_id is not a filter" —
	// a token they never used, and on the request operations neither name is
	// valid, so there was nothing to connect it to.
	for i, b := range bad {
		bad[i] = DimensionName(b)
	}
	sort.Strings(bad)
	sorted := append([]string{}, allowed...)
	sort.Strings(sorted)
	// Rendered in the caller's spelling, not the API's: the allowed list holds
	// webhook_id, and naming it raw would advertise a filter the caller is told
	// to spell connection_id everywhere else.
	return fmt.Errorf(
		"%s is not a filter of the %s operation; it accepts: %s. "+
			"The API would ignore it and run across everything the remaining filters match",
		strings.Join(bad, ", "), family, DimensionList(sorted))
}

// BulkJob is a bulk operation, running or finished.
type BulkJob struct {
	ID             string      `json:"id"`
	TeamID         string      `json:"team_id,omitempty"`
	Type           string      `json:"type,omitempty"`
	Query          interface{} `json:"query,omitempty"`
	CreatedAt      string      `json:"created_at,omitempty"`
	UpdatedAt      string      `json:"updated_at,omitempty"`
	CancelledAt    *string     `json:"cancelled_at"`
	CompletedAt    *string     `json:"completed_at"`
	EstimatedBatch int         `json:"estimated_batch,omitempty"`
	EstimatedCount int         `json:"estimated_count,omitempty"`
	ProcessedBatch int         `json:"processed_batch,omitempty"`
	CompletedCount int         `json:"completed_count,omitempty"`
	FailedCount    int         `json:"failed_count,omitempty"`
	InProgress     bool        `json:"in_progress"`
	Progress       float64     `json:"progress,omitempty"`
}

// Status is where the job stands, read from its timestamps and in_progress flag.
// The API has no status field; cancelled_at and completed_at are what say so.
func (j BulkJob) Status() string {
	switch {
	case j.CancelledAt != nil:
		return "cancelled"
	case j.CompletedAt != nil:
		return "completed"
	case j.InProgress:
		return "in progress"
	default:
		return "pending"
	}
}

// BulkPlan is what a bulk operation would touch, without touching it.
//
// Both counts are nullable in the OpenAPI document, so they are pointers: a nil
// EstimatedCount means the API gave no estimate, which is not the same as an
// estimate of zero, and a caller deciding whether to skip the operation has to
// be able to tell them apart.
type BulkPlan struct {
	EstimatedBatch *int     `json:"estimated_batch"`
	EstimatedCount *int     `json:"estimated_count"`
	Progress       *float64 `json:"progress,omitempty"`
}

func bulkPath(family string, extra ...string) (string, error) {
	route, ok := bulkRoutes[family]
	if !ok {
		return "", fmt.Errorf("unknown bulk operation %q; expected one of: %s",
			family, strings.Join(BulkFamilies(), ", "))
	}
	segments := append([]string{"bulk"}, strings.Split(route, "/")...)
	segments = append(segments, extra...)
	return apiPath(segments...)
}

// encodeBulkQuery renders the query object the way the API reads it: bracket
// notation, query[status]=FAILED, the same convention the metrics routes use
// for filters[...] and date_range[...].
//
// It is NOT a JSON string. Sending one is accepted by any hand-written mock and
// rejected by the API with "query must be of type object" — which is how this
// was found, by an acceptance test rather than a unit test.
func encodeBulkQuery(query map[string]interface{}) string {
	values := url.Values{}
	for key, raw := range query {
		switch v := raw.(type) {
		case nil:
			continue
		case string:
			values.Set("query["+key+"]", v)
		case bool:
			values.Set("query["+key+"]", strconv.FormatBool(v))
		case float64:
			values.Set("query["+key+"]", strconv.FormatFloat(v, 'f', -1, 64))
		case []interface{}:
			for _, item := range v {
				values.Add("query["+key+"][]", fmt.Sprintf("%v", item))
			}
		case map[string]interface{}:
			// Nested objects — target[source_id], and the range filters'
			// operator forms such as created_at[gte].
			for inner, iv := range v {
				values.Set("query["+key+"]["+inner+"]", fmt.Sprintf("%v", iv))
			}
		default:
			values.Set("query["+key+"]", fmt.Sprintf("%v", v))
		}
	}
	return values.Encode()
}

// PlanBulk estimates what a bulk operation would match, running nothing.
func (c *Client) PlanBulk(ctx context.Context, family string, query map[string]interface{}) (*BulkPlan, error) {
	if err := RejectUnsupportedBulkFilters(family, query); err != nil {
		return nil, err
	}
	path, err := bulkPath(family, "plan")
	if err != nil {
		return nil, err
	}
	resp, err := c.Get(ctx, path, encodeBulkQuery(query), nil)
	if err != nil {
		return nil, err
	}
	var plan BulkPlan
	if _, err := postprocessJsonResponse(resp, &plan); err != nil {
		return nil, fmt.Errorf("failed to parse bulk plan response: %w", err)
	}
	return &plan, nil
}

// CreateBulk starts a bulk operation.
func (c *Client) CreateBulk(ctx context.Context, family string, query map[string]interface{}) (*BulkJob, error) {
	if err := RejectUnsupportedBulkFilters(family, query); err != nil {
		return nil, err
	}
	path, err := bulkPath(family)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(map[string]interface{}{"query": query})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal bulk request: %w", err)
	}
	resp, err := c.Post(ctx, path, data, nil)
	if err != nil {
		return nil, err
	}
	var job BulkJob
	if _, err := postprocessJsonResponse(resp, &job); err != nil {
		return nil, fmt.Errorf("failed to parse bulk response: %w", err)
	}
	return &job, nil
}

// BulkJobListResponse is a page of a family's jobs.
type BulkJobListResponse struct {
	Models     []BulkJob          `json:"models"`
	Pagination PaginationResponse `json:"pagination"`
}

// ListBulk returns a page of a family's jobs.
//
// It used to return only the models, which dropped the pagination cursor and
// left a caller with no way to reach the second page.
func (c *Client) ListBulk(ctx context.Context, family string, params map[string]string) (*BulkJobListResponse, error) {
	path, err := bulkPath(family)
	if err != nil {
		return nil, err
	}
	// listQuery, not a plain Set: --id takes a comma-separated list, and a
	// comma-joined value sent as one parameter matches nothing (#411).
	resp, err := c.Get(ctx, path, listQuery(params).Encode(), nil)
	if err != nil {
		return nil, err
	}
	var listed BulkJobListResponse
	if _, err := postprocessJsonResponse(resp, &listed); err != nil {
		return nil, fmt.Errorf("failed to parse bulk list response: %w", err)
	}
	return &listed, nil
}

// GetBulk returns one job.
func (c *Client) GetBulk(ctx context.Context, family, id string) (*BulkJob, error) {
	path, err := bulkPath(family, id)
	if err != nil {
		return nil, err
	}
	resp, err := c.Get(ctx, path, "", nil)
	if err != nil {
		return nil, err
	}
	var job BulkJob
	if _, err := postprocessJsonResponse(resp, &job); err != nil {
		return nil, fmt.Errorf("failed to parse bulk response: %w", err)
	}
	return &job, nil
}

// CancelBulk stops a pending or in-progress job.
func (c *Client) CancelBulk(ctx context.Context, family, id string) (*BulkJob, error) {
	if !BulkCancellable(family) {
		return nil, fmt.Errorf(
			"a %s operation cannot be cancelled once started: the API offers no cancel route for it",
			family)
	}
	path, err := bulkPath(family, id, "cancel")
	if err != nil {
		return nil, err
	}
	resp, err := c.Post(ctx, path, nil, nil)
	if err != nil {
		return nil, err
	}
	var job BulkJob
	if _, err := postprocessJsonResponse(resp, &job); err != nil {
		return nil, fmt.Errorf("failed to parse bulk response: %w", err)
	}
	return &job, nil
}
