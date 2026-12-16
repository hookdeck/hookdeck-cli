package project

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListProjectsDoesNotLoseInspectWhenGatewayExpiresOrIsRevoked(t *testing.T) {
	config.ResetAPIClientForTesting()
	t.Cleanup(config.ResetAPIClientForTesting)
	var gatewayCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, hookdeck.APIPathPrefix+"/projects", r.URL.Path)
		assert.Equal(t, "true", r.URL.Query().Get("include_inspect"))
		assert.Empty(t, r.Header.Get("X-Project-ID"))
		assert.Empty(t, r.Header.Get("X-Team-ID"))
		key, _, _ := r.BasicAuth()
		if key == "revoked-key" {
			gatewayCalls.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		assert.Equal(t, "inspect-key", key)
		_ = json.NewEncoder(w).Encode([]hookdeck.Project{{Id: "tm_i", Type: "console"}, {Id: "tm_private", Type: "console"}})
	}))
	defer srv.Close()
	cfg := &config.Config{APIBaseURL: srv.URL}
	cfg.Profile = config.Profile{
		Config: cfg, APIKey: "revoked-key", ProjectId: "tm_g", AgentRegistrationID: "reg_1",
		Products: config.ProductLogins{
			Origin:  srv.URL,
			Inspect: config.ProductLogin{ProjectID: "tm_i", Key: "inspect-key"},
			Gateway: config.ProductLogin{ProjectID: "tm_g", Key: "revoked-key"},
		},
	}
	for _, expired := range []string{"", "2000-01-01T00:00:00Z"} {
		cfg.Profile.Products.GatewayExpiresAt = expired
		projects, err := ListProjects(cfg)
		require.NoError(t, err)
		require.Len(t, projects, 1)
		assert.Equal(t, "tm_i", projects[0].Id)
		assert.Equal(t, "revoked-key", cfg.GetAPIClient().APIKey)
	}
	assert.Equal(t, int32(1), gatewayCalls.Load())
}
