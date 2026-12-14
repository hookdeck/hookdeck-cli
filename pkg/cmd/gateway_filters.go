package cmd

import (
	"github.com/spf13/cobra"
)

// The filters of `gateway event list` and `gateway request list`, defined once.
//
// `gateway bulk` takes the same filters, under the same flag names, and sends
// them through the same parsing: a list you have checked becomes a bulk
// operation by changing the verb. Two copies of the flag table would drift the
// first time a filter was added to one, and a filter that exists on the list
// command but not on its bulk twin would run the bulk operation wider than the
// list that was checked — silently, because the API ignores what it does not
// declare. So both commands register these flags and read them back through
// params(), and gateway_bulk_filters_test.go proves the two sides send the same
// query.

// eventFilters holds the event filter flags.
type eventFilters struct {
	id                string
	connectionID      string
	sourceID          string
	destinationID     string
	status            string
	attempts          string
	responseStatus    string
	errorCode         string
	cliID             string
	issueID           string
	deliveryGroup     string
	createdAfter      string
	createdBefore     string
	successfulAfter   string
	successfulBefore  string
	lastAttemptAfter  string
	lastAttemptBefore string
	nextAttemptAfter  string
	nextAttemptBefore string
	headers           string
	body              string
	path              string
	parsedQuery       string
	searchTerm        string
}

// addFlags registers the event filter flags on cmd.
func (f *eventFilters) addFlags(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.id, "id", "", "Filter by event ID(s) (comma-separated)")
	fl.StringVar(&f.connectionID, "connection-id", "", "Filter by connection ID")
	fl.StringVar(&f.sourceID, "source-id", "", "Filter by source ID")
	fl.StringVar(&f.destinationID, "destination-id", "", "Filter by destination ID")
	fl.StringVar(&f.status, "status", "", eventStatusFlag.usage())
	fl.StringVar(&f.attempts, "attempts", "", "Filter by number of attempts. A whole number")
	fl.StringVar(&f.responseStatus, "response-status", "", "Filter by HTTP response status (e.g. 200, 500)")
	fl.StringVar(&f.errorCode, "error-code", "", "Filter by error code")
	fl.StringVar(&f.cliID, "cli-id", "", "Filter by CLI ID")
	fl.StringVar(&f.issueID, "issue-id", "", "Filter by issue ID")
	fl.StringVar(&f.deliveryGroup, "delivery-group", "", "Filter by delivery group (comma-separated)")
	fl.StringVar(&f.createdAfter, "created-after", "", "Filter events created after (ISO date-time)")
	fl.StringVar(&f.createdBefore, "created-before", "", "Filter events created before (ISO date-time)")
	fl.StringVar(&f.successfulAfter, "successful-at-after", "", "Filter by successful_at after (ISO date-time)")
	fl.StringVar(&f.successfulBefore, "successful-at-before", "", "Filter by successful_at before (ISO date-time)")
	fl.StringVar(&f.lastAttemptAfter, "last-attempt-at-after", "", "Filter by last_attempt_at after (ISO date-time)")
	fl.StringVar(&f.lastAttemptBefore, "last-attempt-at-before", "", "Filter by last_attempt_at before (ISO date-time)")
	fl.StringVar(&f.nextAttemptAfter, "next-attempt-at-after", "", "Filter by next_attempt_at after (ISO date-time)")
	fl.StringVar(&f.nextAttemptBefore, "next-attempt-at-before", "", "Filter by next_attempt_at before (ISO date-time)")
	fl.StringVar(&f.headers, "headers", "", "Filter by headers (JSON string)")
	fl.StringVar(&f.body, "body", "", "Filter by body (JSON string)")
	fl.StringVar(&f.path, "path", "", "Filter by path")
	fl.StringVar(&f.parsedQuery, "parsed-query", "", "Filter by parsed query (JSON string)")
	fl.StringVar(&f.searchTerm, "search-term", "", "Match a whole value in body, headers, parsed query or path. Not a substring (min 3 characters)")
}

// params returns the filters that were set, keyed the way GET /events spells
// them. Range filters use operator keys (created_at[gte]); unset flags are
// absent, because an empty value is not the same as no filter.
func (f *eventFilters) params() (map[string]string, error) {
	// The API is strict about the case of the event enum, so accept either and
	// send its own spelling - the same canonicalisation MCP applies.
	status, err := eventStatusFlag.canonical(f.status)
	if err != nil {
		return nil, err
	}
	p := filterParams{}
	p.set("id", f.id)
	p.set("webhook_id", f.connectionID)
	p.set("source_id", f.sourceID)
	p.set("destination_id", f.destinationID)
	p.set("delivery_group", f.deliveryGroup)
	p.set("status", status)
	p.set("attempts", f.attempts)
	p.set("response_status", f.responseStatus)
	p.set("error_code", f.errorCode)
	p.set("cli_id", f.cliID)
	p.set("issue_id", f.issueID)
	p.set("created_at[gte]", f.createdAfter)
	p.set("created_at[lte]", f.createdBefore)
	p.set("successful_at[gte]", f.successfulAfter)
	p.set("successful_at[lte]", f.successfulBefore)
	p.set("last_attempt_at[gte]", f.lastAttemptAfter)
	p.set("last_attempt_at[lte]", f.lastAttemptBefore)
	p.set("next_attempt_at[gte]", f.nextAttemptAfter)
	p.set("next_attempt_at[lte]", f.nextAttemptBefore)
	p.set("headers", f.headers)
	p.set("body", f.body)
	p.set("path", f.path)
	p.set("parsed_query", f.parsedQuery)
	p.set("search_term", f.searchTerm)
	return p, nil
}

// requestFilters holds the request filter flags.
type requestFilters struct {
	id             string
	sourceID       string
	status         string
	verified       string
	rejectionCause string
	createdAfter   string
	createdBefore  string
	ingestedAfter  string
	ingestedBefore string
	headers        string
	body           string
	path           string
	parsedQuery    string
	searchTerm     string
	eventsCount    string
	ignoredCount   string
	cliEventsCount string
}

// addFlags registers the request filter flags on cmd.
func (f *requestFilters) addFlags(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.id, "id", "", "Filter by request ID(s) (comma-separated)")
	fl.StringVar(&f.sourceID, "source-id", "", "Filter by source ID")
	fl.StringVar(&f.status, "status", "", requestStatusFlag.usage())
	fl.StringVar(&f.verified, "verified", "", "Filter by verified (true/false)")
	fl.StringVar(&f.rejectionCause, "rejection-cause", "", "Filter by rejection cause")
	fl.StringVar(&f.createdAfter, "created-after", "", "Filter requests created after (ISO date-time)")
	fl.StringVar(&f.createdBefore, "created-before", "", "Filter requests created before (ISO date-time)")
	fl.StringVar(&f.ingestedAfter, "ingested-at-after", "", "Filter by ingested_at after (ISO date-time)")
	fl.StringVar(&f.ingestedBefore, "ingested-at-before", "", "Filter by ingested_at before (ISO date-time)")
	fl.StringVar(&f.headers, "headers", "", "Filter by headers (JSON string)")
	fl.StringVar(&f.body, "body", "", "Filter by body (JSON string)")
	fl.StringVar(&f.path, "path", "", "Filter by path")
	fl.StringVar(&f.parsedQuery, "parsed-query", "", "Filter by parsed query (JSON string)")
	fl.StringVar(&f.searchTerm, "search-term", "", "Match a whole value in body, headers, parsed query or path. Not a substring (min 3 characters)")
	fl.StringVar(&f.eventsCount, "events-count", "", "Filter by number of events produced. A whole number, e.g. 0 for requests that produced none")
	fl.StringVar(&f.ignoredCount, "ignored-count", "", "Filter by number of ignored events. A whole number")
	fl.StringVar(&f.cliEventsCount, "cli-events-count", "", "Filter by number of CLI events. A whole number")
}

// params returns the filters that were set, keyed the way GET /requests spells
// them. See eventFilters.params.
func (f *requestFilters) params() (map[string]string, error) {
	// The request log's enum is lower case and the event log's is upper case,
	// and the API refuses either in the other's case. Canonicalise so both
	// spellings work here, as they already do through MCP.
	status, err := requestStatusFlag.canonical(f.status)
	if err != nil {
		return nil, err
	}
	p := filterParams{}
	p.set("id", f.id)
	p.set("source_id", f.sourceID)
	p.set("status", status)
	p.set("verified", f.verified)
	p.set("rejection_cause", f.rejectionCause)
	p.set("created_at[gte]", f.createdAfter)
	p.set("created_at[lte]", f.createdBefore)
	p.set("ingested_at[gte]", f.ingestedAfter)
	p.set("ingested_at[lte]", f.ingestedBefore)
	p.set("headers", f.headers)
	p.set("body", f.body)
	p.set("path", f.path)
	p.set("parsed_query", f.parsedQuery)
	p.set("search_term", f.searchTerm)
	p.set("events_count", f.eventsCount)
	p.set("ignored_count", f.ignoredCount)
	p.set("cli_events_count", f.cliEventsCount)
	return p, nil
}

// filterParams is a set of filters keyed by their API names. set skips empty
// values.
type filterParams map[string]string

func (p filterParams) set(key, value string) {
	if value != "" {
		p[key] = value
	}
}
