//go:build project

package acceptance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The project create, get, update and delete commands, against the live API,
// with the user-associated testing key (HOOKDECK_CLI_TESTING_CLI_KEY), whose
// user is an admin of the test-only organization. Skipped when it is unset.
//
// Every project a test creates is deleted again in t.Cleanup, by ID, even when
// the test fails part-way; names start with projectTestPrefix so a sweep can
// find anything a killed run left behind
// (hookdeck project list --output json, filter on the prefix).
// https://github.com/hookdeck/hookdeck-cli/issues/362 is why this matters.

const projectTestPrefix = "cli-acc-project-"

// projectResult is the part of the CLI's project JSON these tests read.
type projectResult struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Type           string `json:"type"`
	OrganizationID string `json:"organization_id"`
	Private        bool   `json:"private"`
	Current        bool   `json:"current"`
}

// newProjectRunner signs in with the user-associated testing key, in a config
// file of the test's own. NewCLIRunnerWithKey would write the shared slice
// config, or with no slice set, the developer's own config.
func newProjectRunner(t *testing.T) *CLIRunner {
	t.Helper()
	cliKey := os.Getenv("HOOKDECK_CLI_TESTING_CLI_KEY")
	if cliKey == "" {
		t.Skip("HOOKDECK_CLI_TESTING_CLI_KEY must be set: creating and deleting projects needs an organization admin's key, and the project-scoped keys from hookdeck ci can't")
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

func runProjectJSON(t *testing.T, r *CLIRunner, v interface{}, args ...string) {
	t.Helper()
	stdout, stderr, err := r.Run(append(args, "--output", "json")...)
	require.NoError(t, err, "hookdeck %s failed\nstdout: %s\nstderr: %s", strings.Join(args, " "), stdout, stderr)
	require.NoError(t, json.Unmarshal([]byte(stdout), v),
		"hookdeck %s printed output that isn't JSON: %s", strings.Join(args, " "), stdout)
}

// listedProject is a row of `project list --output json`.
type listedProject struct {
	ID      string `json:"id"`
	Project string `json:"project"`
}

func listProjects(t *testing.T, r *CLIRunner) []listedProject {
	t.Helper()
	var projects []listedProject
	runProjectJSON(t, r, &projects, "project", "list")
	return projects
}

func projectExists(t *testing.T, r *CLIRunner, id string) bool {
	t.Helper()
	for _, p := range listProjects(t, r) {
		if p.ID == id {
			return true
		}
	}
	return false
}

// deleteProjectAfterTest registers the cleanup before anything can fail: it
// deletes the project by ID, then any project still carrying the test's unique
// name, which catches one created whose ID the test never learned (a create
// that succeeded but printed output the test couldn't read). Always the
// testing organization's own projects, never the runner's selected one.
func deleteProjectAfterTest(t *testing.T, r *CLIRunner, name string, ids *[]string) {
	t.Helper()
	t.Cleanup(func() {
		for _, id := range *ids {
			if _, _, err := r.Run("project", "delete", id, "--force"); err != nil && projectExists(t, r, id) {
				t.Errorf("LEAKED PROJECT: could not delete %s (%s); delete it by hand", id, name)
			}
		}
		for _, p := range listProjects(t, r) {
			if p.Project == name {
				if _, _, err := r.Run("project", "delete", p.ID, "--force"); err != nil {
					t.Errorf("LEAKED PROJECT: could not delete %s (%s); delete it by hand", p.ID, name)
				}
			}
		}
	})
}

func TestProjectLifecycle(t *testing.T) {
	r := newProjectRunner(t)
	name := projectTestPrefix + generateTimestamp()
	var ids []string
	deleteProjectAfterTest(t, r, name, &ids)

	var created projectResult
	runProjectJSON(t, r, &created, "project", "create", name, "--type", "event_gateway", "--private")
	require.NotEmpty(t, created.ID)
	ids = append(ids, created.ID)
	assert.Equal(t, name, created.Name)
	assert.Equal(t, "gateway", created.Type)
	assert.True(t, created.Private, "--private should create a private project")
	assert.True(t, strings.HasPrefix(created.OrganizationID, "org_"), "organization_id should start with org_, got %q", created.OrganizationID)
	assert.False(t, created.Current, "create without --use must not change the selected project")

	// Read it back by ID and by name.
	var byID, byName projectResult
	runProjectJSON(t, r, &byID, "project", "get", created.ID)
	assert.Equal(t, name, byID.Name)
	runProjectJSON(t, r, &byName, "project", "get", name)
	assert.Equal(t, created.ID, byName.ID, "get by name should find the same project")

	// A name that matches nothing is refused (negative control for get by name).
	_, _, err := r.Run("project", "get", name+"-nope")
	assert.Error(t, err, "get with an unknown name should fail")

	// Update, then read back: the success message alone isn't evidence.
	renamed := name + "-b"
	var updated projectResult
	runProjectJSON(t, r, &updated, "project", "update", created.ID, "--name", renamed, "--private=false")
	assert.Equal(t, renamed, updated.Name)
	assert.False(t, updated.Private)
	var after projectResult
	runProjectJSON(t, r, &after, "project", "get", created.ID)
	assert.Equal(t, renamed, after.Name, "the rename should be stored")
	assert.False(t, after.Private, "--private=false should make the project public")
	// Only --name was passed: --private must be left as it is.
	runProjectJSON(t, r, &updated, "project", "update", renamed, "--name", name)
	assert.False(t, updated.Private, "an update without --private must not change it")

	// Negative control for the confirmation: no terminal and no --force refuses,
	// and the project is still there.
	_, _, err = r.Run("project", "delete", created.ID)
	assert.Error(t, err, "delete with no terminal and no --force should refuse")
	assert.True(t, projectExists(t, r, created.ID), "a refused delete must leave the project in place")

	// --force deletes, sending the project's name for the CLI-login check.
	_, _, err = r.Run("project", "delete", created.ID, "--force")
	require.NoError(t, err, "project delete --force failed")
	assert.False(t, projectExists(t, r, created.ID), "project list should not include a deleted project")
	_, _, err = r.Run("project", "get", created.ID)
	assert.Error(t, err, "get of a deleted project should fail")
}

func TestProjectCreateOutpost(t *testing.T) {
	r := newProjectRunner(t)
	name := projectTestPrefix + "outpost-" + generateTimestamp()
	var ids []string
	deleteProjectAfterTest(t, r, name, &ids)

	var created projectResult
	runProjectJSON(t, r, &created, "project", "create", name, "--type", "outpost")
	require.NotEmpty(t, created.ID)
	ids = append(ids, created.ID)
	assert.Equal(t, "outpost", created.Type)
	assert.False(t, created.Private, "a project is public unless --private is passed")
}

// --use must save the new project as the selected one. The check reads the
// selection back with `project get` and no argument, which resolves to it.
func TestProjectCreateUse(t *testing.T) {
	r := newProjectRunner(t)
	name := projectTestPrefix + "use-" + generateTimestamp()
	var ids []string
	deleteProjectAfterTest(t, r, name, &ids)

	// Without --use the selection doesn't move.
	var before projectResult
	runProjectJSON(t, r, &before, "project", "get")
	require.NotEmpty(t, before.ID)

	var created projectResult
	runProjectJSON(t, r, &created, "project", "create", name, "--type", "event_gateway", "--use")
	require.NotEmpty(t, created.ID)
	ids = append(ids, created.ID)
	require.NotEqual(t, before.ID, created.ID)

	var current projectResult
	runProjectJSON(t, r, &current, "project", "get")
	assert.Equal(t, created.ID, current.ID, "--use should make the new project the selected one")
	assert.True(t, current.Current)
}

// A key from hookdeck ci with a project API key can't create projects, and the
// error must say what to do. Nothing is created, which the list confirms.
func TestProjectCreateRefusedForProjectKey(t *testing.T) {
	adminRunner := newProjectRunner(t)
	ciRunner := NewCLIRunnerWithConfigPath(t, filepath.Join(t.TempDir(), "config.toml"))
	name := projectTestPrefix + "refused-" + generateTimestamp()
	var ids []string
	deleteProjectAfterTest(t, adminRunner, name, &ids)

	stdout, stderr, err := ciRunner.Run("project", "create", name, "--type", "event_gateway")
	require.Error(t, err, "a hookdeck ci project key should not be able to create a project\nstdout: %s", stdout)
	combined := stdout + stderr
	assert.Contains(t, combined, "hookdeck login", "the error should say to use hookdeck login")
	assert.Contains(t, combined, "organization API key")

	for _, p := range listProjects(t, adminRunner) {
		assert.NotEqual(t, name, p.Project, "a refused create must not create a project")
	}
}
