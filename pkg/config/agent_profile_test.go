package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentProfilePersistenceAndClear(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.toml")
	cfg := &Config{
		ConfigFileFlag:    configPath,
		LogLevel:          "info",
		TelemetryDisabled: true,
	}
	cfg.InitConfig()

	cfg.Profile.ApplyAgentCredentials(
		"agent_key_1",
		"reg_1",
		"clm_1",
		"jwt_1",
		&hookdeck.ValidateAPIKeyResponse{
			ProjectID:   "tm_1",
			ProjectType: "gateway",
		},
	)
	require.NoError(t, cfg.Profile.SaveProfile())
	require.NoError(t, cfg.Profile.UseProfile())

	reloaded, err := LoadConfigFromFile(configPath)
	require.NoError(t, err)
	assert.Equal(t, "agent_key_1", reloaded.Profile.APIKey)
	assert.Equal(t, "tm_1", reloaded.Profile.ProjectId)
	assert.Equal(t, "reg_1", reloaded.Profile.AgentRegistrationID)
	assert.Equal(t, "clm_1", reloaded.Profile.AgentClaimToken)
	assert.Equal(t, "jwt_1", reloaded.Profile.AgentIdentityAssertion)

	// Clearing active profile credentials clears agent fields even if APIKey is empty.
	reloaded.Profile.APIKey = ""
	require.NoError(t, reloaded.ClearActiveProfileCredentials())
	assert.Empty(t, reloaded.Profile.AgentRegistrationID)
	assert.Empty(t, reloaded.Profile.AgentClaimToken)
	assert.Empty(t, reloaded.Profile.AgentIdentityAssertion)
}

func TestLocalConfigClearsStaleAgentFieldsOnNormalLogin(t *testing.T) {
	tempDir := t.TempDir()
	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tempDir))
	defer os.Chdir(origDir)

	globalPath := filepath.Join(tempDir, "global.toml")
	cfg := &Config{
		ConfigFileFlag:    globalPath,
		LogLevel:          "info",
		TelemetryDisabled: true,
	}
	cfg.InitConfig()
	cfg.SetLocalOnly(true)

	// Save an unclaimed agent login into ./.hookdeck/config.toml.
	cfg.Profile.ApplyAgentCredentials("agent_key", "reg_old", "clm_old", "jwt_old", &hookdeck.ValidateAPIKeyResponse{
		ProjectID:   "tm_agent",
		ProjectType: "gateway",
	})
	_, err = cfg.SaveProfileToLocal()
	require.NoError(t, err)

	localPath := filepath.Join(tempDir, ".hookdeck", "config.toml")
	// Loosen permissions to 0644 to verify writeProjectConfig tightens back to 0600.
	require.NoError(t, os.Chmod(localPath, 0644))

	// Replace with a normal CLI key (no agent fields).
	cfg.Profile.APIKey = "normal_cli_key"
	cfg.Profile.AgentRegistrationID = ""
	cfg.Profile.AgentClaimToken = ""
	cfg.Profile.AgentIdentityAssertion = ""
	_, err = cfg.UseProjectLocal("tm_human", "gateway")
	require.NoError(t, err)

	info, err := os.Stat(localPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())

	reloaded, err := LoadConfigFromFile(localPath)
	require.NoError(t, err)
	assert.Equal(t, "normal_cli_key", reloaded.Profile.APIKey)
	assert.Empty(t, reloaded.Profile.AgentRegistrationID)
	assert.Empty(t, reloaded.Profile.AgentClaimToken)
	assert.Empty(t, reloaded.Profile.AgentIdentityAssertion)
}
