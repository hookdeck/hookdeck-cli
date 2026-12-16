package login

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
			_, _ = w.Write([]byte(`{"registration_id":"reg_test","products":{"gateway":true},"claim_attempt":{"user_code":"123456","verification_uri":"https://dashboard.example/claim"}}`))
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

func TestPollExplainsWhichProductCanBeRecovered(t *testing.T) {
	for _, tc := range []struct{ code, help string }{
		{"expired_token", "Gateway project expired"},
		{"gateway_required", "hookdeck login --inspect"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/agent/token", r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": tc.code, "error_description": "No active claim"})
			}))
			defer srv.Close()
			cfg, _ := testProductProfile(t, srv.URL)
			if tc.code == "expired_token" {
				cfg.Profile.Products.Inspect = config.ProductLogin{}
				require.True(t, cfg.Profile.SelectProduct("tm_g"))
				cfg.Profile.Products.GatewayExpiresAt = time.Now().Add(-time.Hour).Format(time.RFC3339)
			} else {
				cfg.Profile.Products.Gateway = config.ProductLogin{}
				cfg.Profile.Products.GatewayExpiresAt = ""
			}
			require.NoError(t, cfg.Profile.SaveProfile())
			_, err := AgentPollClaim(t.Context(), cfg, true)
			require.ErrorContains(t, err, tc.help)
		})
	}
}

func TestClaimDoesNotReplaceLoginWrittenByOlderCLI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, hookdeck.APIPathPrefix+"/cli-auth/validate", r.URL.Path)
		_ = json.NewEncoder(w).Encode(hookdeck.ValidateAPIKeyResponse{UserID: "owner", ProjectID: "tm_g", ProjectType: "event_gateway"})
	}))
	defer srv.Close()
	cfg, path := testProductProfile(t, srv.URL)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	// An older CLI only knows about api_key. It rewrites that field and
	// leaves the profile's registration, products and proof unchanged.
	modified := strings.Split(string(data), "\n")
	for i, line := range modified {
		if strings.HasPrefix(strings.TrimSpace(line), "api_key ") {
			modified[i] = "api_key = 'replacement-login'"
		}
	}
	current := strings.Join(modified, "\n")
	require.Contains(t, current, "replacement-login")
	require.NoError(t, os.WriteFile(path, []byte(current), 0600))
	token := &hookdeck.AgentTokenResponse{RegistrationID: "reg_test", AccessToken: "approved-key",
		Products: []hookdeck.ProductToken{{Product: "gateway", ProjectID: "tm_g", AccessToken: "approved-key"}}}
	_, err = saveClaimedAgentToken(t.Context(), cfg, "reg_test", "claim-proof", path, token)
	require.ErrorIs(t, err, ErrAgentClaimSuperseded)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, current, string(after))
}

func TestCollectClaimFromOlderProfileCopy(t *testing.T) {
	for _, tc := range []struct {
		name, registration, known string
		restart, ok               bool
	}{
		{"poll Inspect copy", "reg_test", "tm_i", false, true},
		{"restart Gateway copy", "reg_test", "tm_g", true, true},
		{"no registration", "", "tm_i", false, false},
		{"different registration", "reg_else", "tm_i", true, false},
		{"known project changed", "reg_test", "tm_changed", false, false},
		{"stale Inspect restart", "reg_test", "tm_i", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/agent/identity/claim":
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte(`{"error":"claimed_or_in_flight"}`))
				case "/agent/token":
					assert.Empty(t, r.Header.Get("Authorization"))
					assert.Equal(t, "claim-proof", r.PostFormValue("claim_token"))
					assert.Equal(t, hookdeck.AgentGrantTypeAgentClaim, r.PostFormValue("grant_type"))
					_ = json.NewEncoder(w).Encode(map[string]any{
						"registration_id": tc.registration,
						"access_token":    "new-gateway",
						"products": []hookdeck.ProductToken{
							{Product: "gateway", ProjectID: "tm_g", AccessToken: "new-gateway"},
						},
					})
				case hookdeck.APIPathPrefix + "/cli-auth/validate":
					key, _, _ := r.BasicAuth()
					assert.Equal(t, "new-gateway", key)
					_ = json.NewEncoder(w).Encode(hookdeck.ValidateAPIKeyResponse{UserID: "owner", ProjectID: "tm_g", ProjectType: "event_gateway"})
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			cfg, path := testProductProfile(t, srv.URL)
			if tc.known != "tm_i" {
				cfg.Profile.Products.Gateway.ProjectID = tc.known
				cfg.Profile.Products.Inspect = config.ProductLogin{}
			} else {
				cfg.Profile.Products.Inspect.ProjectID = tc.known
				cfg.Profile.Products.Gateway = config.ProductLogin{}
				cfg.Profile.Products.GatewayExpiresAt = ""
			}
			require.True(t, cfg.Profile.SelectProduct(tc.known))
			require.NoError(t, cfg.Profile.SaveProfile())
			before := cfg.Profile.Products
			var err error
			if tc.restart {
				_, err = AgentStartClaim(t.Context(), cfg, true, nil)
			} else {
				_, err = AgentPollClaim(t.Context(), cfg, true)
			}
			disk, readErr := config.LoadConfigFromFile(path)
			require.NoError(t, readErr)
			assert.Equal(t, tc.known, disk.Profile.ProjectId)
			if !tc.ok {
				require.ErrorContains(t, err, "expected project credentials")
				assert.Equal(t, before, disk.Profile.Products)
				assert.Equal(t, "claim-proof", disk.Profile.AgentClaimToken)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, before.Inspect, disk.Profile.Products.Inspect)
			assert.Equal(t, "new-gateway", disk.Profile.Products.Gateway.Key)
			assert.Empty(t, disk.Profile.AgentClaimToken)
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
	require.ErrorContains(t, err, "hookdeck login --profile")
	require.ErrorContains(t, err, "Inspect")
	require.NotContains(t, err.Error(), "--interactive")

	cfg.Profile.Products.Inspect = config.ProductLogin{}
	require.True(t, cfg.Profile.SelectProduct("tm_g"))
	require.NoError(t, cfg.Profile.SaveProfile())
	_, err = AgentStartClaim(t.Context(), cfg, true, nil)
	require.ErrorContains(t, err, "hookdeck login --profile")
	require.NotContains(t, err.Error(), "Inspect")
}
