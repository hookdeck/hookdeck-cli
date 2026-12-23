package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// recordedCall is one non-auth request a stub server received.
type recordedCall struct {
	Method string
	Path   string
	Body   map[string]interface{}
}

// runGatewayAgainst runs a gateway command against a stub server. respond
// answers every request other than key validation; the calls it received are
// returned with the command's error.
func runGatewayAgainst(t *testing.T, respond func(w http.ResponseWriter, r *http.Request), args ...string) ([]recordedCall, error) {
	t.Helper()

	var calls []recordedCall
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == hookdeck.APIPathPrefix+"/cli-auth/validate" {
			_ = json.NewEncoder(w).Encode(hookdeck.ValidateAPIKeyResponse{ProjectID: "proj_1", ProjectMode: "inbound"})
			return
		}
		call := recordedCall{Method: r.Method, Path: r.URL.Path}
		if r.Body != nil && r.Method != http.MethodGet {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &call.Body)
		}
		calls = append(calls, call)
		respond(w, r)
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

	return calls, root.Execute()
}

const replayResponseBody = `{"requests":[{"id":"req_new"}],"events":[{"id":"evt_1","webhook_id":"web_1","status":"QUEUED"}]}`

func respondWith(status int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

// TestRequestReplayPostsToReplayEndpoint: with no flags the body must be
// empty, so the API applies its default target (every active connection on
// the original source). Sending empty source_id or webhook_ids fields instead
// would change what is being asked for.
func TestRequestReplayPostsToReplayEndpoint(t *testing.T) {
	calls, err := runGatewayAgainst(t, respondWith(http.StatusOK, replayResponseBody),
		"gateway", "request", "replay", "req_1")
	require.NoError(t, err)

	require.Len(t, calls, 1)
	assert.Equal(t, http.MethodPost, calls[0].Method)
	assert.Equal(t, hookdeck.APIPathPrefix+"/requests/req_1/replay", calls[0].Path)
	assert.Empty(t, calls[0].Body, "no targeting flags means an empty body")
}

// TestRequestReplaySendsTargeting checks both targeting flags reach the API
// under the field names the spec gives them, with the connection list trimmed
// and empty entries dropped.
func TestRequestReplaySendsTargeting(t *testing.T) {
	calls, err := runGatewayAgainst(t, respondWith(http.StatusOK, replayResponseBody),
		"gateway", "request", "replay", "req_1", "--connection-ids", " web_1, web_2,", "--source-id", "src_2")
	require.NoError(t, err)

	require.Len(t, calls, 1)
	assert.Equal(t, "src_2", calls[0].Body["source_id"])
	assert.Equal(t, []interface{}{"web_1", "web_2"}, calls[0].Body["webhook_ids"])
}

func TestRequestReplaySurfacesAPIError(t *testing.T) {
	_, err := runGatewayAgainst(t,
		respondWith(http.StatusBadRequest, `{"message":"No matching connections found as replay target"}`),
		"gateway", "request", "replay", "req_1", "--connection-ids", "web_missing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to replay request")
	assert.Contains(t, err.Error(), "No matching connections found as replay target")
}

func TestFormatReplayResult(t *testing.T) {
	rejected := "NO_CONNECTION"
	cases := map[string]struct {
		result *hookdeck.RequestReplayResponse
		want   []string
		absent []string
	}{
		"one request with events": {
			result: &hookdeck.RequestReplayResponse{
				Requests: []hookdeck.Request{{ID: "req_new"}},
				Events:   []hookdeck.Event{{ID: "evt_1", WebhookID: "web_1", Status: "QUEUED"}},
			},
			want:   []string{"req_1 replayed as req_new: 1 event(s) created", "evt_1  connection web_1  QUEUED"},
			absent: []string{"No events were created"},
		},
		// The case a user testing a new filter or deduplication rule hits:
		// the replay is accepted and makes nothing. It must not read like a
		// delivery, and must name the request whose ignored events explain it.
		"no events": {
			result: &hookdeck.RequestReplayResponse{Requests: []hookdeck.Request{{ID: "req_new"}}},
			want: []string{
				"replayed as req_new: 0 event(s) created",
				"No events were created",
				"hookdeck gateway request ignored-events req_new",
			},
		},
		"fan out across sources": {
			result: &hookdeck.RequestReplayResponse{
				Requests: []hookdeck.Request{{ID: "req_a"}, {ID: "req_b"}},
				Events:   []hookdeck.Event{{ID: "evt_1"}, {ID: "evt_2"}},
			},
			want: []string{"replayed as 2 new requests (req_a, req_b): 2 event(s) created"},
		},
		"rejected replay": {
			result: &hookdeck.RequestReplayResponse{Requests: []hookdeck.Request{{ID: "req_new", RejectionCause: &rejected}}},
			want:   []string{"req_new was rejected: NO_CONNECTION"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			out := formatReplayResult("req_1", tc.result)
			for _, w := range tc.want {
				assert.Contains(t, out, w)
			}
			for _, a := range tc.absent {
				assert.NotContains(t, out, a)
			}
		})
	}
}

// TestRequestRetryIneligiblePointsToReplay: the API refuses to retry a request
// that already produced events, with a message that offers no way forward.
// The CLI adds the replay command for that request.
func TestRequestRetryIneligiblePointsToReplay(t *testing.T) {
	_, err := runGatewayAgainst(t,
		respondWith(http.StatusBadRequest, `{"message":"Request is not eligible for retry because it not rejected or has no ignored events","data":{"request_id":"req_1"}}`),
		"gateway", "request", "retry", "req_1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not eligible for retry", "the API's own message is kept")
	assert.Contains(t, err.Error(), "hookdeck gateway request replay req_1")
}

// TestRequestRetryOtherErrorsHaveNoReplayHint: only the eligibility refusal
// gets the hint. A missing request is not fixed by replaying it.
func TestRequestRetryOtherErrorsHaveNoReplayHint(t *testing.T) {
	_, err := runGatewayAgainst(t, respondWith(http.StatusNotFound, `{"message":"Not Found"}`),
		"gateway", "request", "retry", "req_1")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "request replay")
}

// TestRetryAndReplayHelpExplainTheDifference: the three commands a user picks
// between each say which one to use, so the choice can be made from --help.
func TestRetryAndReplayHelpExplainTheDifference(t *testing.T) {
	for name, long := range map[string]string{
		"request replay": newRequestReplayCmd().cmd.Long,
		"request retry":  newRequestRetryCmd().cmd.Long,
		"event retry":    newEventRetryCmd().cmd.Long,
	} {
		t.Run(name, func(t *testing.T) {
			assert.Contains(t, long, "hookdeck gateway request replay", "%s help must point at replay", name)
		})
	}
	assert.Contains(t, newRequestReplayCmd().cmd.Long, "rejected or that has ignored events")
}

// TestRequestReplayRejectsEmptyTargeting: an empty targeting flag, such as an
// unset shell variable, would otherwise drop the field and replay to every
// active connection on the source. It must fail before any request is made.
func TestRequestReplayRejectsEmptyTargeting(t *testing.T) {
	cases := map[string][]string{
		"empty connection ids": {"--connection-ids", ""},
		"only commas":          {"--connection-ids", " , "},
		"empty source id":      {"--source-id", " "},
	}
	for name, flags := range cases {
		t.Run(name, func(t *testing.T) {
			calls, err := runGatewayAgainst(t, respondWith(http.StatusOK, replayResponseBody),
				append([]string{"gateway", "request", "replay", "req_1"}, flags...)...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "is empty")
			assert.Empty(t, calls, "nothing may be sent")
		})
	}
}

// TestRequestRetryHintKeepsConnections: a retry limited to some connections
// must not suggest a replay to all of them.
func TestRequestRetryHintKeepsConnections(t *testing.T) {
	_, err := runGatewayAgainst(t,
		respondWith(http.StatusBadRequest, `{"message":"Request is not eligible for retry because it not rejected or has no ignored events"}`),
		"gateway", "request", "retry", "req_1", "--connection-ids", "web_1, web_2")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hookdeck gateway request replay req_1 --connection-ids web_1,web_2")
}

// TestFormatReplayResultRejectedHasNoIgnoredEventsPointer: a rejected request
// has no ignored events, so pointing at them would send the user to an empty
// list. The rejection cause is the answer.
func TestFormatReplayResultRejectedHasNoIgnoredEventsPointer(t *testing.T) {
	cause := "NO_CONNECTION"
	out := formatReplayResult("req_1", &hookdeck.RequestReplayResponse{
		Requests: []hookdeck.Request{{ID: "req_new", RejectionCause: &cause}},
	})
	assert.Contains(t, out, "req_new was rejected: NO_CONNECTION")
	assert.NotContains(t, out, "No events were created", "a rejected request has no ignored events to point at")
	assert.NotContains(t, out, "ignored-events")
}

// TestRetryHelpDoesNotOverstateEligibility: a request with one delivered event
// and one ignored event produced events and is still retryable, so the help
// must not say retry refuses any request that produced events.
func TestRetryHelpDoesNotOverstateEligibility(t *testing.T) {
	for name, long := range map[string]string{
		"request replay": newRequestReplayCmd().cmd.Long,
		"request retry":  newRequestRetryCmd().cmd.Long,
	} {
		assert.NotContains(t, long, "already produced events", name)
		assert.Contains(t, long, "accepted request with no ignored events", name)
	}
	assert.Contains(t, newEventRetryCmd().cmd.Long, "--connection-ids <connection-id>",
		"event retry must point at a replay onto the event's own connection")
}

// TestRequestRetryRejectsEmptyConnectionIDs: an empty --connection-ids would
// retry on every connection, and a refusal would suggest an untargeted replay.
func TestRequestRetryRejectsEmptyConnectionIDs(t *testing.T) {
	for name, v := range map[string]string{"empty": "", "only commas": " , "} {
		t.Run(name, func(t *testing.T) {
			calls, err := runGatewayAgainst(t, respondWith(http.StatusOK, `{}`),
				"gateway", "request", "retry", "req_1", "--connection-ids", v)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "is empty")
			assert.Empty(t, calls, "nothing may be sent")
		})
	}
}
