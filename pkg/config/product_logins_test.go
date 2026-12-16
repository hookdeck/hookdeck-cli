package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProductLoginsAreLocalToOneProfile(t *testing.T) {
	ResetAPIClientForTesting()
	t.Cleanup(ResetAPIClientForTesting)
	t.Chdir(t.TempDir())
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := &Config{ConfigFileFlag: path}
	cfg.InitConfig()
	cfg.Profile.Products = ProductLogins{
		Origin:           cfg.APIBaseURL,
		Inspect:          ProductLogin{ProjectID: "tm_i", Key: "inspect-only-key"},
		Gateway:          ProductLogin{ProjectID: "tm_g", Key: "gateway-only-key"},
		GatewayExpiresAt: "2099-01-01T00:00:00Z",
	}
	cfg.Profile.AgentRegistrationID = "registration"
	cfg.Profile.AgentClaimToken = "profile-proof"
	require.NoError(t, cfg.UseProject("tm_i", ProjectTypeConsole))
	client := cfg.GetAPIClient()
	created, err := cfg.UseProjectLocal("tm_g", ProjectTypeEventGateway)
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, "gateway-only-key", client.APIKey)
	assert.Equal(t, "tm_g", client.ProjectID)
	localPath := filepath.Join(".hookdeck", "config.toml")
	local, err := LoadConfigFromFile(localPath)
	require.NoError(t, err)
	assert.Equal(t, cfg.Profile.Products, local.Profile.Products)
	assert.Equal(t, "profile-proof", local.Profile.AgentClaimToken)
	assert.Equal(t, "gateway-only-key", local.Profile.APIKey)
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	for _, tc := range []struct{ profile, key string }{
		{"other", ""}, {"default", "explicit-cli-key"}, {"default", "inspect-only-key"},
	} {
		override := &Config{ConfigFileFlag: path, Profile: Profile{Name: tc.profile, APIKey: tc.key}}
		override.InitConfig()
		assert.Empty(t, override.Profile.Products)
		assert.Empty(t, override.Profile.AgentClaimToken)
		assert.Equal(t, tc.key, override.Profile.APIKey)
	}
	cfg.Profile.ApplyCIClient(hookdeck.CIClient{ProjectID: "tm_ci", APIKey: "ci-project-key", ProjectType: ProjectTypeEventGateway})
	_, err = cfg.UseProjectLocal("tm_ci", ProjectTypeEventGateway)
	require.NoError(t, err)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, after)
	localBytes, err := os.ReadFile(localPath)
	require.NoError(t, err)
	for _, secret := range []string{"gateway-only-key", "inspect-only-key", "profile-proof"} {
		assert.NotContains(t, string(localBytes), secret)
	}
	assert.Contains(t, string(localBytes), "ci-project-key")

	global, err := LoadConfigFromFile(path)
	require.NoError(t, err)
	assert.Equal(t, "inspect-only-key", global.Profile.APIKey)
	global.Profile.ApplyPollAPIKeyResponse(&hookdeck.PollAPIKeyResponse{APIKey: "human-login-key", ProjectID: "tm_human"}, "")
	require.NoError(t, global.Profile.SaveProfile())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	for _, secret := range []string{"gateway-only-key", "inspect-only-key", "profile-proof"} {
		assert.NotContains(t, string(data), secret)
	}
}

func TestLoginReplacementChecksTheProfileBeingWritten(t *testing.T) {
	t.Chdir(t.TempDir())
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := &Config{ConfigFileFlag: path}
	cfg.InitConfig()
	require.NoError(t, cfg.CheckLoginReplacement())
	// The browser can still be waiting when another command saves a sandbox.
	require.NoError(t, os.WriteFile(path, []byte("[default]\ninspect_cli_key='protected'\n"), 0600))
	require.ErrorIs(t, cfg.CheckLoginReplacement(), ErrLoginWouldReplaceAccess)
	cfg.Profile.Name = "recovery"
	require.NoError(t, cfg.CheckLoginReplacement())
	cfg.Profile.Name = "default"
	cfg.SetLocalOnly(true)
	require.NoError(t, cfg.CheckLoginReplacement())
	local, err := cfg.TargetConfigPath()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(local), 0700))
	require.NoError(t, os.WriteFile(local, []byte("[default]\nagent_claim_token='pending'\n"), 0600))
	require.ErrorIs(t, cfg.CheckLoginReplacement(), ErrLoginWouldReplaceAccess)
}
