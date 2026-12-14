package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

const issueTriggersPath = hookdeck.APIPathPrefix + "/issue-triggers"

// captureStdout runs fn and returns what it wrote to os.Stdout.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	orig := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = orig }()
	done := make(chan string)
	go func() { b, _ := io.ReadAll(r); done <- string(b) }()
	fn()
	require.NoError(t, w.Close())
	return <-done
}

// triggerStub answers an issue-trigger request. stored is what GET by id returns;
// a list answers with listModels. Everything else echoes a trigger.
func triggerStub(stored map[string]interface{}, listModels []interface{}, queries *[]url.Values) func(r *http.Request) interface{} {
	return func(r *http.Request) interface{} {
		if r.Method == http.MethodGet && r.URL.Path == issueTriggersPath {
			if queries != nil {
				*queries = append(*queries, r.URL.Query())
			}
			return map[string]interface{}{"models": listModels, "pagination": map[string]interface{}{"limit": 100}}
		}
		if r.Method == http.MethodGet {
			return stored
		}
		if r.Method == http.MethodDelete {
			return map[string]interface{}{"id": "it_1"}
		}
		return map[string]interface{}{"id": "it_1", "name": "t", "type": "delivery", "configs": map[string]interface{}{}, "channels": map[string]interface{}{}}
	}
}

func storedDelivery() map[string]interface{} {
	return map[string]interface{}{
		"id": "it_1", "name": "t", "type": "delivery",
		"configs":  map[string]interface{}{"strategy": "final_attempt", "connections": "*"},
		"channels": map[string]interface{}{"email": map[string]interface{}{}},
	}
}

// Each type's flags reach the API as that type's config fields, in the shapes the
// API's union types expect: a name pattern is a string, IDs are an array.
func TestIssueTriggerCreateConfigsPerType(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    map[string]interface{}
		wantTyp string
	}{
		{
			name:    "delivery with a name pattern",
			args:    []string{"--type", "delivery", "--strategy", "final_attempt", "--connections", "*"},
			want:    map[string]interface{}{"strategy": "final_attempt", "connections": "*"},
			wantTyp: "delivery",
		},
		{
			name:    "delivery with connection IDs",
			args:    []string{"--type", "delivery", "--strategy", "first_attempt", "--connections", "web_1,web_2"},
			want:    map[string]interface{}{"strategy": "first_attempt", "connections": []interface{}{"web_1", "web_2"}},
			wantTyp: "delivery",
		},
		{
			name:    "a lone ID is still an array, because a string is matched against names",
			args:    []string{"--type", "delivery", "--strategy", "first_attempt", "--connections", "web_1"},
			want:    map[string]interface{}{"strategy": "first_attempt", "connections": []interface{}{"web_1"}},
			wantTyp: "delivery",
		},
		{
			name:    "transformation",
			args:    []string{"--type", "transformation", "--log-level", "error", "--transformations", "trs_1"},
			want:    map[string]interface{}{"log_level": "error", "transformations": []interface{}{"trs_1"}},
			wantTyp: "transformation",
		},
		{
			name:    "backpressure sends the delay as a number",
			args:    []string{"--type", "backpressure", "--delay", "600000", "--destinations", "prod-*"},
			want:    map[string]interface{}{"delay": float64(600000), "destinations": "prod-*"},
			wantTyp: "backpressure",
		},
		{
			name: "request with exclusions",
			args: []string{"--type", "request", "--rejection-causes", "*", "--excluded-rejection-causes", "NO_CONNECTION,UNKNOWN", "--sources", "*"},
			want: map[string]interface{}{
				"rejection_causes":          "*",
				"excluded_rejection_causes": []interface{}{"NO_CONNECTION", "UNKNOWN"},
				"sources":                   "*",
			},
			wantTyp: "request",
		},
		{
			name:    "request with a list of causes",
			args:    []string{"--type", "request", "--rejection-causes", "VERIFICATION_FAILED,NO_CONNECTION", "--sources", "src_1"},
			want:    map[string]interface{}{"rejection_causes": []interface{}{"VERIFICATION_FAILED", "NO_CONNECTION"}, "sources": []interface{}{"src_1"}},
			wantTyp: "request",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"issue-trigger", "create", "--email"}, tt.args...)
			requests, err := runGatewayAgainstStub(t, triggerStub(nil, nil, nil), args...)
			require.NoError(t, err)

			post := findRequest(t, requests, http.MethodPost, issueTriggersPath)
			assert.Equal(t, tt.wantTyp, post.Body["type"])
			assert.Equal(t, tt.want, post.Body["configs"])
		})
	}
}

// Every channel's flags map to the channel's own object, and only the channels
// asked for are sent.
func TestIssueTriggerCreateChannels(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want map[string]interface{}
	}{
		{"email", []string{"--email"}, map[string]interface{}{"email": map[string]interface{}{}}},
		{"email members imply email", []string{"--email-members", "a@x.com,b@x.com"},
			map[string]interface{}{"email": map[string]interface{}{"member_emails": []interface{}{"a@x.com", "b@x.com"}}}},
		{"slack", []string{"--slack-channel", "#alerts"},
			map[string]interface{}{"slack": map[string]interface{}{"channel_name": "#alerts"}}},
		{"microsoft teams", []string{"--teams-channel", "ops"},
			map[string]interface{}{"microsoft_teams": map[string]interface{}{"channel_name": "ops"}}},
		{"discord", []string{"--discord-channel-name", "alerts", "--discord-channel-id", "123"},
			map[string]interface{}{"discord": map[string]interface{}{"channel_name": "alerts", "channel_id": "123"}}},
		{"pagerduty and opsgenie", []string{"--pagerduty", "--opsgenie"},
			map[string]interface{}{"pagerduty": map[string]interface{}{}, "opsgenie": map[string]interface{}{}}},
		{"better uptime", []string{"--betteruptime-policy-id", "p1", "--betteruptime-policy-name", "Primary"},
			map[string]interface{}{"betteruptime": map[string]interface{}{"escalation_policy_id": "p1", "escalation_policy_name": "Primary"}}},
		{"incident.io bare", []string{"--incidentio"}, map[string]interface{}{"incidentio": map[string]interface{}{}}},
		{"incident.io severity implies the channel", []string{"--incidentio-severity-id", "s1", "--incidentio-severity-name", "Major"},
			map[string]interface{}{"incidentio": map[string]interface{}{"severity_id": "s1", "severity_name": "Major"}}},
		{"sentry", []string{"--sentry-project-id", "9", "--sentry-project-slug", "web"},
			map[string]interface{}{"sentry": map[string]interface{}{"project_id": "9", "project_slug": "web"}}},
		{"two channels at once", []string{"--email", "--slack-channel", "#a"},
			map[string]interface{}{"email": map[string]interface{}{}, "slack": map[string]interface{}{"channel_name": "#a"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"issue-trigger", "create", "--type", "delivery", "--strategy", "final_attempt", "--connections", "*"}, tt.args...)
			requests, err := runGatewayAgainstStub(t, triggerStub(nil, nil, nil), args...)
			require.NoError(t, err)

			post := findRequest(t, requests, http.MethodPost, issueTriggersPath)
			assert.Equal(t, tt.want, post.Body["channels"])
		})
	}
}

func TestIssueTriggerCreateRejectsBadFlags(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"flag of another type", []string{"--type", "transformation", "--strategy", "final_attempt", "--email"}, "--strategy applies to delivery"},
		{"unknown type", []string{"--type", "nope", "--email"}, "invalid --type"},
		{"mixed IDs and a pattern", []string{"--type", "delivery", "--connections", "web_1,prod-*", "--email"}, "mixes the two"},
		{"discord needs both", []string{"--type", "delivery", "--discord-channel-name", "a", "--email"}, "must be given together"},
		{"sentry needs a project id", []string{"--type", "delivery", "--sentry-project-slug", "web"}, "--sentry-project-id is required"},
		{"empty selector", []string{"--type", "delivery", "--connections", "", "--email"}, "--connections was empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests, err := runGatewayAgainstStub(t, triggerStub(nil, nil, nil), append([]string{"issue-trigger", "create"}, tt.args...)...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.Empty(t, requests, "an invalid command line must not reach the API")
		})
	}
}

// Update merges config flags over the stored configs: the API replaces configs as
// a whole and requires every field, so --strategy alone would otherwise drop
// connections.
func TestIssueTriggerUpdateMergesConfigs(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, triggerStub(storedDelivery(), nil, nil),
		"issue-trigger", "update", "it_1", "--strategy", "first_attempt")
	require.NoError(t, err)

	put := findRequest(t, requests, http.MethodPut, issueTriggersPath+"/it_1")
	assert.Equal(t, map[string]interface{}{"strategy": "first_attempt", "connections": "*"}, put.Body["configs"])
	assert.NotContains(t, put.Body, "channels", "channels the user did not mention must not be sent")
	assert.NotContains(t, put.Body, "name")
}

// A flag for another type is judged against the stored type, since update has no --type.
func TestIssueTriggerUpdateChecksFlagsAgainstStoredType(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, triggerStub(storedDelivery(), nil, nil),
		"issue-trigger", "update", "it_1", "--delay", "60000")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--delay applies to backpressure issue triggers, not delivery")
	for _, r := range requests {
		assert.NotEqual(t, http.MethodPut, r.Method, "no update may be sent")
	}
}

func TestIssueTriggerUpdateChannelsReplace(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, triggerStub(storedDelivery(), nil, nil),
		"issue-trigger", "update", "it_1", "--slack-channel", "#ops")
	require.NoError(t, err)

	put := findRequest(t, requests, http.MethodPut, issueTriggersPath+"/it_1")
	assert.Equal(t, map[string]interface{}{"slack": map[string]interface{}{"channel_name": "#ops"}}, put.Body["channels"])
	assert.NotContains(t, put.Body, "configs", "no config flag was set, so the stored configs are left alone")
}

func TestIssueTriggerUpdateWithNoFlagsFails(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, triggerStub(storedDelivery(), nil, nil), "issue-trigger", "update", "it_1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no updates specified")
	for _, r := range requests {
		assert.NotEqual(t, http.MethodPut, r.Method)
	}
}

// A name that is not an ID is looked up by name, and the name must match exactly.
func TestIssueTriggerResolvesByName(t *testing.T) {
	var queries []url.Values
	models := []interface{}{map[string]interface{}{"id": "it_9", "name": "prod"}}
	requests, err := runGatewayAgainstStub(t, triggerStub(storedDelivery(), models, &queries), "issue-trigger", "disable", "prod")
	require.NoError(t, err)

	require.Len(t, queries, 1)
	assert.Equal(t, "prod", queries[0].Get("name"))
	findRequest(t, requests, http.MethodPut, issueTriggersPath+"/it_9/disable")
}

// A trigger listed under a different name is not the one asked for.
func TestIssueTriggerNameLookupIsExact(t *testing.T) {
	models := []interface{}{map[string]interface{}{"id": "it_9", "name": "prod-2"}}
	requests, err := runGatewayAgainstStub(t, triggerStub(nil, models, nil), "issue-trigger", "delete", "prod", "--force")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no issue trigger found")
	for _, r := range requests {
		assert.NotEqual(t, http.MethodDelete, r.Method)
	}
}

func TestIssueTriggerUpsertSendsNameTypeAndChannels(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, triggerStub(nil, nil, nil),
		"issue-trigger", "upsert", "prod-delivery", "--type", "delivery", "--strategy", "final_attempt", "--connections", "*", "--pagerduty")
	require.NoError(t, err)

	put := findRequest(t, requests, http.MethodPut, issueTriggersPath)
	assert.Equal(t, "prod-delivery", put.Body["name"])
	assert.Equal(t, "delivery", put.Body["type"])
	assert.Equal(t, map[string]interface{}{"pagerduty": map[string]interface{}{}}, put.Body["channels"])
}

func TestIssueTriggerUpsertRequiresAChannel(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, triggerStub(nil, nil, nil),
		"issue-trigger", "upsert", "x", "--type", "delivery", "--strategy", "final_attempt", "--connections", "*")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one channel flag")
	assert.Empty(t, requests)
}

func TestIssueTriggerUpsertDryRunSendsNothing(t *testing.T) {
	var queries []url.Values
	models := []interface{}{map[string]interface{}{"id": "it_9", "name": "x"}}
	requests, err := runGatewayAgainstStub(t, triggerStub(nil, models, &queries),
		"issue-trigger", "upsert", "x", "--type", "delivery", "--email", "--dry-run")
	require.NoError(t, err)
	for _, r := range requests {
		assert.Equal(t, http.MethodGet, r.Method, "a dry run may only read")
	}
	assert.Equal(t, "x", queries[0].Get("name"))
}

// The list filters reach the query; --disabled is sent only when set.
func TestIssueTriggerListFilters(t *testing.T) {
	var queries []url.Values
	_, err := runGatewayAgainstStub(t, triggerStub(nil, nil, &queries),
		"issue-trigger", "list", "--type", "backpressure", "--name", "n", "--disabled", "--limit", "5", "--order-by", "type", "--dir", "asc")
	require.NoError(t, err)
	_, err = runGatewayAgainstStub(t, triggerStub(nil, nil, &queries), "issue-trigger", "list")
	require.NoError(t, err)

	require.Len(t, queries, 2)
	q := queries[0]
	assert.Equal(t, "backpressure", q.Get("type"))
	assert.Equal(t, "n", q.Get("name"))
	assert.Equal(t, "true", q.Get("disabled_at[any]"))
	assert.Equal(t, "5", q.Get("limit"))
	assert.Equal(t, "type", q.Get("order_by"))
	assert.Equal(t, "asc", q.Get("dir"))

	assert.NotContains(t, queries[1], "disabled_at[any]", "without --disabled the filter must not be sent")
	assert.NotContains(t, queries[1], "type")
}

func TestIssueTriggerListRejectsUnknownType(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, triggerStub(nil, nil, nil), "issue-trigger", "list", "--type", "nope")
	require.Error(t, err)
	assert.Empty(t, requests)
}

func TestIssueTriggerListJSONOutput(t *testing.T) {
	models := []interface{}{map[string]interface{}{"id": "it_1", "name": "t", "type": "delivery"}}
	var out string
	out = captureStdout(t, func() {
		_, err := runGatewayAgainstStub(t, triggerStub(nil, models, nil), "issue-trigger", "list", "--output", "json")
		require.NoError(t, err)
	})
	var parsed struct {
		Models     []map[string]interface{} `json:"models"`
		Pagination map[string]interface{}   `json:"pagination"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &parsed), out)
	require.Len(t, parsed.Models, 1)
	assert.Equal(t, "it_1", parsed.Models[0]["id"])
	assert.Contains(t, parsed.Pagination, "limit")
}

func TestIssueTriggerGetJSONOutput(t *testing.T) {
	out := captureStdout(t, func() {
		_, err := runGatewayAgainstStub(t, triggerStub(storedDelivery(), nil, nil), "issue-trigger", "get", "it_1", "--output", "json")
		require.NoError(t, err)
	})
	var parsed map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(out), &parsed), out)
	assert.Equal(t, "delivery", parsed["type"])
	assert.Equal(t, map[string]interface{}{"strategy": "final_attempt", "connections": "*"}, parsed["configs"])
}

// Delete asks first. Without a terminal and without --force it must fail and not
// delete: a CI job that confirmed nothing may not exit 0.
func TestIssueTriggerDeleteWithoutTerminalRefuses(t *testing.T) {
	orig := stdinIsTerminal
	t.Cleanup(func() { stdinIsTerminal = orig })
	stdinIsTerminal = func() bool { return false }

	requests, err := runGatewayAgainstStub(t, triggerStub(storedDelivery(), nil, nil), "issue-trigger", "delete", "it_1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--force")
	for _, r := range requests {
		assert.NotEqual(t, http.MethodDelete, r.Method, "nothing may be deleted without confirmation")
	}
}

func TestIssueTriggerDeleteForceSkipsTheTerminalCheck(t *testing.T) {
	orig := stdinIsTerminal
	t.Cleanup(func() { stdinIsTerminal = orig })
	stdinIsTerminal = func() bool { return false }

	requests, err := runGatewayAgainstStub(t, triggerStub(storedDelivery(), nil, nil), "issue-trigger", "delete", "it_1", "--force")
	require.NoError(t, err)
	findRequest(t, requests, http.MethodDelete, issueTriggersPath+"/it_1")
}

func TestIssueTriggerDeleteJSONOutput(t *testing.T) {
	out := captureStdout(t, func() {
		_, err := runGatewayAgainstStub(t, triggerStub(storedDelivery(), nil, nil), "issue-trigger", "delete", "it_1", "--force", "--output", "json")
		require.NoError(t, err)
	})
	var parsed map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(out), &parsed), out)
	assert.Equal(t, "it_1", parsed["id"])
}

func TestIssueTriggerEnableDisableHitTheirEndpoints(t *testing.T) {
	for _, verb := range []string{"enable", "disable"} {
		t.Run(verb, func(t *testing.T) {
			requests, err := runGatewayAgainstStub(t, triggerStub(storedDelivery(), nil, nil), "issue-trigger", verb, "it_1")
			require.NoError(t, err)
			findRequest(t, requests, http.MethodPut, issueTriggersPath+"/it_1/"+verb)
		})
	}
}

func TestIssueTriggerEnableJSONOutput(t *testing.T) {
	out := captureStdout(t, func() {
		_, err := runGatewayAgainstStub(t, triggerStub(storedDelivery(), nil, nil), "issue-trigger", "enable", "it_1", "--output", "json")
		require.NoError(t, err)
	})
	var parsed map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(out), &parsed), out)
	assert.Equal(t, "it_1", parsed["id"])
}

// The command tree: group has all eight verbs and the plural alias.
func TestIssueTriggerCommandTree(t *testing.T) {
	c := newIssueTriggerCmd().cmd
	var names []string
	for _, sub := range c.Commands() {
		names = append(names, strings.Fields(sub.Use)[0])
	}
	assert.ElementsMatch(t, []string{"list", "get", "create", "upsert", "update", "delete", "enable", "disable"}, names)
	assert.Contains(t, c.Aliases, "issue-triggers")
}

// Compile-time guard that the helper keeps the cobra type it was written for.
var _ = (*cobra.Command)(nil)

// A prefix alone does not make an ID: "web_*" is a name pattern and must reach the
// API as a string, because an array would be matched against IDs and match nothing.
// Real IDs, and lists of them, still become arrays.
func TestIssueTriggerSelectorPatternsAndIDs(t *testing.T) {
	tests := []struct {
		raw     string
		want    interface{}
		wantErr bool
	}{
		{raw: "web_*", want: "web_*"},
		{raw: "src_*", want: "src_*"},
		{raw: "!web_*", want: "!web_*"},
		{raw: "*", want: "*"},
		{raw: "web_prod-*", want: "web_prod-*"},
		{raw: "web_abc123", want: []string{"web_abc123"}},
		{raw: "web_abc123, conn_XyZ9", want: []string{"web_abc123", "conn_XyZ9"}},
		{raw: "web_abc123,web_*", wantErr: true},
		{raw: "web_", want: "web_"},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := parseIssueTriggerSelector("--connections", tt.raw, "web_", "conn_")
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestIssueTriggerCreateSendsPrefixedWildcardAsPattern(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, triggerStub(nil, nil, nil),
		"issue-trigger", "create", "--email", "--type", "request", "--rejection-causes", "*", "--sources", "src_*")
	require.NoError(t, err)
	post := findRequest(t, requests, http.MethodPost, issueTriggersPath)
	assert.Equal(t, map[string]interface{}{"rejection_causes": "*", "sources": "src_*"}, post.Body["configs"])
}

func storedRequestWithExclusions() map[string]interface{} {
	return map[string]interface{}{
		"id": "it_2", "name": "r", "type": "request",
		"configs": map[string]interface{}{
			"rejection_causes":          "*",
			"excluded_rejection_causes": []interface{}{"NO_CONNECTION"},
			"sources":                   "*",
		},
		"channels": map[string]interface{}{"email": map[string]interface{}{}},
	}
}

// The API accepts exclusions only with rejection_causes "*", so changing the causes
// to a list must not carry the stored exclusions into the update.
func TestIssueTriggerUpdateListOfCausesDropsStoredExclusions(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, triggerStub(storedRequestWithExclusions(), nil, nil),
		"issue-trigger", "update", "it_2", "--rejection-causes", "VERIFICATION_FAILED,NO_CONNECTION")
	require.NoError(t, err)
	put := findRequest(t, requests, http.MethodPut, issueTriggersPath+"/it_2")
	assert.Equal(t, map[string]interface{}{
		"rejection_causes": []interface{}{"VERIFICATION_FAILED", "NO_CONNECTION"},
		"sources":          "*",
	}, put.Body["configs"])
}

// Control: an unrelated change keeps the exclusions, and "*" keeps them too.
func TestIssueTriggerUpdateKeepsExclusionsWhenCausesStayWildcard(t *testing.T) {
	for _, args := range [][]string{{"--sources", "src_abc"}, {"--rejection-causes", "*"}} {
		requests, err := runGatewayAgainstStub(t, triggerStub(storedRequestWithExclusions(), nil, nil),
			append([]string{"issue-trigger", "update", "it_2"}, args...)...)
		require.NoError(t, err)
		put := findRequest(t, requests, http.MethodPut, issueTriggersPath+"/it_2")
		cfg := put.Body["configs"].(map[string]interface{})
		assert.Equal(t, []interface{}{"NO_CONNECTION"}, cfg["excluded_rejection_causes"], "%v", args)
	}
}

// An empty --excluded-rejection-causes is the way to clear the exclusions.
func TestIssueTriggerUpdateEmptyExclusionsClearsThem(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, triggerStub(storedRequestWithExclusions(), nil, nil),
		"issue-trigger", "update", "it_2", "--excluded-rejection-causes", "")
	require.NoError(t, err)
	put := findRequest(t, requests, http.MethodPut, issueTriggersPath+"/it_2")
	assert.Equal(t, map[string]interface{}{"rejection_causes": "*", "sources": "*"}, put.Body["configs"])
}

// Exclusions with a list of causes in one command contradict each other.
func TestIssueTriggerUpdateRefusesExclusionsWithListOfCauses(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, triggerStub(storedRequestWithExclusions(), nil, nil),
		"issue-trigger", "update", "it_2", "--rejection-causes", "NO_CONNECTION", "--excluded-rejection-causes", "UNKNOWN")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requires --rejection-causes '*'")
	for _, r := range requests {
		assert.NotEqual(t, http.MethodPut, r.Method)
	}
}

// Create and upsert still refuse other empty flags, and an empty exclusion list on
// create sends no exclusions at all.
func TestIssueTriggerCreateEmptyExclusionsAreOmitted(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, triggerStub(nil, nil, nil),
		"issue-trigger", "create", "--email", "--type", "request", "--rejection-causes", "*", "--sources", "*", "--excluded-rejection-causes", "")
	require.NoError(t, err)
	post := findRequest(t, requests, http.MethodPost, issueTriggersPath)
	assert.Equal(t, map[string]interface{}{"rejection_causes": "*", "sources": "*"}, post.Body["configs"])
}

// The name filter is not trusted: a dry run must not report a trigger with a
// different name as the one that would be updated.
func TestIssueTriggerUpsertDryRunChecksTheNameExactly(t *testing.T) {
	models := []interface{}{map[string]interface{}{"id": "it_9", "name": "x-2"}}
	var out string
	var err error
	out = captureStdout(t, func() {
		_, err = runGatewayAgainstStub(t, triggerStub(nil, models, nil),
			"issue-trigger", "upsert", "x", "--type", "delivery", "--email", "--dry-run")
	})
	require.NoError(t, err)
	assert.Contains(t, out, "Dry Run: CREATE")
	assert.NotContains(t, out, "it_9")
}

// Under --output json stdout is one JSON document and nothing else.
func TestIssueTriggerUpsertDryRunJSONOutput(t *testing.T) {
	for _, tt := range []struct {
		name   string
		models []interface{}
		action string
		id     interface{}
	}{
		{"create", nil, "create", nil},
		{"update", []interface{}{map[string]interface{}{"id": "it_9", "name": "x"}}, "update", "it_9"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var err error
			out := captureStdout(t, func() {
				_, err = runGatewayAgainstStub(t, triggerStub(nil, tt.models, nil),
					"issue-trigger", "upsert", "x", "--type", "delivery", "--email", "--dry-run", "--output", "json")
			})
			require.NoError(t, err)
			var got map[string]interface{}
			require.NoError(t, json.Unmarshal([]byte(out), &got), "stdout must be only JSON: %q", out)
			assert.Equal(t, true, got["dry_run"])
			assert.Equal(t, tt.action, got["action"])
			assert.Equal(t, tt.id, got["id"])
			assert.Equal(t, "x", got["name"])
		})
	}
}
