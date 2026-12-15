package login

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSecondActivationAdoptsOtherProcessesCredential(t *testing.T) {
	config.ResetAPIClientForTesting()
	t.Cleanup(config.ResetAPIClientForTesting)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/agent/anonymous", r.URL.Path)
		_ = json.NewEncoder(w).Encode(hookdeck.AnonymousProduct{
			RegistrationID: "reg_test", ClaimToken: "claim-proof",
			ProductToken: hookdeck.ProductToken{Product: "gateway", ProjectID: "tm_new", AccessToken: "restricted-new", ExpiresAt: "2099-01-01T00:00:00Z"},
		})
	}))
	defer srv.Close()
	first, path := testProductProfile(t, srv.URL)
	first.Profile.Products.Gateway = config.ProductLogin{}
	first.Profile.Products.GatewayExpiresAt = ""
	require.NoError(t, first.Profile.SaveProfile())
	// Both processes read the Inspect-only file before either activation.
	second := &config.Config{APIBaseURL: srv.URL, ConfigFileFlag: path}
	second.InitConfig()
	for i, cfg := range []*config.Config{first, second} {
		changed, err := EnsureProduct(t.Context(), cfg, "gateway")
		require.NoError(t, err)
		assert.Equal(t, i == 0, changed)
		assert.Equal(t, "tm_new", cfg.Profile.ProjectId)
		assert.Equal(t, "guest-inspect-key", cfg.Profile.Products.Inspect.Key)
	}
	assert.Equal(t, int32(1), calls.Load())
}

func TestSyncMissingProductBeforeClaimPrompt(t *testing.T) {
	config.ResetAPIClientForTesting()
	t.Cleanup(config.ResetAPIClientForTesting)
	var starts, syncs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("Authorization"))
		var payload map[string]string
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		assert.Equal(t, "claim-proof", payload["claim_token"])
		switch r.URL.Path {
		case "/agent/identity/claim":
			starts.Add(1)
			_, _ = w.Write([]byte(`{"registration_id":"reg_test","products":{"inspect":true,"gateway":true},"claim_attempt":{"user_code":"123456","verification_uri":"https://dashboard.example/claim"}}`))
		case "/agent/anonymous":
			syncs.Add(1)
			assert.Equal(t, "gateway", payload["product"])
			_, _ = w.Write([]byte(`{"registration_id":"reg_test","claim_token":"claim-proof","product":"gateway","team_id":"tm_same","access_token":"restricted-same","expires_at":"2099-01-01T00:00:00Z"}`))
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	cfg, path := testProductProfile(t, srv.URL)
	cfg.Profile.Products.Gateway = config.ProductLogin{}
	cfg.Profile.Products.GatewayExpiresAt = ""
	require.NoError(t, cfg.Profile.SaveProfile())
	prompted := false
	_, err := AgentStartClaim(t.Context(), cfg, true, func(*hookdeck.AgentClaimBlock) {
		prompted = true
		disk, err := config.LoadConfigFromFile(path)
		require.NoError(t, err)
		assert.Equal(t, "tm_same", disk.Profile.Products.Gateway.ProjectID)
		assert.Equal(t, "tm_i", disk.Profile.ProjectId)
	})
	require.NoError(t, err)
	assert.True(t, prompted)
	assert.Equal(t, int32(1), starts.Load())
	assert.Equal(t, int32(1), syncs.Load())
}

func TestExpiredGatewayOnlyExplainsRecovery(t *testing.T) {
	for _, status := range []int{401, 410} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				if status == 410 {
					_, _ = w.Write([]byte(`{"error":"claim_expired"}`))
				} else {
					_, _ = w.Write([]byte(`{"error":"invalid_claim_token"}`))
				}
			}))
			defer srv.Close()
			cfg, path := testProductProfile(t, srv.URL)
			cfg.Profile.Products.Inspect = config.ProductLogin{}
			cfg.Profile.Products.GatewayExpiresAt = time.Now().Add(-time.Hour).Format(time.RFC3339)
			require.True(t, cfg.Profile.SelectProduct("tm_g"))
			require.NoError(t, cfg.Profile.SaveProfile())
			for _, product := range []string{"inspect", "gateway"} {
				_, err := EnsureProduct(t.Context(), cfg, product)
				require.ErrorContains(t, err, "hookdeck logout")
			}
			_, err := AgentStartClaim(t.Context(), cfg, true, nil)
			require.ErrorContains(t, err, "hookdeck logout")
			disk, err := config.LoadConfigFromFile(path)
			require.NoError(t, err)
			assert.Equal(t, "claim-proof", disk.Profile.AgentClaimToken)
		})
	}
}

func TestAlreadyClaimedOutsideCollectionWindow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/identity/claim" {
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"error":"claimed_or_in_flight","message":"Already claimed."}`))
			return
		}
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":"expired_token","error_description":"Window expired."}`))
	}))
	defer srv.Close()
	cfg, _ := testProductProfile(t, srv.URL)
	_, err := AgentStartClaim(t.Context(), cfg, true, nil)
	require.ErrorContains(t, err, "hookdeck login --interactive")
}
