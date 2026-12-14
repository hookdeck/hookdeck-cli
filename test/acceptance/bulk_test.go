//go:build bulk

package acceptance

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bulkPlanResult is the JSON of a plan.
type bulkPlanResult struct {
	EstimatedCount *int `json:"estimated_count"`
}

// bulkJobResult is the JSON of a bulk operation.
type bulkJobResult struct {
	ID          string  `json:"id"`
	CancelledAt *string `json:"cancelled_at"`
	CompletedAt *string `json:"completed_at"`
	InProgress  bool    `json:"in_progress"`
	Query       any     `json:"query"`
}

// Every bulk operation these tests start is scoped to a connection or source
// the test created, never to the project, and is cancelled or allowed to finish
// before the test ends. A bulk operation cannot be deleted, so scoping is what
// keeps one test's operation off another test's resources and off the shared
// project (see #362 on leaked resources).
func cleanupBulk(t *testing.T, cli *CLIRunner, family, id string) {
	t.Helper()
	t.Cleanup(func() {
		// event-cancel has no cancel route, and a finished job rejects one; both
		// are fine here.
		if family == "event-cancel" {
			return
		}
		_, _, _ = cli.Run("gateway", "bulk", family, "cancel", id)
	})
}

func planCount(t *testing.T, cli *CLIRunner, family string, filters ...string) int {
	t.Helper()
	var plan bulkPlanResult
	args := append([]string{"gateway", "bulk", family, "plan"}, filters...)
	require.NoError(t, cli.RunJSON(&plan, args...))
	require.NotNil(t, plan.EstimatedCount, "the plan returned no estimate")
	return *plan.EstimatedCount
}

// waitForPlanCount polls the plan until its estimate reaches want, for up to 30
// seconds, and fails with the last count it saw. A plan counts events from the
// search index, which lags the event the trigger just created, so the first
// plan can legitimately read 0. Waiting for the count to arrive keeps the
// assertion exact: it still fails if the count never reaches want, or if it
// goes past it, which is what a discarded filter would produce.
func waitForPlanCount(t *testing.T, cli *CLIRunner, want int, family string, filters ...string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	last := planCount(t, cli, family, filters...)
	for last != want && time.Now().Before(deadline) {
		time.Sleep(time.Second)
		last = planCount(t, cli, family, filters...)
	}
	require.Equal(t, want, last, "plan estimated_count did not reach %d within 30s", want)
}

// waitForBulkEnd polls get until the operation finishes or the window ends.
func waitForBulkEnd(t *testing.T, cli *CLIRunner, family, id string) bulkJobResult {
	t.Helper()
	var job bulkJobResult
	for i := 0; i < propagationAttempts; i++ {
		require.NoError(t, cli.RunJSON(&job, "gateway", "bulk", family, "get", id))
		if job.CompletedAt != nil || job.CancelledAt != nil {
			return job
		}
		time.Sleep(propagationInterval)
	}
	return job
}

func TestBulkEventRetryPlanCreateGet(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	connID, eventID := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })

	// Positive and negative control: the filter must narrow the plan. A filter
	// the API dropped would give the same, project-wide, count for both.
	// The new event is indexed asynchronously, so wait for it to show in the plan.
	waitForPlanCount(t, cli, 1, "event-retry", "--connection-id", connID)
	assert.Equal(t, 0, planCount(t, cli, "event-retry", "--connection-id", connID+"_nope"),
		"a bogus connection must plan zero; if not, the filter is being discarded")
	assert.Equal(t, 1, planCount(t, cli, "event-retry", "--connection-id", connID, "--id", eventID))

	var job bulkJobResult
	require.NoError(t, cli.RunJSON(&job, "gateway", "bulk", "event-retry", "create",
		"--connection-id", connID, "--force"))
	require.NotEmpty(t, job.ID)
	cleanupBulk(t, cli, "event-retry", job.ID)

	end := waitForBulkEnd(t, cli, "event-retry", job.ID)
	assert.Equal(t, job.ID, end.ID)

	var listed struct {
		Models []bulkJobResult `json:"models"`
	}
	require.NoError(t, cli.RunJSON(&listed, "gateway", "bulk", "event-retry", "list", "--id", job.ID))
	require.Len(t, listed.Models, 1)
	assert.Equal(t, job.ID, listed.Models[0].ID)
}

func TestBulkEventCancelPlanCreate(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)

	// An event is only cancellable until it is delivered, and the mock
	// destination delivers within a second or two, so an event on a live
	// connection is a race: the plan counted it, and by create it was gone. A
	// paused connection holds its events (status HOLD) until it is resumed, and
	// a held event is cancellable, so the event stays cancellable for as long as
	// the test needs. The connection is deleted at the end, never resumed.
	connID := createTestConnectionWithMockDestination(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })
	cli.RunExpectSuccess("gateway", "connection", "pause", connID)
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	var src Source
	require.NoError(t, cli.RunJSON(&src, "gateway", "source", "get", conn.Source.ID))
	triggerTestEvent(t, src.URL)

	// The new event is indexed asynchronously, so wait for the plan to see it.
	// Both controls keep the assertion exact: a bogus connection must plan zero
	// (a discarded filter would count the whole project), and the held event
	// must be counted once.
	waitForPlanCount(t, cli, 1, "event-cancel", "--connection-id", connID)
	assert.Equal(t, 0, planCount(t, cli, "event-cancel", "--connection-id", connID+"_nope"))
	stdout := cli.RunExpectSuccess("gateway", "bulk", "event-cancel", "create", "--connection-id", connID, "--force")
	assert.Contains(t, stdout, "Started event bulk cancel")

	// The API has no cancel route for a bulk cancel, so the command is absent.
	out, stderr, err := cli.Run("gateway", "bulk", "event-cancel", "cancel", "bulk_x")
	require.Error(t, err)
	assert.Contains(t, out+stderr, "Unknown command")
}

func TestBulkRequestRetryAndReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	sourceID := conn.Source.ID

	for _, family := range []string{"request-retry", "request-replay"} {
		t.Run(family, func(t *testing.T) {
			assert.Equal(t, 1, planCount(t, cli, family, "--source-id", sourceID))
			assert.Equal(t, 0, planCount(t, cli, family, "--source-id", sourceID+"_nope"))

			// A bulk replay must say where it goes; replaying onto the connection
			// the requests came from keeps the effect on the test's own resources.
			args := []string{"gateway", "bulk", family, "create", "--source-id", sourceID, "--force"}
			if family == "request-replay" {
				args = append(args, "--target-connection-ids", connID)
			}
			var job bulkJobResult
			require.NoError(t, cli.RunJSON(&job, args...))
			require.NotEmpty(t, job.ID)
			cleanupBulk(t, cli, family, job.ID)
			assert.Equal(t, job.ID, waitForBulkEnd(t, cli, family, job.ID).ID)
		})
	}
}

func TestBulkIgnoredEventRetryPlan(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	connID := createTestConnectionWithMockDestination(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })

	// A fresh connection has ignored nothing; the point is that the family's
	// own filters are accepted by the API, and that creating over zero matches
	// starts nothing.
	assert.Equal(t, 0, planCount(t, cli, "ignored-event-retry", "--connection-id", connID, "--cause", "FILTERED"))
	stdout := cli.RunExpectSuccess("gateway", "bulk", "ignored-event-retry", "create",
		"--connection-id", connID, "--force")
	assert.Contains(t, stdout, "No ignored events match")
}

func TestBulkCreateNeedsForceWithoutTerminal(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })

	inProgress := func() []bulkJobResult {
		var listed struct {
			Models []bulkJobResult `json:"models"`
		}
		require.NoError(t, cli.RunJSON(&listed, "gateway", "bulk", "event-retry", "list", "--in-progress", "true"))
		return listed.Models
	}
	before := map[string]bool{}
	for _, m := range inProgress() {
		before[m.ID] = true
	}

	// Create plans first and starts nothing when the plan is zero, which exits 0
	// before the terminal check. The plan counts from the search index, which can
	// lag the event just created, so wait for it to see the event; otherwise the
	// command can legitimately exit 0 and the test below fails on a race.
	waitForPlanCount(t, cli, 1, "event-retry", "--connection-id", connID)
	stdout, stderr, err := cli.Run("gateway", "bulk", "event-retry", "create", "--connection-id", connID)
	require.Error(t, err)
	assert.True(t, strings.Contains(stdout+stderr, "--force"), "output: %s %s", stdout, stderr)
	after := inProgress()
	// Nothing may have been started by the refused command. Only the jobs this
	// test could have started are looked at: the project is shared, so other
	// tests' (and other runs') in-progress jobs are none of its business, and
	// cancelling them would break them. A job this test started is one that was
	// not listed before the command ran and whose query names this test's
	// connection.
	for _, m := range after {
		if !before[m.ID] && strings.Contains(fmt.Sprint(m.Query), connID) {
			_, _, _ = cli.Run("gateway", "bulk", "event-retry", "cancel", m.ID)
			t.Errorf("the refused command started bulk job %s", m.ID)
		}
	}
}

func TestEventAndRequestReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	connID, eventID := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	reqs := pollForRequestsBySourceID(t, cli, conn.Source.ID)

	var res struct {
		Requests []Request `json:"requests"`
		Events   []Event   `json:"events"`
	}
	require.NoError(t, cli.RunJSON(&res, "gateway", "event", "replay", eventID))
	require.NotEmpty(t, res.Events, "a replay creates new events")
	assert.NotEqual(t, eventID, res.Events[0].ID, "a replay makes a new event; it does not touch the original")
	assert.Equal(t, connID, res.Events[0].WebhookID)

	stdout := cli.RunExpectSuccess("gateway", "request", "replay", reqs[0].ID, "--target-connection-ids", connID)
	assert.Contains(t, stdout, "event(s) created")
}

// plan --all is the read-only half of `create --all`, and the half that can run
// against the shared project: it counts, and changes nothing. With no filter the
// CLI used to send an empty query, which the API refuses ("Empty query object is
// not allowed") on plan and on create alike, so --all could never succeed. This
// runs it for every family and needs the API to accept it and return a count.
//
// `create --all` is deliberately not run here: it acts on everything in the
// project, including other tests' events. Its query is the same one plan sends
// (unit tests pin both), and `create` against a scoped filter is covered above.
func TestBulkPlanAllEveryFamily(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	for _, family := range []string{"event-retry", "event-cancel", "ignored-event-retry", "request-retry", "request-replay"} {
		t.Run(family, func(t *testing.T) {
			planCount(t, cli, family, "--all")
		})
	}

	// "All" is not "none": a connection's own event is inside it. The scoped
	// count is a lower bound on the all count; a filter that matched nothing
	// would fail here.
	connID, _ := createConnectionAndTriggerEvent(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })
	waitForPlanCount(t, cli, 1, "event-retry", "--connection-id", connID)
	assert.GreaterOrEqual(t, planCount(t, cli, "event-retry", "--all"), 1)
}

// With neither a filter nor --all, plan refuses before calling the API, the same
// as create: no filter would count (and create would touch) the whole project.
func TestBulkPlanWithNoFilterNeedsAll(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	stdout, stderr, err := cli.Run("gateway", "bulk", "event-retry", "plan")
	require.Error(t, err)
	assert.Contains(t, stdout+stderr, "--all")
}
