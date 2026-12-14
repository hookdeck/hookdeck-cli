package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// seenRequest is one call the command made to the stub API.
type seenRequest struct {
	method string
	path   string
	query  url.Values
	body   string
}

type bulkStub struct {
	mu     sync.Mutex
	seen   []seenRequest
	routes map[string]string // "METHOD /suffix" -> JSON response
}

func (s *bulkStub) callsTo(method, suffix string) []seenRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []seenRequest
	for _, r := range s.seen {
		if r.method == method && strings.HasSuffix(r.path, suffix) {
			out = append(out, r)
		}
	}
	return out
}

// runBulk runs the gateway command tree against a stub API and returns what the
// command printed on stdout and stderr, what the stub saw, and the error.
func runBulk(t *testing.T, routes map[string]string, args ...string) (stdout, stderr string, stub *bulkStub, err error) {
	t.Helper()
	stub = &bulkStub{routes: routes}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == hookdeck.APIPathPrefix+"/cli-auth/validate" {
			_ = json.NewEncoder(w).Encode(hookdeck.ValidateAPIKeyResponse{ProjectID: "proj_1", ProjectMode: "inbound"})
			return
		}
		raw, _ := io.ReadAll(r.Body)
		stub.mu.Lock()
		stub.seen = append(stub.seen, seenRequest{r.Method, r.URL.Path, r.URL.Query(), string(raw)})
		stub.mu.Unlock()
		for key, resp := range routes {
			parts := strings.SplitN(key, " ", 2)
			if parts[0] == r.Method && strings.HasSuffix(r.URL.Path, parts[1]) {
				_, _ = w.Write([]byte(resp))
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"no stub route"}`))
	}))
	t.Cleanup(server.Close)

	config.ResetAPIClientForTesting()
	t.Cleanup(config.ResetAPIClientForTesting)
	old := Config
	t.Cleanup(func() { Config = old })
	Config = config.Config{APIBaseURL: server.URL, LogLevel: "info"}
	Config.Profile.APIKey = "sk_test_123456789012"
	Config.Profile.ProjectId = "proj_1"
	Config.Profile.ProjectType = config.ProjectTypeEventGateway

	root := &cobra.Command{Use: "hookdeck", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(newGatewayCmd().cmd)
	root.SetArgs(args)
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)

	oldOut, oldErr := os.Stdout, os.Stderr
	outR, outW, _ := os.Pipe()
	errR, errW, _ := os.Pipe()
	os.Stdout, os.Stderr = outW, errW
	err = root.Execute()
	os.Stdout, os.Stderr = oldOut, oldErr
	_ = outW.Close()
	_ = errW.Close()
	var ob, eb bytes.Buffer
	_, _ = io.Copy(&ob, outR)
	_, _ = io.Copy(&eb, errR)
	return ob.String(), eb.String(), stub, err
}

func withTerminal(t *testing.T, isTerminal bool) {
	t.Helper()
	orig := stdinIsTerminal
	t.Cleanup(func() { stdinIsTerminal = orig })
	stdinIsTerminal = func() bool { return isTerminal }
}

const (
	planOf5 = `{"estimated_count":5,"estimated_batch":1}`
	planOf0 = `{"estimated_count":0,"estimated_batch":0}`
	jobJSON = `{"id":"bulk_1","team_id":"t","type":"x","created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:00:00Z","cancelled_at":null,"completed_at":null,"in_progress":true,"estimated_count":5}`
)

// ---- filters: bulk equals list ----

var bracketPattern = regexp.MustCompile(`^query\[([a-z_]+)\](?:\[([a-z]+)\])?(\[\])?$`)

// flatQuery reduces the bulk plan's bracket-encoded query to the flat shape the
// list command sends: query[created_at][gte]=X -> created_at[gte]=X, and a list
// query[id][]=a&query[id][]=b -> id=a,b.
func flatQuery(t *testing.T, q url.Values) map[string]string {
	t.Helper()
	out := map[string]string{}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		m := bracketPattern.FindStringSubmatch(k)
		require.NotNil(t, m, "unexpected plan query key %q", k)
		name := m[1]
		if m[2] != "" {
			name += "[" + m[2] + "]"
		}
		out[name] = strings.Join(q[k], ",")
	}
	return out
}

// everyEventFilter and everyRequestFilter set every filter flag the list
// command has. If a flag were added to the list command and not to bulk, the
// bulk command would reject it as unknown; if it were added to both under
// different keys, the comparison below would differ.
var everyEventFilter = []string{
	"--id", "evt_1,evt_2", "--connection-id", "web_1", "--source-id", "src_1",
	"--destination-id", "des_1", "--status", "failed", "--attempts", "3",
	"--response-status", "500", "--error-code", "TIMEOUT", "--cli-id", "cli_1",
	"--issue-id", "iss_1", "--delivery-group", "grp_1",
	"--created-after", "2026-01-01T00:00:00Z", "--created-before", "2026-02-01T00:00:00Z",
	"--successful-at-after", "2026-01-02T00:00:00Z", "--successful-at-before", "2026-01-03T00:00:00Z",
	"--last-attempt-at-after", "2026-01-04T00:00:00Z", "--last-attempt-at-before", "2026-01-05T00:00:00Z",
	"--next-attempt-at-after", "2026-01-06T00:00:00Z", "--next-attempt-at-before", "2026-01-07T00:00:00Z",
	"--headers", `{"a":"b"}`, "--body", `{"c":"d"}`, "--path", "/hook",
	"--parsed-query", `{"e":"f"}`, "--search-term", "cus_1234",
}

var everyRequestFilter = []string{
	"--id", "req_1", "--source-id", "src_1", "--status", "REJECTED", "--verified", "true",
	"--rejection-cause", "NO_CONNECTION",
	"--created-after", "2026-01-01T00:00:00Z", "--created-before", "2026-02-01T00:00:00Z",
	"--ingested-at-after", "2026-01-02T00:00:00Z", "--ingested-at-before", "2026-01-03T00:00:00Z",
	"--headers", `{"a":"b"}`, "--body", `{"c":"d"}`, "--path", "/hook",
	"--parsed-query", `{"e":"f"}`, "--search-term", "cus_1234",
	"--events-count", "0", "--ignored-count", "2", "--cli-events-count", "1",
}

func listFlatQuery(t *testing.T, resource string, filters []string) map[string]string {
	t.Helper()
	args := append([]string{"gateway", resource, "list"}, filters...)
	_, _, stub, err := runBulk(t, map[string]string{"GET /" + resource + "s": `{"models":[],"pagination":{"limit":100}}`}, args...)
	require.NoError(t, err)
	calls := stub.callsTo("GET", "/"+resource+"s")
	require.Len(t, calls, 1)
	out := map[string]string{}
	for k, vs := range calls[0].query {
		switch k {
		case "limit", "order_by", "dir", "next", "prev", "include":
			continue
		}
		// The list sends a list filter as repeated key[]=value.
		out[strings.TrimSuffix(k, "[]")] = strings.Join(vs, ",")
	}
	return out
}

func planFlatQuery(t *testing.T, family string, filters []string) map[string]string {
	t.Helper()
	args := append([]string{"gateway", "bulk", family, "plan"}, filters...)
	_, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5}, args...)
	require.NoError(t, err)
	calls := stub.callsTo("GET", "/plan")
	require.Len(t, calls, 1)
	return flatQuery(t, calls[0].query)
}

// TestBulkFiltersEqualListFilters is the property the command shape promises:
// a list you have checked becomes a bulk operation by changing the verb. It
// sets every filter flag on the list command and on each bulk family that
// shares its filters, and requires the API to be sent the same query, key for
// key and value for value.
func TestBulkFiltersEqualListFilters(t *testing.T) {
	cases := []struct {
		resource string
		families []string
		filters  []string
	}{
		{"event", []string{"event-retry", "event-cancel"}, everyEventFilter},
		{"request", []string{"request-retry", "request-replay"}, everyRequestFilter},
	}
	for _, c := range cases {
		list := listFlatQuery(t, c.resource, c.filters)
		require.NotEmpty(t, list)
		for _, fam := range c.families {
			t.Run(fam, func(t *testing.T) {
				assert.Equal(t, list, planFlatQuery(t, fam, c.filters),
					"%s plan must send the filters `%s list` sends", fam, c.resource)
			})
		}
	}
}

// Each filter is also checked on its own, so a filter that bulk drops cannot
// hide behind the others, and the negative control: a bogus value must come
// through as that value, not vanish.
func TestBulkEachFilterReachesThePlan(t *testing.T) {
	for _, c := range []struct {
		family  string
		filters []string
	}{{"event-retry", everyEventFilter}, {"request-retry", everyRequestFilter}} {
		for i := 0; i+1 < len(c.filters); i += 2 {
			flag, value := c.filters[i], c.filters[i+1]
			t.Run(c.family+flag, func(t *testing.T) {
				got := planFlatQuery(t, c.family, []string{flag, value})
				require.Len(t, got, 1, "%s must produce exactly one filter", flag)
				for _, v := range got {
					assert.True(t, strings.EqualFold(value, v), "sent %q for %q", v, value)
				}
			})
		}
	}
}

// Every filter a family's flags can send must be one the family declares in
// the OpenAPI matrix: the API ignores an undeclared filter and runs across
// everything the rest match, so a flag outside the matrix is a wider operation
// than the person typed.
func TestBulkFilterFlagsAreDeclaredByTheFamily(t *testing.T) {
	for _, spec := range bulkFamilySpecs {
		t.Run(spec.use, func(t *testing.T) {
			probe := &cobra.Command{Use: "probe"}
			filters := spec.newFilters()
			filters.addFlags(probe)
			probe.Flags().VisitAll(func(f *pflag.Flag) {
				v := "1"
				if f.Name == "status" {
					v = "failed"
					if spec.noun == "request" {
						v = "rejected"
					}
				}
				require.NoError(t, f.Value.Set(v))
			})
			params, err := filters.params()
			require.NoError(t, err)
			require.NotEmpty(t, params)
			declared := map[string]bool{}
			for _, d := range hookdeck.BulkFilters[spec.family] {
				declared[d] = true
			}
			for key := range params {
				base := key
				if m := rangeKeyPattern.FindStringSubmatch(key); m != nil {
					base = m[1]
				}
				assert.True(t, declared[base], "%s sends %q, which %s does not declare", spec.use, base, spec.family)
			}
		})
	}
}

// ---- query typing ----

func TestBulkQueryFromParamsTypesTheValues(t *testing.T) {
	q, err := bulkQueryFromParams(map[string]string{
		"id":              "a,b",
		"webhook_id":      "web_1",
		"attempts":        "3",
		"events_count":    "0",
		"verified":        "false",
		"created_at[gte]": "2026-01-01T00:00:00Z",
		"created_at[lte]": "2026-02-01T00:00:00Z",
		"search_term":     "cus_1234",
		"response_status": "500,502",
	})
	require.NoError(t, err)
	assert.Equal(t, []interface{}{"a", "b"}, q["id"])
	assert.Equal(t, "web_1", q["webhook_id"], "one value stays a string, as the list sends it")
	assert.Equal(t, float64(3), q["attempts"])
	assert.Equal(t, float64(0), q["events_count"], "zero must survive: it finds requests that produced no events")
	assert.Equal(t, false, q["verified"])
	assert.Equal(t, map[string]interface{}{"gte": "2026-01-01T00:00:00Z", "lte": "2026-02-01T00:00:00Z"}, q["created_at"])
	assert.Equal(t, []interface{}{float64(500), float64(502)}, q["response_status"])
}

func TestBulkQueryRejectsBadNumbersAndBooleans(t *testing.T) {
	_, err := bulkQueryFromParams(map[string]string{"attempts": "many"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--attempts")
	_, err = bulkQueryFromParams(map[string]string{"attempts": "1,2"})
	require.Error(t, err)
	_, err = bulkQueryFromParams(map[string]string{"verified": "maybe"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--verified")
}

// ---- create: plan first, confirm, then write ----

func TestBulkCreateWithoutTerminalRefusesWithoutForce(t *testing.T) {
	withTerminal(t, false)
	_, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST /retry": jobJSON},
		"gateway", "bulk", "event-retry", "create", "--status", "failed")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--force")
	assert.Empty(t, stub.callsTo("POST", "/bulk/events/retry"), "nothing may be created without a confirmation")
	assert.Len(t, stub.callsTo("GET", "/plan"), 1, "the plan is a read and runs first")
}

func TestBulkCreateForceSkipsPromptAndSendsTypedBody(t *testing.T) {
	withTerminal(t, false)
	stdout, stderr, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST /retry": jobJSON},
		"gateway", "bulk", "event-retry", "create", "--status", "failed", "--connection-id", "web_1", "--attempts", "2", "--force")
	require.NoError(t, err)
	posts := stub.callsTo("POST", "/bulk/events/retry")
	require.Len(t, posts, 1)
	var body map[string]map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(posts[0].body), &body))
	assert.Equal(t, "FAILED", body["query"]["status"])
	assert.Equal(t, "web_1", body["query"]["webhook_id"], "connection-id is webhook_id on the wire")
	assert.Equal(t, float64(2), body["query"]["attempts"])
	assert.Contains(t, stdout, "bulk_1")
	assert.NotContains(t, stderr, "[y/N]")
}

func TestBulkCreatePromptShowsPlanCountOnStderrAndHonoursNo(t *testing.T) {
	withTerminal(t, true)
	// A terminal answers; feed "n" on stdin.
	r, w, _ := os.Pipe()
	oldIn := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = oldIn })
	_, _ = w.WriteString("n\n")
	_ = w.Close()

	stdout, stderr, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST /retry": jobJSON},
		"gateway", "bulk", "event-retry", "create", "--status", "failed")
	require.NoError(t, err, "declining is a successful no-op")
	assert.Contains(t, stderr, "Retry 5 events matching status=FAILED", "the prompt must carry the plan count")
	assert.Empty(t, stdout, "the prompt must not go to stdout")
	assert.Empty(t, stub.callsTo("POST", "/bulk/events/retry"))
}

func TestBulkCreateRefusesNoFiltersWithoutAll(t *testing.T) {
	withTerminal(t, false)
	_, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST /retry": jobJSON},
		"gateway", "bulk", "event-retry", "create", "--force")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--all")
	assert.Empty(t, stub.seen, "an unfiltered create must not reach the API at all")

	_, _, stub, err = runBulk(t, map[string]string{"GET /plan": planOf5, "POST /retry": jobJSON},
		"gateway", "bulk", "event-retry", "create", "--all", "--force")
	require.NoError(t, err)
	assert.Len(t, stub.callsTo("POST", "/bulk/events/retry"), 1)

	_, _, _, err = runBulk(t, nil, "gateway", "bulk", "event-retry", "create", "--all", "--status", "failed", "--force")
	require.Error(t, err)
}

// A filter flag that holds only separators or blanks parses to no values. It
// must be an error, not "a filter was given": otherwise the no-filter guard is
// bypassed and the API is sent an empty list (e.g. "id":[]) that plan counts as
// the whole project.
func TestBulkEmptyFilterValuesAreRejectedByPlanAndCreate(t *testing.T) {
	withTerminal(t, false)
	cases := []struct {
		family string
		flag   string
		value  string
	}{
		{"event-retry", "--id", ","},
		{"event-retry", "--id", " "},
		{"event-retry", "--attempts", ","},
		{"event-retry", "--response-status", " , "},
		{"request-retry", "--id", ","},
		{"request-retry", "--events-count", ","},
		{"ignored-event-retry", "--cause", " "},
		{"ignored-event-retry", "--connection-id", " "},
		// A blank range flag is named by the flag, not by the API field it fills.
		{"event-retry", "--created-after", " "},
		{"event-retry", "--created-before", " "},
		{"event-retry", "--successful-at-after", " "},
		{"event-retry", "--next-attempt-at-before", " "},
		{"request-retry", "--ingested-at-after", " "},
		// An empty JSON object is read by the API as no filter at all (a plan
		// with --headers '{}' counted the whole project), so it is no filter here.
		{"event-retry", "--headers", "{}"},
		{"event-retry", "--body", "{}"},
		{"event-retry", "--parsed-query", "{}"},
		{"event-retry", "--headers", " { } "},
		{"request-retry", "--headers", "{}"},
		{"request-retry", "--parsed-query", "{}"},
	}
	for _, c := range cases {
		for _, verb := range []string{"plan", "create"} {
			t.Run(c.family+" "+verb+" "+c.flag+"="+c.value, func(t *testing.T) {
				args := []string{"gateway", "bulk", c.family, verb, c.flag, c.value}
				if verb == "create" {
					args = append(args, "--force")
				}
				_, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST /retry": jobJSON}, args...)
				require.Error(t, err)
				assert.Contains(t, err.Error(), c.flag, "the error names the flag")
				assert.Empty(t, stub.seen, "a rejected filter must not reach the API")
			})
		}
	}
}

func TestBulkCreatePromptDoesNotListEmptyFilters(t *testing.T) {
	q := describeBulkQuery(map[string]string{"status": "FAILED"})
	assert.Equal(t, "status=FAILED", q)
}

func TestBulkCreateStartsNothingWhenPlanIsZero(t *testing.T) {
	withTerminal(t, false)
	stdout, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf0, "POST /retry": jobJSON},
		"gateway", "bulk", "event-retry", "create", "--status", "failed", "--force")
	require.NoError(t, err)
	assert.Contains(t, stdout, "No events match")
	assert.Empty(t, stub.callsTo("POST", "/bulk/events/retry"))
}

func TestBulkRequestReplaySendsTarget(t *testing.T) {
	withTerminal(t, false)
	_, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST /replay": jobJSON},
		"gateway", "bulk", "request-replay", "create", "--status", "rejected",
		"--target-source-id", "src_2", "--target-connection-ids", "web_1,web_2", "--force")
	require.NoError(t, err)
	posts := stub.callsTo("POST", "/bulk/requests/replay")
	require.Len(t, posts, 1)
	var body map[string]map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(posts[0].body), &body))
	assert.Equal(t, map[string]interface{}{"source_id": "src_2", "webhook_ids": []interface{}{"web_1", "web_2"}}, body["query"]["target"])
	// The plan takes the same query minus target, which is not a filter.
	plan := stub.callsTo("GET", "/plan")[0]
	for k := range plan.query {
		assert.NotContains(t, k, "target")
	}
}

// ---- JSON output ----

func TestBulkJSONOutputIsOnlyJSON(t *testing.T) {
	withTerminal(t, false)
	routes := map[string]string{
		"GET /plan":    planOf5,
		"POST /retry":  jobJSON,
		"GET /bulk_1":  jobJSON,
		"POST /cancel": jobJSON,
		"GET /retry":   `{"models":[` + jobJSON + `],"pagination":{"limit":100}}`,
	}
	for name, args := range map[string][]string{
		"plan":   {"plan", "--status", "failed"},
		"create": {"create", "--status", "failed", "--force"},
		"get":    {"get", "bulk_1"},
		"cancel": {"cancel", "bulk_1"},
		"list":   {"list"},
	} {
		t.Run(name, func(t *testing.T) {
			full := append([]string{"gateway", "bulk", "event-retry"}, args...)
			stdout, _, _, err := runBulk(t, routes, append(full, "--output", "json")...)
			require.NoError(t, err)
			var v interface{}
			require.NoError(t, json.Unmarshal([]byte(stdout), &v), "stdout must be one JSON document, got %q", stdout)
		})
	}
}

func TestBulkCreateJSONWithPromptKeepsStdoutClean(t *testing.T) {
	withTerminal(t, true)
	r, w, _ := os.Pipe()
	oldIn := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = oldIn })
	_, _ = w.WriteString("y\n")
	_ = w.Close()
	stdout, stderr, _, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST /retry": jobJSON},
		"gateway", "bulk", "event-retry", "create", "--status", "failed", "--output", "json")
	require.NoError(t, err)
	assert.Contains(t, stderr, "[y/N]")
	var job map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(stdout), &job), "stdout: %q", stdout)
	assert.Equal(t, "bulk_1", job["id"])
}

// ---- shape ----

func TestBulkCommandSurface(t *testing.T) {
	root := newBulkCmd().cmd
	total := 0
	for _, fam := range root.Commands() {
		names := []string{}
		for _, c := range fam.Commands() {
			names = append(names, c.Name())
			total++
		}
		sort.Strings(names)
		if fam.Name() == "event-cancel" {
			assert.Equal(t, []string{"create", "get", "list", "plan"}, names, "the API has no cancel route for a bulk cancel")
		} else {
			assert.Equal(t, []string{"cancel", "create", "get", "list", "plan"}, names, fam.Name())
		}
	}
	assert.Equal(t, 24, total, "five families, 24 operations: events cancel has no cancel")
}

func TestReplaySendsTargetBody(t *testing.T) {
	for _, c := range []struct{ noun, path string }{{"event", "/events/evt_1/replay"}, {"request", "/requests/req_1/replay"}} {
		t.Run(c.noun, func(t *testing.T) {
			id := map[string]string{"event": "evt_1", "request": "req_1"}[c.noun]
			resp := `{"requests":[{"id":"req_9","source_id":"src_1"}],"events":[{"id":"evt_9"}]}`
			stdout, _, stub, err := runBulk(t, map[string]string{"POST /replay": resp},
				"gateway", c.noun, "replay", id, "--target-connection-ids", "web_1")
			require.NoError(t, err)
			posts := stub.callsTo("POST", c.path)
			require.Len(t, posts, 1)
			assert.JSONEq(t, `{"webhook_ids":["web_1"]}`, posts[0].body)
			assert.Contains(t, stdout, "1 event(s) created")

			_, _, stub, err = runBulk(t, map[string]string{"POST /replay": resp}, "gateway", c.noun, "replay", id)
			require.NoError(t, err)
			assert.JSONEq(t, `{}`, stub.callsTo("POST", c.path)[0].body, "no flags means replay where it went before")
		})
	}
}

func TestReplayWithNoEventsIsAnError(t *testing.T) {
	resp := `{"requests":[{"id":"req_9","source_id":"src_1","rejection_cause":"NO_CONNECTION"}],"events":[]}`
	_, _, _, err := runBulk(t, map[string]string{"POST /replay": resp}, "gateway", "request", "replay", "req_1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NO_CONNECTION")
}

func TestBulkListSendsIDsAsAList(t *testing.T) {
	_, _, stub, err := runBulk(t, map[string]string{"GET /retry": `{"models":[],"pagination":{"limit":100}}`},
		"gateway", "bulk", "event-retry", "list", "--id", "bulk_1,bulk_2", "--in-progress", "true")
	require.NoError(t, err)
	q := stub.callsTo("GET", "/bulk/events/retry")[0].query
	assert.Equal(t, []string{"bulk_1", "bulk_2"}, q["id[]"], "a comma-joined id would match nothing")
	assert.Equal(t, "true", q.Get("in_progress"))
}

// The API answers a bulk replay with no target 422 ("query.target must contain
// at least one of [source_id, webhook_ids]"), found by the acceptance test.
// Refusing here says so before any call is made.
func TestBulkRequestReplayRequiresATarget(t *testing.T) {
	withTerminal(t, false)
	_, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST /replay": jobJSON},
		"gateway", "bulk", "request-replay", "create", "--status", "rejected", "--force")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--target-source-id")
	assert.Empty(t, stub.seen)
}

// ---- --all: an always-true filter, because the API refuses an empty query ----

// wantAllQuery is what --all must send for each family, as the plan route
// receives it (bracket notation) and as the create route receives it (JSON).
// The API answers 400 "Empty query object is not allowed" to an empty query on
// both, so --all with no filter has to say "everything" as a filter. Every
// record of the event and request families has a created_at; the ignored-events
// family declares no date field, so it lists every cause.
var wantAllQuery = []struct {
	family   string
	route    string
	planWant url.Values
	body     string
}{
	{"event-retry", "/bulk/events/retry", url.Values{"query[created_at][gte]": {"1970-01-01T00:00:00Z"}}, `{"created_at":{"gte":"1970-01-01T00:00:00Z"}}`},
	{"event-cancel", "/bulk/events/cancel", url.Values{"query[created_at][gte]": {"1970-01-01T00:00:00Z"}}, `{"created_at":{"gte":"1970-01-01T00:00:00Z"}}`},
	{"request-retry", "/bulk/requests/retry", url.Values{"query[created_at][gte]": {"1970-01-01T00:00:00Z"}}, `{"created_at":{"gte":"1970-01-01T00:00:00Z"}}`},
	{"ignored-event-retry", "/bulk/ignored-events/retry", nil, `{"cause":["DISABLED","FILTERED","TRANSFORMATION_FAILED","CLI_DISCONNECTED"]}`},
}

func TestBulkPlanAllSendsAnAlwaysTrueQueryPerFamily(t *testing.T) {
	for _, c := range wantAllQuery {
		t.Run(c.family, func(t *testing.T) {
			stdout, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5}, "gateway", "bulk", c.family, "plan", "--all")
			require.NoError(t, err)
			assert.Contains(t, stdout, "5")
			calls := stub.callsTo("GET", c.route+"/plan")
			require.Len(t, calls, 1)
			q := calls[0].query
			require.NotEmpty(t, q, "an empty query is what the API refuses")
			if c.planWant != nil {
				assert.Equal(t, c.planWant, q)
			} else {
				assert.Equal(t, url.Values{"query[cause][]": hookdeck.IgnoredEventCauses}, q)
			}
			assert.NotContains(t, stdout, "1970", "the synthetic filter is not echoed as if it were the user's")
		})
	}
}

func TestBulkCreateAllSendsAnAlwaysTrueQueryPerFamily(t *testing.T) {
	withTerminal(t, false)
	for _, c := range wantAllQuery {
		t.Run(c.family, func(t *testing.T) {
			stdout, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST " + c.route: jobJSON},
				"gateway", "bulk", c.family, "create", "--all", "--force")
			require.NoError(t, err)
			assert.Contains(t, stdout, "bulk_1")
			assert.Len(t, stub.callsTo("GET", c.route+"/plan"), 1, "create plans first, with the same query")
			posts := stub.callsTo("POST", c.route)
			require.Len(t, posts, 1)
			var body struct {
				Query json.RawMessage `json:"query"`
			}
			require.NoError(t, json.Unmarshal([]byte(posts[0].body), &body))
			assert.JSONEq(t, c.body, string(body.Query))
		})
	}
}

func TestBulkAllPromptSaysAllNotTheFilter(t *testing.T) {
	withTerminal(t, true)
	r, w, _ := os.Pipe()
	oldIn := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = oldIn })
	_, _ = w.WriteString("n\n")
	_ = w.Close()
	_, stderr, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST /retry": jobJSON},
		"gateway", "bulk", "event-retry", "create", "--all")
	require.NoError(t, err)
	assert.Contains(t, stderr, "Retry 5 events (all of them)")
	assert.NotContains(t, stderr, "1970")
	assert.Empty(t, stub.callsTo("POST", "/bulk/events/retry"), "declining starts nothing")
}

func TestBulkAllCreateWithoutTerminalNeedsForce(t *testing.T) {
	withTerminal(t, false)
	_, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST /retry": jobJSON},
		"gateway", "bulk", "event-retry", "create", "--all")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--force")
	assert.Empty(t, stub.callsTo("POST", "/bulk/events/retry"))
}

func TestBulkAllCreateStartsNothingWhenPlanIsZero(t *testing.T) {
	withTerminal(t, false)
	stdout, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf0, "POST /retry": jobJSON},
		"gateway", "bulk", "event-retry", "create", "--all", "--force")
	require.NoError(t, err)
	assert.Contains(t, stdout, "No events match")
	assert.Empty(t, stub.callsTo("POST", "/bulk/events/retry"))
}

// --all with filters is refused, not narrowed: "all" and "these" contradict, and
// silently dropping either would run a different operation than was typed. Plan
// and create agree on it, and on refusing no filter without --all.
func TestBulkPlanAndCreateAgreeOnAllAndFilters(t *testing.T) {
	withTerminal(t, false)
	for _, verb := range []string{"plan", "create"} {
		t.Run(verb+" --all with a filter", func(t *testing.T) {
			_, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST /retry": jobJSON},
				"gateway", "bulk", "event-retry", verb, "--all", "--status", "failed")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "cannot be combined")
			assert.Empty(t, stub.seen)
		})
		t.Run(verb+" with neither", func(t *testing.T) {
			_, _, stub, err := runBulk(t, map[string]string{"GET /plan": planOf5, "POST /retry": jobJSON},
				"gateway", "bulk", "event-retry", verb)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "--all")
			assert.Empty(t, stub.seen, "an unfiltered %s must not reach the API", verb)
		})
	}
}

func TestBulkMatchAllQueryIsDeclaredByEachFamily(t *testing.T) {
	for _, f := range hookdeck.BulkFamilies() {
		q := hookdeck.BulkMatchAllQuery(f)
		require.NotEmpty(t, q, f)
		assert.NoError(t, hookdeck.RejectUnsupportedBulkFilters(f, q), "%s must declare the filter it is sent", f)
	}
}
