package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnvProjectKeyDoesNotReplaceAnonymousProfile(t *testing.T) {
	old := Config
	config.ResetAPIClientForTesting()
	t.Cleanup(func() { Config = old; config.ResetAPIClientForTesting() })
	t.Setenv("HOOKDECK_API_KEY", "ci-project-key")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, hookdeck.APIPathPrefix+"/cli-auth/ci", r.URL.Path)
		key, _, _ := r.BasicAuth()
		assert.Equal(t, "ci-project-key", key)
		_ = json.NewEncoder(w).Encode(hookdeck.CIClient{APIKey: "ci-restricted-key", ProjectID: "tm_ci", ProjectType: "event_gateway"})
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.toml")
	Config = config.Config{APIBaseURL: srv.URL, ConfigFileFlag: path}
	Config.InitConfig()
	Config.Profile.Products = config.ProductLogins{
		Origin: srv.URL, Inspect: config.ProductLogin{Key: "inspect-private-key", ProjectID: "tm_i"},
		Gateway: config.ProductLogin{Key: "gateway-private-key", ProjectID: "tm_g"},
	}
	Config.Profile.AgentRegistrationID = "reg_test"
	Config.Profile.AgentClaimToken = "claim-proof"
	require.NoError(t, Config.UseProject("tm_i", config.ProjectTypeConsole))
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	client := Config.GetAPIClient()
	require.NoError(t, applyEnvAPIKey(true))
	assert.Equal(t, "ci-restricted-key", client.APIKey)
	assert.Equal(t, "tm_ci", client.ProjectID)
	assert.Empty(t, Config.Profile.Products)
	require.NoError(t, Config.Profile.SaveProfile())
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}
