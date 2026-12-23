//go:build request

package acceptance

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestList(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	stdout := cli.RunExpectSuccess("gateway", "request", "list", "--limit", "5")
	assert.NotEmpty(t, stdout)
}

func TestRequestListAndGet(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })

	// Get connection to find source ID, then poll for requests (ingestion may lag)
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requests := pollForRequestsBySourceID(t, cli, conn.Source.ID)
	requestID := requests[0].ID

	stdout := cli.RunExpectSuccess("gateway", "request", "get", requestID)
	assert.Contains(t, stdout, requestID)
}

func TestRequestEvents(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	connID, eventID := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })

	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requests := pollForRequestsBySourceID(t, cli, conn.Source.ID)
	requestID := requests[0].ID

	stdout := cli.RunExpectSuccess("gateway", "request", "events", requestID)
	assert.Contains(t, stdout, eventID)
}

func TestRequestRetry(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })

	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requests := pollForRequestsBySourceID(t, cli, conn.Source.ID)
	requestID := requests[0].ID

	// Retry is only allowed for rejected requests or those with ignored events. Our request
	// was accepted and produced an event, so the API refuses it, and the CLI should point
	// at replay, the operation that does accept it.
	stdout, stderr, err := cli.Run("gateway", "request", "retry", requestID)
	require.Error(t, err, "retrying an accepted request with no ignored events should be refused")
	assert.Contains(t, stdout+stderr, "not eligible for retry")
	assert.Contains(t, stdout+stderr, "hookdeck gateway request replay "+requestID)
}

func TestRequestRetryWithConnectionIds(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requests := pollForRequestsBySourceID(t, cli, conn.Source.ID)
	requestID := requests[0].ID
	// --connection-ids is passed to API; request may not be eligible for retry, so accept success or "not eligible"
	stdout, stderr, err := cli.Run("gateway", "request", "retry", requestID, "--connection-ids", connID)
	if err != nil {
		assert.Contains(t, stdout+stderr, "not eligible for retry", "retry with connection-ids failed for unexpected reason: %v", err)
		return
	}
	assert.Contains(t, stdout, "retried")
}

// TestRequestReplay replays a request that retry refuses (it was accepted and
// produced an event), and checks the replay made a new request and a new event
// on the connection, leaving the original request's events unchanged.
func TestRequestReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	connID, eventID := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })

	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requestID := pollForRequestsBySourceID(t, cli, conn.Source.ID)[0].ID

	var result struct {
		Requests []Request `json:"requests"`
		Events   []struct {
			ID        string `json:"id"`
			RequestID string `json:"request_id"`
		} `json:"events"`
	}
	require.NoError(t, cli.RunJSON(&result, "gateway", "request", "replay", requestID, "--connection-ids", connID))

	require.Len(t, result.Requests, 1, "a replay onto one source creates one new request")
	assert.NotEqual(t, requestID, result.Requests[0].ID, "replay creates a new request")
	require.Len(t, result.Events, 1, "one event for the one target connection")
	assert.NotEqual(t, eventID, result.Events[0].ID, "replay creates a new event")
	assert.Equal(t, result.Requests[0].ID, result.Events[0].RequestID, "the new event belongs to the new request")

	stdout := cli.RunExpectSuccess("gateway", "request", "events", requestID)
	assert.Contains(t, stdout, eventID, "the original request keeps its event")
	assert.NotContains(t, stdout, result.Events[0].ID, "the replayed event is not on the original request")
}

// TestRequestReplayHumanOutput checks the default output names the new request
// and the event count, since that is what a user reads to know it worked.
func TestRequestReplayHumanOutput(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })

	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requestID := pollForRequestsBySourceID(t, cli, conn.Source.ID)[0].ID

	stdout := cli.RunExpectSuccess("gateway", "request", "replay", requestID)
	assert.Contains(t, stdout, "Request "+requestID+" replayed as req_")
	assert.Contains(t, stdout, "1 event(s) created")
	assert.Contains(t, stdout, "connection "+connID)
}

func TestRequestIgnoredEvents(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })

	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requests := pollForRequestsBySourceID(t, cli, conn.Source.ID)
	requestID := requests[0].ID

	// May return empty list; we only check the command succeeds
	cli.RunExpectSuccess("gateway", "request", "ignored-events", requestID)
}

func TestRequestRawBody(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requests := pollForRequestsBySourceID(t, cli, conn.Source.ID)
	stdout := cli.RunExpectSuccess("gateway", "request", "raw-body", requests[0].ID)
	assert.Contains(t, stdout, "test")
}

func TestRequestListWithId(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requests := pollForRequestsBySourceID(t, cli, conn.Source.ID)
	cli.RunExpectSuccess("gateway", "request", "list", "--id", requests[0].ID)
}

func TestRequestListWithStatus(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--status", "accepted", "--limit", "5")
}

func TestRequestListWithVerified(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--verified", "true", "--limit", "5")
}

func TestRequestListWithRejectionCause(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--rejection-cause", "VERIFICATION_FAILED", "--limit", "5")
}

func TestRequestListWithCreatedAfter(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--created-after", "2020-01-01T00:00:00Z", "--limit", "5")
}

func TestRequestListWithCreatedBefore(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--created-before", "2030-01-01T00:00:00Z", "--limit", "5")
}

func TestRequestListWithIngestedAtAfter(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--ingested-at-after", "2020-01-01T00:00:00Z", "--limit", "5")
}

func TestRequestListWithIngestedAtBefore(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--ingested-at-before", "2030-01-01T00:00:00Z", "--limit", "5")
}

func TestRequestListWithHeaders(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--headers", "{}", "--limit", "5")
}

func TestRequestListWithBody(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--body", "{}", "--limit", "5")
}

func TestRequestListWithPath(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--path", "/", "--limit", "5")
}

func TestRequestListWithParsedQuery(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--parsed-query", "{}", "--limit", "5")
}

func TestRequestListWithOrderBy(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--order-by", "created_at", "--limit", "5")
}

func TestRequestListWithDir(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--dir", "desc", "--limit", "5")
}

func TestRequestListWithNext(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	_, _, err := cli.Run("gateway", "request", "list", "--limit", "1", "--next", "dummy")
	if err != nil {
		assert.Contains(t, err.Error(), "exit status")
	}
}

func TestRequestListWithPrev(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	_, _, err := cli.Run("gateway", "request", "list", "--limit", "1", "--prev", "dummy")
	if err != nil {
		assert.Contains(t, err.Error(), "exit status")
	}
}

func TestRequestEventsWithNext(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requests := pollForRequestsBySourceID(t, cli, conn.Source.ID)
	// --next is passed to API; invalid cursor may return 400, so just verify command runs and params are accepted
	_, _, err := cli.Run("gateway", "request", "events", requests[0].ID, "--limit", "1", "--next", "dummy")
	if err != nil {
		// API may reject invalid cursor; ensure we're not crashing
		assert.Contains(t, err.Error(), "exit status")
	}
}

func TestRequestEventsWithPrev(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requests := pollForRequestsBySourceID(t, cli, conn.Source.ID)
	_, _, err := cli.Run("gateway", "request", "events", requests[0].ID, "--limit", "1", "--prev", "dummy")
	if err != nil {
		assert.Contains(t, err.Error(), "exit status")
	}
}

func TestRequestIgnoredEventsWithNext(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requests := pollForRequestsBySourceID(t, cli, conn.Source.ID)
	_, _, err := cli.Run("gateway", "request", "ignored-events", requests[0].ID, "--limit", "1", "--next", "dummy")
	if err != nil {
		assert.Contains(t, err.Error(), "exit status")
	}
}

func TestRequestIgnoredEventsWithPrev(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	requests := pollForRequestsBySourceID(t, cli, conn.Source.ID)
	_, _, err := cli.Run("gateway", "request", "ignored-events", requests[0].ID, "--limit", "1", "--prev", "dummy")
	if err != nil {
		assert.Contains(t, err.Error(), "exit status")
	}
}

func TestRequestListPaginationWorkflow(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })

	// Get connection to find source ID
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	require.NotEmpty(t, conn.Source.ID, "connection source ID")

	// Trigger multiple requests to ensure we have enough for pagination
	triggerEvent(t, cli, connID)
	triggerEvent(t, cli, connID)
	triggerEvent(t, cli, connID)
	time.Sleep(2 * time.Second) // Wait for requests to be processed

	// Test 1: JSON output includes pagination metadata
	type RequestListResponse struct {
		Models     []Request              `json:"models"`
		Pagination map[string]interface{} `json:"pagination"`
	}
	var firstPageResp RequestListResponse
	require.NoError(t, cli.RunJSON(&firstPageResp, "gateway", "request", "list", "--source-id", conn.Source.ID, "--limit", "2"))
	assert.NotEmpty(t, firstPageResp.Models, "First page should have requests")
	assert.NotNil(t, firstPageResp.Pagination, "JSON response should include pagination metadata")
	assert.Contains(t, firstPageResp.Pagination, "limit")
	assert.Equal(t, float64(2), firstPageResp.Pagination["limit"])

	// Test 2: Text output includes pagination info when next cursor exists
	if len(firstPageResp.Models) == 2 && firstPageResp.Pagination["next"] != nil {
		stdout := cli.RunExpectSuccess("gateway", "request", "list", "--source-id", conn.Source.ID, "--limit", "2")
		assert.Contains(t, stdout, "Pagination:")
		assert.Contains(t, stdout, "Next:")
		assert.Contains(t, stdout, "To get the next page:")
		assert.Contains(t, stdout, "--next")

		// Test 3: Use next cursor to get second page
		nextCursor := firstPageResp.Pagination["next"].(string)
		var secondPageResp RequestListResponse
		require.NoError(t, cli.RunJSON(&secondPageResp, "gateway", "request", "list", "--source-id", conn.Source.ID, "--limit", "2", "--next", nextCursor))
		assert.NotEmpty(t, secondPageResp.Models, "Second page should have requests")

		// Verify pages contain different requests
		firstPageIDs := make(map[string]bool)
		for _, r := range firstPageResp.Models {
			firstPageIDs[r.ID] = true
		}
		for _, r := range secondPageResp.Models {
			assert.False(t, firstPageIDs[r.ID], "Second page should not contain requests from first page")
		}
	}
}

// The filters added in the v3 pass over the requests query. See
// TestEventListNewFiltersReachTheAPI for why the query string is asserted
// rather than only the exit status.
func TestRequestListNewFiltersReachTheAPI(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	proxy := StartRecordingProxy(t, defaultAPIUpstream)
	defer proxy.Close()

	_, _, err := cli.Run(
		"--api-base", proxy.URL(),
		"gateway", "request", "list", "--limit", "5",
		"--search-term", "acceptance",
		"--events-count", "0",
		"--ignored-count", "1",
		"--cli-events-count", "1",
	)
	require.NoError(t, err)

	query := RecordedQueryForPath(t, proxy, "/requests")
	assert.Equal(t, "acceptance", query.Get("search_term"))
	// events_count=0 finds requests that produced no events, which is the query
	// that explains a "missing" webhook. The zero has to survive to the wire.
	assert.Equal(t, "0", query.Get("events_count"))
	assert.Equal(t, "1", query.Get("ignored_count"))
	assert.Equal(t, "1", query.Get("cli_events_count"))
}

func TestRequestListWithSearchTerm(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--search-term", "acceptance", "--limit", "5")
}

// A request that produced no events is the usual reason a webhook looks
// missing, so this filter is asserted on results rather than on exit status.
func TestRequestListWithEventsCount(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	connID, eventID := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })

	type RequestListResponse struct {
		Models []Request `json:"models"`
	}

	// The request that produced the event just triggered. Anchoring on a known
	// id is what makes this test able to fail: asserting only that every
	// returned row matches the filter passes trivially when the page is empty,
	// so a filter that was dropped entirely — the failure worth catching —
	// looked identical to one that worked.
	var ev struct {
		RequestID string `json:"request_id"`
	}
	require.NoError(t, cli.RunJSON(&ev, "gateway", "event", "get", eventID))
	require.NotEmpty(t, ev.RequestID, "the event must name the request that produced it")

	ids := func(models []Request) []string {
		out := make([]string, 0, len(models))
		for _, r := range models {
			out = append(out, r.ID)
		}
		return out
	}

	// events_count is derived and settles after the event itself exists. The
	// setup waits for the event, not the counter, so querying immediately can
	// legitimately miss the request — which is how the first version of this
	// test failed in CI at 6 seconds while passing locally at 33.
	//
	// Polled by hand rather than with require.Eventually, which evaluates its
	// message arguments before the condition has run and would report an empty
	// list whatever actually came back.
	var withEvents RequestListResponse
	deadline := time.Now().Add(60 * time.Second)
	for {
		require.NoError(t, cli.RunJSON(&withEvents, "gateway", "request", "list", "--events-count", "1", "--limit", "50"))
		if slices.Contains(ids(withEvents.Models), ev.RequestID) {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("--events-count 1 never returned %s, the request known to have produced one event, "+
				"within 60s; the page held %d request(s): %v",
				ev.RequestID, len(withEvents.Models), ids(withEvents.Models))
		}
		time.Sleep(3 * time.Second)
	}
	for _, r := range withEvents.Models {
		assert.Equal(t, 1, r.EventsCount, "--events-count 1 must only return requests with one event")
	}

	var withoutEvents RequestListResponse
	require.NoError(t, cli.RunJSON(&withoutEvents, "gateway", "request", "list", "--events-count", "0", "--limit", "50"))
	// The boundary case. If the filter were ignored the API would return every
	// request, this one among them, so its absence is what proves the filter
	// reached the endpoint rather than being silently dropped.
	assert.NotContains(t, ids(withoutEvents.Models), ev.RequestID,
		"--events-count 0 must not return a request that produced an event")
	for _, r := range withoutEvents.Models {
		assert.Equal(t, 0, r.EventsCount, "--events-count 0 must only return requests with no events")
	}
}

func TestRequestListWithIgnoredAndCLIEventCounts(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	cli.RunExpectSuccess("gateway", "request", "list", "--ignored-count", "0", "--limit", "5")
	cli.RunExpectSuccess("gateway", "request", "list", "--cli-events-count", "0", "--limit", "5")
}
