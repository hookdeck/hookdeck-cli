//go:build issue_trigger

package acceptance

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Issue triggers live in the test project beside any left over from other runs,
// so every name is unique and every list assertion filters by that name. Each
// test deletes what it creates (the runner's sweep also catches a trigger left
// behind by a failing assertion; see resource_cleanup.go).

type issueTriggerJSON struct {
	ID         string                 `json:"id"`
	Name       *string                `json:"name"`
	Type       string                 `json:"type"`
	Configs    map[string]interface{} `json:"configs"`
	Channels   map[string]interface{} `json:"channels"`
	DisabledAt *string                `json:"disabled_at"`
}

func uniqueTriggerName(prefix string) string {
	return fmt.Sprintf("it-%s-%s", prefix, generateTimestamp())
}

func deleteIssueTrigger(t *testing.T, cli *CLIRunner, id string) {
	t.Helper()
	stdout, stderr, err := cli.Run("gateway", "issue-trigger", "delete", id, "--force")
	if err != nil {
		t.Logf("Warning: failed to delete issue trigger %s: %v\nstdout: %s\nstderr: %s", id, err, stdout, stderr)
	}
}

// createIssueTrigger creates a trigger with --output json and registers its cleanup.
func createIssueTrigger(t *testing.T, cli *CLIRunner, args ...string) issueTriggerJSON {
	t.Helper()
	var trig issueTriggerJSON
	err := cli.RunJSON(&trig, append([]string{"gateway", "issue-trigger", "create"}, args...)...)
	require.NoError(t, err)
	require.NotEmpty(t, trig.ID)
	t.Cleanup(func() { deleteIssueTrigger(t, cli, trig.ID) })
	return trig
}

func getIssueTrigger(t *testing.T, cli *CLIRunner, idOrName string) issueTriggerJSON {
	t.Helper()
	var trig issueTriggerJSON
	require.NoError(t, cli.RunJSON(&trig, "gateway", "issue-trigger", "get", idOrName))
	return trig
}

func TestIssueTriggerHelp(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	stdout := cli.RunExpectSuccess("gateway", "issue-triggers", "--help")
	for _, verb := range []string{"list", "get", "create", "upsert", "update", "delete", "enable", "disable"} {
		assert.Contains(t, stdout, verb)
	}
}

// Each type is created from flags and read back from the API: a success message
// would not show that the flags reached the right config fields.
func TestIssueTriggerCreateEachTypeReadBack(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)

	cases := []struct {
		typ         string
		args        []string
		wantConfigs map[string]interface{}
	}{
		{"delivery", []string{"--strategy", "first_attempt", "--connections", "*"},
			map[string]interface{}{"strategy": "first_attempt", "connections": "*"}},
		{"transformation", []string{"--log-level", "error", "--transformations", "*"},
			map[string]interface{}{"log_level": "error", "transformations": "*"}},
		{"backpressure", []string{"--delay", "120000", "--destinations", "*"},
			map[string]interface{}{"delay": float64(120000), "destinations": "*"}},
		{"request", []string{"--rejection-causes", "*", "--excluded-rejection-causes", "NO_CONNECTION,UNKNOWN", "--sources", "*"},
			map[string]interface{}{"rejection_causes": "*", "excluded_rejection_causes": []interface{}{"NO_CONNECTION", "UNKNOWN"}, "sources": "*"}},
	}
	for _, tc := range cases {
		t.Run(tc.typ, func(t *testing.T) {
			name := uniqueTriggerName(tc.typ)
			created := createIssueTrigger(t, cli, append([]string{"--name", name, "--type", tc.typ, "--email"}, tc.args...)...)

			got := getIssueTrigger(t, cli, created.ID)
			assert.Equal(t, tc.typ, got.Type)
			require.NotNil(t, got.Name)
			assert.Equal(t, name, *got.Name)
			assert.Equal(t, tc.wantConfigs, got.Configs)
			assert.Contains(t, got.Channels, "email")
			assert.Nil(t, got.DisabledAt, "a new trigger is enabled")
		})
	}
}

// The channels that need no connected integration, each read back. Discord and
// Sentry are covered below by the API's own refusal.
func TestIssueTriggerChannelsReadBack(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)

	name := uniqueTriggerName("channels")
	created := createIssueTrigger(t, cli, "--name", name, "--type", "delivery", "--strategy", "final_attempt", "--connections", "*",
		"--email", "--slack-channel", "#alerts", "--teams-channel", "ops", "--pagerduty", "--opsgenie",
		"--betteruptime-policy-id", "pol_1", "--betteruptime-policy-name", "Primary", "--incidentio")

	got := getIssueTrigger(t, cli, created.ID)
	assert.Equal(t, map[string]interface{}{
		"email":           map[string]interface{}{},
		"slack":           map[string]interface{}{"channel_name": "#alerts"},
		"microsoft_teams": map[string]interface{}{"channel_name": "ops"},
		"pagerduty":       map[string]interface{}{},
		"opsgenie":        map[string]interface{}{},
		"betteruptime":    map[string]interface{}{"escalation_policy_id": "pol_1", "escalation_policy_name": "Primary"},
		"incidentio":      map[string]interface{}{},
	}, got.Channels)
}

// Discord and Sentry need a connected integration, so the API refuses them. The
// refusal quotes the values the flags sent, which shows they were mapped.
func TestIssueTriggerIntegrationChannelsReachTheAPI(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	base := []string{"gateway", "issue-trigger", "create", "--type", "delivery", "--strategy", "final_attempt", "--connections", "*"}

	stdout, stderr, err := cli.Run(append(base, "--discord-channel-name", "alerts", "--discord-channel-id", "chan-987")...)
	require.Error(t, err)
	assert.Contains(t, stdout+stderr, "Connect Discord")
	assert.Contains(t, stdout+stderr, "chan-987")

	stdout, stderr, err = cli.Run(append(base, "--sentry-project-id", "proj-654")...)
	require.Error(t, err)
	assert.Contains(t, stdout+stderr, "Connect Sentry")
	assert.Contains(t, stdout+stderr, "proj-654")
}

func TestIssueTriggerCreateRejectsAFlagOfAnotherType(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	stdout, stderr, err := cli.Run("gateway", "issue-trigger", "create", "--type", "transformation", "--strategy", "final_attempt", "--email")
	require.Error(t, err)
	assert.Contains(t, stdout+stderr, "--strategy applies to delivery")
}

func TestIssueTriggerUpdateMergesAndReadsBack(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	name := uniqueTriggerName("upd")
	created := createIssueTrigger(t, cli, "--name", name, "--type", "backpressure", "--delay", "60000", "--destinations", "*", "--email")

	// Change only the delay: destinations must survive the merge.
	var updated issueTriggerJSON
	require.NoError(t, cli.RunJSON(&updated, "gateway", "issue-trigger", "update", name, "--delay", "300000"))
	assert.Equal(t, created.ID, updated.ID)

	got := getIssueTrigger(t, cli, created.ID)
	assert.Equal(t, map[string]interface{}{"delay": float64(300000), "destinations": "*"}, got.Configs)
	assert.Contains(t, got.Channels, "email", "channels were not mentioned and must be untouched")

	// Channels replace.
	require.NoError(t, cli.RunJSON(&updated, "gateway", "issue-trigger", "update", created.ID, "--pagerduty"))
	got = getIssueTrigger(t, cli, created.ID)
	assert.Equal(t, map[string]interface{}{"pagerduty": map[string]interface{}{}}, got.Channels)
	assert.Equal(t, float64(300000), got.Configs["delay"], "configs were not mentioned and must be untouched")

	// Rename.
	newName := uniqueTriggerName("renamed")
	require.NoError(t, cli.RunJSON(&updated, "gateway", "issue-trigger", "update", created.ID, "--name", newName))
	got = getIssueTrigger(t, cli, newName)
	assert.Equal(t, created.ID, got.ID, "get by the new name finds the same trigger")
}

func TestIssueTriggerUpdateWithNoFlagsFails(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	created := createIssueTrigger(t, cli, "--type", "delivery", "--strategy", "final_attempt", "--connections", "*", "--email")
	stdout, stderr, err := cli.Run("gateway", "issue-trigger", "update", created.ID)
	require.Error(t, err)
	assert.Contains(t, stdout+stderr, "no updates specified")
}

func TestIssueTriggerEnableDisable(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	created := createIssueTrigger(t, cli, "--name", uniqueTriggerName("toggle"), "--type", "delivery", "--strategy", "final_attempt", "--connections", "*", "--email")

	var trig issueTriggerJSON
	require.NoError(t, cli.RunJSON(&trig, "gateway", "issue-trigger", "disable", created.ID))
	assert.NotNil(t, trig.DisabledAt)
	assert.NotNil(t, getIssueTrigger(t, cli, created.ID).DisabledAt)

	require.NoError(t, cli.RunJSON(&trig, "gateway", "issue-trigger", "enable", created.ID))
	assert.Nil(t, trig.DisabledAt)
	assert.Nil(t, getIssueTrigger(t, cli, created.ID).DisabledAt)
}

func TestIssueTriggerUpsertCreatesThenUpdates(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	name := uniqueTriggerName("ups")
	args := []string{"gateway", "issue-trigger", "upsert", name, "--type", "delivery", "--connections", "*", "--email"}

	// Dry run first: nothing may be created.
	stdout := cli.RunExpectSuccess(append(args, "--strategy", "first_attempt", "--dry-run")...)
	assert.Contains(t, stdout, "Dry Run: CREATE")
	var listed struct {
		Models []issueTriggerJSON `json:"models"`
	}
	require.NoError(t, cli.RunJSON(&listed, "gateway", "issue-trigger", "list", "--name", name))
	require.Empty(t, listed.Models, "a dry run must not create the trigger")

	var first issueTriggerJSON
	require.NoError(t, cli.RunJSON(&first, append(args, "--strategy", "first_attempt")...))
	require.NotEmpty(t, first.ID)
	t.Cleanup(func() { deleteIssueTrigger(t, cli, first.ID) })

	stdout = cli.RunExpectSuccess(append(args, "--strategy", "final_attempt", "--dry-run")...)
	assert.Contains(t, stdout, "Dry Run: UPDATE")

	var second issueTriggerJSON
	require.NoError(t, cli.RunJSON(&second, append(args, "--strategy", "final_attempt")...))
	assert.Equal(t, first.ID, second.ID, "the same name must update the same trigger")
	assert.Equal(t, "final_attempt", getIssueTrigger(t, cli, first.ID).Configs["strategy"])

	require.NoError(t, cli.RunJSON(&listed, "gateway", "issue-trigger", "list", "--name", name))
	assert.Len(t, listed.Models, 1, "upsert must not create a second trigger")
}

// Every filter is proved with a negative control: the real value returns the
// trigger and a value that matches nothing returns none. The API ignores query
// parameters it does not support, so "no error" would prove nothing.
func TestIssueTriggerListFilters(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	name := uniqueTriggerName("list")
	created := createIssueTrigger(t, cli, "--name", name, "--type", "backpressure", "--delay", "60000", "--destinations", "*", "--email")

	type listing struct {
		Models     []issueTriggerJSON `json:"models"`
		Pagination map[string]interface{}
	}
	ids := func(args ...string) []string {
		var l listing
		require.NoError(t, cli.RunJSON(&l, append([]string{"gateway", "issue-trigger", "list", "--limit", "255"}, args...)...))
		var out []string
		for _, m := range l.Models {
			out = append(out, m.ID)
		}
		return out
	}

	// --name
	assert.Equal(t, []string{created.ID}, ids("--name", name))
	assert.Empty(t, ids("--name", name+"-nope"), "a name that matches nothing must return nothing")

	// --type, narrowed by name so other triggers in the project do not interfere
	assert.Equal(t, []string{created.ID}, ids("--name", name, "--type", "backpressure"))
	assert.Empty(t, ids("--name", name, "--type", "delivery"), "the type filter must exclude a trigger of another type")

	// --disabled: an enabled trigger is excluded, a disabled one included
	assert.Empty(t, ids("--name", name, "--disabled"), "an enabled trigger must not appear under --disabled")
	cli.RunExpectSuccess("gateway", "issue-trigger", "disable", created.ID)
	assert.Equal(t, []string{created.ID}, ids("--name", name, "--disabled"))
	assert.Equal(t, []string{created.ID}, ids("--name", name), "the default listing includes disabled triggers")

	// Text output names the trigger and its state.
	stdout := cli.RunExpectSuccess("gateway", "issue-trigger", "list", "--name", name)
	assert.Contains(t, stdout, created.ID)
	assert.Contains(t, stdout, "disabled")
}

// The three triggers created here are the newest in the project, so with
// --order-by created_at --dir desc they are the head of the list and the
// cursor's behaviour can be asserted without paging through the rest. Paging
// through the whole project is not done on purpose: two triggers left in the
// test project from March share one created_at to the millisecond, and the
// API's cursor repeats a row across a tie (observed: both pages show the same
// trigger), which is the API's behaviour and not what this test is about.
func TestIssueTriggerListPagination(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	prefix := uniqueTriggerName("page")
	var created []string
	for i := 0; i < 3; i++ {
		c := createIssueTrigger(t, cli, "--name", fmt.Sprintf("%s-%d", prefix, i), "--type", "delivery", "--strategy", "final_attempt", "--connections", "*", "--email")
		created = append(created, c.ID)
	}
	newest, middle, oldest := created[2], created[1], created[0]

	type listing struct {
		Models     []issueTriggerJSON `json:"models"`
		Pagination struct {
			Next *string `json:"next"`
		} `json:"pagination"`
	}
	list := func(args ...string) listing {
		var l listing
		require.NoError(t, cli.RunJSON(&l, append([]string{"gateway", "issue-trigger", "list", "--order-by", "created_at"}, args...)...))
		return l
	}
	idsOf := func(l listing) []string {
		var out []string
		for _, m := range l.Models {
			out = append(out, m.ID)
		}
		return out
	}

	first := list("--dir", "desc", "--limit", "2")
	assert.Equal(t, []string{newest, middle}, idsOf(first), "--limit 2 --dir desc must return the two newest triggers, newest first")
	require.NotNil(t, first.Pagination.Next, "more triggers exist, so there must be a next cursor")

	second := list("--dir", "desc", "--limit", "2", "--next", *first.Pagination.Next)
	require.NotEmpty(t, second.Models)
	assert.Equal(t, oldest, second.Models[0].ID, "--next must continue from where the first page ended")
	for _, id := range idsOf(second) {
		assert.NotContains(t, idsOf(first), id, "a trigger must not appear on both pages")
	}

	// Negative control: ascending order starts from the oldest triggers in the
	// project, so none of the three just created is on the first page. If --dir
	// were dropped, this page would equal the descending one.
	asc := list("--dir", "asc", "--limit", "2")
	for _, id := range created {
		assert.NotContains(t, idsOf(asc), id, "--dir asc must not return the newest triggers first")
	}
}

func TestIssueTriggerDeleteRequiresForceWithoutATerminal(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	created := createIssueTrigger(t, cli, "--name", uniqueTriggerName("del"), "--type", "delivery", "--strategy", "final_attempt", "--connections", "*", "--email")

	// The runner has no terminal on stdin, so confirmation cannot be asked.
	stdout, stderr, err := cli.Run("gateway", "issue-trigger", "delete", created.ID)
	require.Error(t, err, "a delete that could not be confirmed must not exit 0")
	assert.Contains(t, stdout+stderr, "--force")
	assert.Equal(t, created.ID, getIssueTrigger(t, cli, created.ID).ID, "the trigger must still exist")

	var deleted struct {
		ID string `json:"id"`
	}
	require.NoError(t, cli.RunJSON(&deleted, "gateway", "issue-trigger", "delete", created.ID, "--force"))
	assert.Equal(t, created.ID, deleted.ID)

	stdout, stderr, err = cli.Run("gateway", "issue-trigger", "get", created.ID)
	require.Error(t, err, "the trigger must be gone")
	assert.Contains(t, strings.ToLower(stdout+stderr), "not found")
}

func TestIssueTriggerGetByName(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	name := uniqueTriggerName("byname")
	created := createIssueTrigger(t, cli, "--name", name, "--type", "delivery", "--strategy", "final_attempt", "--connections", "*", "--email")

	stdout := cli.RunExpectSuccess("gateway", "issue-trigger", "get", name)
	assert.Contains(t, stdout, created.ID)

	var raw map[string]interface{}
	out := cli.RunExpectSuccess("gateway", "issue-trigger", "get", name, "--output", "json")
	require.NoError(t, json.Unmarshal([]byte(out), &raw))
	assert.Equal(t, created.ID, raw["id"])
}

// A prefixed wildcard is a name pattern: read back, it must still be a string,
// not an ID array the API would match against IDs.
func TestIssueTriggerPrefixedWildcardStaysAPattern(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	created := createIssueTrigger(t, cli, "--name", uniqueTriggerName("pat"), "--type", "delivery", "--strategy", "final_attempt", "--connections", "web_*", "--email")
	got := getIssueTrigger(t, cli, created.ID)
	assert.Equal(t, "web_*", got.Configs["connections"])
}

// Changing the causes of a request trigger to a list drops its stored exclusions
// (the API refuses both together), and an empty --excluded-rejection-causes clears them.
func TestIssueTriggerUpdateRequestExclusions(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	created := createIssueTrigger(t, cli, "--name", uniqueTriggerName("excl"), "--type", "request",
		"--rejection-causes", "*", "--excluded-rejection-causes", "NO_CONNECTION", "--sources", "*", "--email")

	var updated issueTriggerJSON
	require.NoError(t, cli.RunJSON(&updated, "gateway", "issue-trigger", "update", created.ID, "--excluded-rejection-causes", ""))
	got := getIssueTrigger(t, cli, created.ID)
	assert.Equal(t, "*", got.Configs["rejection_causes"])
	assert.NotContains(t, got.Configs, "excluded_rejection_causes", "an empty value clears the exclusions")

	require.NoError(t, cli.RunJSON(&updated, "gateway", "issue-trigger", "update", created.ID, "--excluded-rejection-causes", "UNKNOWN"))
	require.NoError(t, cli.RunJSON(&updated, "gateway", "issue-trigger", "update", created.ID, "--rejection-causes", "VERIFICATION_FAILED,NO_CONNECTION"))
	got = getIssueTrigger(t, cli, created.ID)
	assert.Equal(t, []interface{}{"VERIFICATION_FAILED", "NO_CONNECTION"}, got.Configs["rejection_causes"])
	assert.NotContains(t, got.Configs, "excluded_rejection_causes", "switching to a list drops the stored exclusions")
}

// The dry run needs an exact name match and, under --output json, prints only JSON.
func TestIssueTriggerUpsertDryRunJSON(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)
	name := uniqueTriggerName("dry")
	created := createIssueTrigger(t, cli, "--name", name+"-longer", "--type", "delivery", "--strategy", "first_attempt", "--connections", "*", "--email")

	var preview struct {
		DryRun bool   `json:"dry_run"`
		Action string `json:"action"`
		ID     string `json:"id"`
	}
	args := []string{"gateway", "issue-trigger", "upsert", name, "--type", "delivery", "--strategy", "first_attempt", "--connections", "*", "--email", "--dry-run"}
	require.NoError(t, cli.RunJSON(&preview, args...))
	assert.True(t, preview.DryRun)
	assert.Equal(t, "create", preview.Action, "a trigger whose name only starts with the requested one is not a match")
	assert.NotEqual(t, created.ID, preview.ID)
}
