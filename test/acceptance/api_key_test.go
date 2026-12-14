//go:build api_key

package acceptance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The api-key and organization commands, against the live API, with the
// user-associated testing key (HOOKDECK_CLI_TESTING_CLI_KEY). That key's user
// is an admin of the test-only organization, which these routes require; the
// project-scoped keys `hookdeck ci` mints get a 401 from them.
//
// create and roll print a new secret, and this repository's CI logs are
// public. So these tests never pass CLI output to RunExpectSuccess or RunJSON,
// whose failure messages include stdout: runAPIKeyJSON redacts it first, and
// no assertion compares a secret's value. Every key created is deleted again,
// by ID and then by label in t.Cleanup, so a failed run leaves none behind.

// apiKeyResult is the part of the CLI's API key JSON these tests read.
type apiKeyResult struct {
	ID     string                     `json:"id"`
	Label  string                     `json:"label"`
	Key    string                     `json:"key"`
	TeamID string                     `json:"team_id"`
	Scopes []string                   `json:"scopes"`
	Grants map[string]json.RawMessage `json:"grants"`
}

var (
	secretField = regexp.MustCompile(`("key"\s*:\s*")[^"]*(")`)
	longToken   = regexp.MustCompile(`[A-Za-z0-9_]{24,}`)
)

// redactSecrets hides secret values in CLI output, both the "key" field of
// JSON output and anything token-shaped in human output, before a test prints it.
func redactSecrets(s string) string {
	s = secretField.ReplaceAllString(s, "${1}[redacted]${2}")
	return longToken.ReplaceAllString(s, "[long-token]")
}

// newAPIKeyRunner signs in with the user-associated testing key, in a config
// file of the test's own. NewCLIRunnerWithKey would write the shared slice
// config, or with no slice set, the developer's own config.
func newAPIKeyRunner(t *testing.T) *CLIRunner {
	t.Helper()
	cliKey := os.Getenv("HOOKDECK_CLI_TESTING_CLI_KEY")
	if cliKey == "" {
		t.Skip("HOOKDECK_CLI_TESTING_CLI_KEY must be set: the API key routes need an organization admin's key, and the project-scoped keys from hookdeck ci can't call them")
	}
	projectRoot, err := filepath.Abs("../..")
	require.NoError(t, err)
	r := &CLIRunner{
		t:           t,
		apiKey:      cliKey,
		projectRoot: projectRoot,
		configPath:  filepath.Join(t.TempDir(), "config.toml"),
	}
	_, _, err = r.Run("login", "--cli-key", cliKey)
	require.NoError(t, err, "login with HOOKDECK_CLI_TESTING_CLI_KEY failed")
	return r
}

// runAPIKeyJSON runs a command with --output json and decodes stdout into v,
// failing the test with the output redacted.
func runAPIKeyJSON(t *testing.T, r *CLIRunner, v interface{}, args ...string) {
	t.Helper()
	stdout, stderr, err := r.Run(append(args, "--output", "json")...)
	require.NoError(t, err, "hookdeck %s failed\nstdout: %s\nstderr: %s",
		strings.Join(args, " "), redactSecrets(stdout), redactSecrets(stderr))
	require.NoError(t, json.Unmarshal([]byte(stdout), v),
		"hookdeck %s printed output that isn't JSON: %s", strings.Join(args, " "), redactSecrets(stdout))
}

func listAPIKeys(t *testing.T, r *CLIRunner) []apiKeyResult {
	t.Helper()
	var keys []apiKeyResult
	runAPIKeyJSON(t, r, &keys, "api-key", "list")
	return keys
}

func findAPIKey(keys []apiKeyResult, id string) (apiKeyResult, bool) {
	for _, k := range keys {
		if k.ID == id {
			return k, true
		}
	}
	return apiKeyResult{}, false
}

// deleteAPIKeysLabelled deletes every key whose label starts with prefix, so a
// test that fails part-way leaves no key in the organization.
func deleteAPIKeysLabelled(t *testing.T, r *CLIRunner, prefix string) {
	t.Helper()
	stdout, _, err := r.Run("api-key", "list", "--output", "json")
	if err != nil {
		t.Logf("cleanup: couldn't list API keys to delete those labelled %q", prefix)
		return
	}
	var keys []apiKeyResult
	if json.Unmarshal([]byte(stdout), &keys) != nil {
		return
	}
	for _, k := range keys {
		if strings.HasPrefix(k.Label, prefix) {
			if _, _, err := r.Run("api-key", "delete", k.ID, "--force"); err != nil {
				t.Logf("cleanup: couldn't delete API key %s (%s)", k.ID, k.Label)
			}
		}
	}
}

// firstProjectID returns the ID of a project the testing key can reach.
func firstProjectID(t *testing.T, r *CLIRunner) string {
	t.Helper()
	var projects []struct {
		ID string `json:"id"`
	}
	stdout, _, err := r.Run("project", "list", "--output", "json")
	require.NoError(t, err, "project list failed")
	require.NoError(t, json.Unmarshal([]byte(stdout), &projects), "project list printed output that isn't JSON")
	require.NotEmpty(t, projects, "the testing key reaches no project")
	return projects[0].ID
}

func TestAPIKeyProjectKeyLifecycle(t *testing.T) {
	r := newAPIKeyRunner(t)
	project := firstProjectID(t, r)
	label := "cli-acc-apikey-" + generateTimestamp()
	t.Cleanup(func() { deleteAPIKeysLabelled(t, r, label) })

	var created apiKeyResult
	runAPIKeyJSON(t, r, &created, "--project", project, "api-key", "create",
		"--type", "project", "--label", label, "--scopes", "gateway.events.read", "--force")
	require.NotEmpty(t, created.ID)
	assert.True(t, created.Key != "", "create should print the new secret")
	assert.Equal(t, label, created.Label)
	assert.Equal(t, project, created.TeamID, "a project key should belong to the project --project named")
	assert.Equal(t, []string{"gateway.events.read"}, created.Scopes)

	listed, ok := findAPIKey(listAPIKeys(t, r), created.ID)
	require.True(t, ok, "api-key list should include the key just created")
	assert.True(t, listed.Key == "", "api-key list must not print a secret")

	var updated apiKeyResult
	runAPIKeyJSON(t, r, &updated, "api-key", "update", created.ID,
		"--scopes", "gateway.events.read,gateway.requests.read")
	assert.ElementsMatch(t, []string{"gateway.events.read", "gateway.requests.read"}, updated.Scopes)
	assert.True(t, updated.Key == "", "api-key update must not print a secret")

	var rolled apiKeyResult
	runAPIKeyJSON(t, r, &rolled, "api-key", "roll", created.ID, "--delay", "0", "--force")
	require.NotEmpty(t, rolled.ID)
	assert.NotEqual(t, created.ID, rolled.ID, "a roll returns a replacement key with its own ID")
	assert.True(t, rolled.Key != "", "roll should print the replacement's secret")
	assert.Equal(t, label, rolled.Label)

	keys := listAPIKeys(t, r)
	_, ok = findAPIKey(keys, rolled.ID)
	assert.True(t, ok, "api-key list should include the replacement key")
	_, ok = findAPIKey(keys, created.ID)
	assert.False(t, ok, "roll --delay 0 should expire the original key at once")

	// Negative control for --force: with no terminal to ask on, roll must refuse
	// and leave the key as it is.
	_, _, err := r.Run("api-key", "roll", rolled.ID)
	assert.Error(t, err, "roll without --force and with no terminal should refuse")
	_, ok = findAPIKey(listAPIKeys(t, r), rolled.ID)
	assert.True(t, ok, "a refused roll must leave the key in place")

	_, _, err = r.Run("api-key", "delete", rolled.ID, "--force")
	require.NoError(t, err, "api-key delete failed")
	_, ok = findAPIKey(listAPIKeys(t, r), rolled.ID)
	assert.False(t, ok, "api-key list should not include a deleted key")
}

func TestAPIKeyOrganizationKeyGrants(t *testing.T) {
	r := newAPIKeyRunner(t)
	project := firstProjectID(t, r)
	label := "cli-acc-apikey-org-" + generateTimestamp()
	t.Cleanup(func() { deleteAPIKeysLabelled(t, r, label) })

	var created apiKeyResult
	runAPIKeyJSON(t, r, &created, "api-key", "create", "--type", "organization",
		"--label", label, "--scopes", "gateway.events.read", "--grants", project, "--force")
	require.NotEmpty(t, created.ID)
	assert.True(t, created.Key != "", "create should print the new secret")
	assert.Empty(t, created.TeamID, "an organization key has no project of its own")
	grants := make([]string, 0, len(created.Grants))
	for id := range created.Grants {
		grants = append(grants, id)
	}
	assert.Equal(t, []string{project}, grants, "--grants should limit the key to the one project named")

	var updated apiKeyResult
	runAPIKeyJSON(t, r, &updated, "api-key", "update", created.ID, "--all-projects")
	assert.Empty(t, updated.Grants, "--all-projects should remove the project limit")

	_, _, err := r.Run("api-key", "delete", created.ID, "--force")
	require.NoError(t, err, "api-key delete failed")
}

// --project must refuse a project the key can't find, rather than fall back
// to the selected project: a negative control for the lookup the other tests
// rely on.
func TestAPIKeyCreateUnknownProjectRefused(t *testing.T) {
	r := newAPIKeyRunner(t)
	label := "cli-acc-apikey-badproject-" + generateTimestamp()
	t.Cleanup(func() { deleteAPIKeysLabelled(t, r, label) })

	stdout, stderr, err := r.Run("--project", "no-such-project-"+generateTimestamp(), "api-key", "create",
		"--type", "project", "--label", label, "--scopes", "gateway.events.read", "--force")
	require.Error(t, err, "create with an unknown --project should fail\nstdout: %s", redactSecrets(stdout))
	assert.Contains(t, stdout+stderr, "no-such-project-", "the error should name the project it couldn't find")

	for _, k := range listAPIKeys(t, r) {
		assert.False(t, strings.HasPrefix(k.Label, label), "no key should be created when --project is refused")
	}
}

func TestOrganizationGet(t *testing.T) {
	r := newAPIKeyRunner(t)
	var org struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	runAPIKeyJSON(t, r, &org, "organization", "get")
	assert.True(t, strings.HasPrefix(org.ID, "org_"), "organization ID should start with org_, got %q", org.ID)
	assert.NotEmpty(t, org.Name)
}
