package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

func loadOverrideTestConfig(t *testing.T) (*Config, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(`profile = "default"

[default]
api_key = "hk_test_123456789012"
project_id = "tm_stored"
project_type = "Gateway"
`), 0o600))
	c, err := LoadConfigFromFile(path)
	require.NoError(t, err)
	c.Profile.Config = c
	return c, path
}

func readConfig(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(raw)
}

// The root --project flag selects a project for one command. A command that
// saves the profile on the way (gateway commands do, after resolving the
// project type) must write the stored project, or the override outlives it.
func TestOverrideProject_NotPersistedBySaveProfile(t *testing.T) {
	c, path := loadOverrideTestConfig(t)

	c.Profile.OverrideProject("tm_other", "outpost")
	require.True(t, c.Profile.ProjectOverridden())
	assert.Equal(t, "tm_other", c.Profile.ProjectId)
	assert.Equal(t, ProjectTypeOutpost, c.Profile.ProjectType)

	require.NoError(t, c.Profile.SaveProfile())

	text := readConfig(t, path)
	assert.Contains(t, text, `project_id = 'tm_stored'`)
	assert.Contains(t, text, `project_type = 'Gateway'`)
	assert.NotContains(t, text, "tm_other")
	// In memory, the override still holds for the rest of the command.
	assert.Equal(t, "tm_other", c.Profile.ProjectId)
}

// writeProjectConfig is the other writer (project use --local, login --local).
func TestOverrideProject_NotPersistedByWriteProjectConfig(t *testing.T) {
	c, _ := loadOverrideTestConfig(t)
	c.Profile.OverrideProject("tm_other", "gateway")

	local := filepath.Join(t.TempDir(), "local.toml")
	require.NoError(t, c.writeProjectConfig(local, true))

	text := readConfig(t, local)
	assert.Contains(t, text, `project_id = 'tm_stored'`)
	assert.NotContains(t, text, "tm_other")
}

// Choosing a project on purpose in the same command supersedes --project.
func TestOverrideProject_ClearedByExplicitSelection(t *testing.T) {
	t.Run("setProjectIdentity", func(t *testing.T) {
		c, path := loadOverrideTestConfig(t)
		c.Profile.OverrideProject("tm_other", "gateway")
		c.setProjectIdentity("tm_chosen", "gateway")
		require.False(t, c.Profile.ProjectOverridden())
		require.NoError(t, c.Profile.SaveProfile())
		assert.Contains(t, readConfig(t, path), `project_id = 'tm_chosen'`)
	})
	t.Run("SelectProject", func(t *testing.T) {
		c, path := loadOverrideTestConfig(t)
		c.Profile.OverrideProject("tm_other", "gateway")
		c.Profile.SelectProject("tm_chosen", "gateway")
		require.False(t, c.Profile.ProjectOverridden())
		require.NoError(t, c.Profile.SaveProfile())
		assert.Contains(t, readConfig(t, path), `project_id = 'tm_chosen'`)
	})
	t.Run("ApplyCIClient", func(t *testing.T) {
		c, path := loadOverrideTestConfig(t)
		c.Profile.OverrideProject("tm_other", "gateway")
		c.Profile.ApplyCIClient(hookdeck.CIClient{APIKey: "hk_test_ci_key_123456", ProjectID: "tm_ci", ProjectType: "gateway"})
		require.False(t, c.Profile.ProjectOverridden())
		require.NoError(t, c.Profile.SaveProfile())
		assert.Contains(t, readConfig(t, path), `project_id = 'tm_ci'`)
	})
}

// An org-level key validated without a project answers with the organization
// only. That must not clear the project selected in config: gateway and outpost
// commands save the profile after validating.
func TestApplyValidateAPIKeyResponse_OrgLevelKeepsSelectedProject(t *testing.T) {
	p := &Profile{ProjectId: "tm_selected", ProjectType: ProjectTypeEventGateway}
	p.ApplyValidateAPIKeyResponse(&hookdeck.ValidateAPIKeyResponse{
		OrgLevel:         true,
		OrganizationID:   "org_1",
		OrganizationName: "Acme",
	}, true)
	assert.Equal(t, "tm_selected", p.ProjectId)
	assert.Equal(t, ProjectTypeEventGateway, p.ProjectType)

	// Named project: the answer describes it, so it is applied.
	p.ApplyValidateAPIKeyResponse(&hookdeck.ValidateAPIKeyResponse{
		OrgLevel:    true,
		ProjectID:   "tm_selected",
		ProjectType: "outpost",
	}, true)
	assert.Equal(t, ProjectTypeOutpost, p.ProjectType)

	// A project-bound key with no project in the answer still clears, as before.
	p.ApplyValidateAPIKeyResponse(&hookdeck.ValidateAPIKeyResponse{}, true)
	assert.Empty(t, p.ProjectId)
}

// An org-level mint has no project, and a project left from an earlier login
// belongs to another key, so ci clears it.
func TestApplyCIClient_OrgLevelClearsProject(t *testing.T) {
	p := &Profile{ProjectId: "tm_from_login", ProjectType: ProjectTypeEventGateway}
	p.ApplyCIClient(hookdeck.CIClient{APIKey: "hk_test_ci_key_123456", OrganizationName: "Acme"})
	assert.Empty(t, p.ProjectId)
	assert.Empty(t, p.ProjectType)
}

// `login --cli-key` and `listen --cli-key` validate a new key and keep its
// project. With --project in force, the key's project must be the one saved,
// not the project the old config held, and the override still applies to this
// command.
func TestApplyValidateAPIKeyResponse_NewKeyUnderOverrideSavesKeysProject(t *testing.T) {
	c, path := loadOverrideTestConfig(t)
	c.Profile.OverrideProject("tm_override", ProjectTypeOutpost)

	c.Profile.ApplyValidateAPIKeyResponse(&hookdeck.ValidateAPIKeyResponse{ProjectID: "tm_new_key", ProjectType: "outpost"}, true)
	assert.Equal(t, "tm_override", c.Profile.ProjectId, "the override still applies to this command")

	require.NoError(t, c.Profile.SaveProfile())
	text := readConfig(t, path)
	assert.Contains(t, text, "tm_new_key")
	assert.Contains(t, text, "Outpost")
	assert.NotContains(t, text, "tm_stored")
	assert.NotContains(t, text, "tm_override")
}

// The project-aware validate answers for the overridden project itself. That
// fills in its type for this command and changes nothing that is saved.
func TestApplyValidateAPIKeyResponse_SameProjectUnderOverride(t *testing.T) {
	c, path := loadOverrideTestConfig(t)
	c.Profile.OverrideProject("tm_override", "")

	c.Profile.ApplyValidateAPIKeyResponse(&hookdeck.ValidateAPIKeyResponse{ProjectID: "tm_override", ProjectType: "outpost", OrgLevel: true}, false)
	assert.Equal(t, "tm_override", c.Profile.ProjectId)
	assert.Equal(t, ProjectTypeOutpost, c.Profile.ProjectType)

	require.NoError(t, c.Profile.SaveProfile())
	text := readConfig(t, path)
	assert.Contains(t, text, "tm_stored")
	assert.NotContains(t, text, "tm_override")
}
