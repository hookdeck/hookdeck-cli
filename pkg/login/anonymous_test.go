package login

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testProductProfile(t *testing.T, origin string) (*config.Config, string) {
	t.Helper()
	cfg, path := newAgentLoginTestConfig(t, origin)
	p := &cfg.Profile
	p.Products = config.ProductLogins{
		Origin:           origin,
		Inspect:          config.ProductLogin{Key: "guest-inspect-key", ProjectID: "tm_i"},
		Gateway:          config.ProductLogin{Key: "guest-gateway-key", ProjectID: "tm_g"},
		GatewayExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}
	p.AgentRegistrationID = "reg_test"
	p.AgentClaimToken = "claim-proof"
	require.True(t, p.SelectProduct("tm_i"))
	require.NoError(t, p.SaveProfile())
	return cfg, path
}

func TestEnsureProductBothOrdersAndRetries(t *testing.T) {
	for _, first := range []string{"gateway", "inspect"} {
		t.Run(first, func(t *testing.T) {
			config.ResetAPIClientForTesting()
			t.Cleanup(config.ResetAPIClientForTesting)
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/agent/anonymous", r.URL.Path)
				for _, header := range []string{"Authorization", "X-Team-ID", "X-Project-ID"} {
					assert.Empty(t, r.Header.Get(header))
				}
				var body map[string]string
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				product := body["product"]
				if calls.Add(1) == 1 {
					assert.Equal(t, map[string]string{"product": first}, body)
				} else {
					assert.Equal(t, map[string]string{"product": product, "claim_token": "claim-proof"}, body)
				}
				item := hookdeck.ProductToken{Product: product, ProjectID: "tm_" + product, AccessToken: "restricted-" + product}
				if product == "gateway" {
					item.ExpiresAt = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
				}
				_ = json.NewEncoder(w).Encode(hookdeck.AnonymousProduct{ProductToken: item, RegistrationID: "reg_test", ClaimToken: "claim-proof"})
			}))
			defer srv.Close()
			cfg, path := newAgentLoginTestConfig(t, srv.URL)
			api := cfg.GetAPIClient()
			second := "inspect"
			if first == "inspect" {
				second = "gateway"
			}
			for n, product := range []string{first, first, second, first, second} {
				created, err := EnsureProduct(t.Context(), cfg, product)
				require.NoError(t, err)
				assert.Equal(t, n == 0 || n == 2, created)
				assert.Equal(t, "restricted-"+product, api.APIKey)
				assert.Equal(t, "tm_"+product, api.ProjectID)
				cfg = &config.Config{ConfigFileFlag: path, APIBaseURL: srv.URL}
				cfg.InitConfig()
			}
			assert.Equal(t, int32(2), calls.Load())
			assert.Equal(t, "claim-proof", cfg.Profile.AgentClaimToken)
			assert.Equal(t, "restricted-inspect", cfg.Profile.Products.Inspect.Key)
			assert.Equal(t, "restricted-gateway", cfg.Profile.Products.Gateway.Key)
			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
		})
	}
}

func TestAnonymousFallbackOnlyForUnsupportedFirstUse(t *testing.T) {
	for _, status := range []int{401, 404, 409, 410, 429, 500, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
			defer srv.Close()
			cfg, _ := newAgentLoginTestConfig(t, srv.URL)
			created, err := EnsureProduct(t.Context(), cfg, "inspect")
			assert.False(t, created)
			assert.Equal(t, status == 404, err == nil)
			cfg, path := testProductProfile(t, srv.URL)
			cfg.Profile.Products.Gateway = config.ProductLogin{}
			require.NoError(t, cfg.Profile.SaveProfile())
			before, err := os.ReadFile(path)
			require.NoError(t, err)
			created, err = EnsureProduct(t.Context(), cfg, "gateway")
			assert.False(t, created)
			require.Error(t, err)
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}
}

func TestEnsureProductRespectsExistingAccountsAndOrigin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected registration or credential disclosure")
	}))
	defer srv.Close()
	for _, existing := range []config.Profile{
		{APIKey: "account-key"},
		{APIKey: "legacy-key", GuestURL: "https://guest.test"},
		{APIKey: "agent-key", AgentClaimToken: "old-agent"},
		{AgentRegistrationID: "reg_pending", AgentClaimToken: "pending-email"},
	} {
		cfg := &config.Config{APIBaseURL: srv.URL, Profile: existing}
		created, err := EnsureProduct(context.Background(), cfg, "gateway")
		assert.False(t, created)
		assert.Equal(t, existing.APIKey == "", err != nil)
		assert.Equal(t, existing, cfg.Profile)
	}
	cfg, _ := testProductProfile(t, srv.URL)
	cfg.Profile.Products.Origin = "https://example.org"
	_, err := EnsureProduct(t.Context(), cfg, "inspect")
	require.ErrorContains(t, err, "another API")
	_, err = AgentStartClaim(t.Context(), cfg, true, nil)
	require.ErrorContains(t, err, "another API")
	cfg.Profile.Products.Origin = srv.URL
	cfg.Profile.AgentClaimToken = ""
	cfg.Profile.Products.Gateway = config.ProductLogin{}
	_, err = EnsureProduct(t.Context(), cfg, "gateway")
	require.ErrorContains(t, err, "no approved gateway")
}

func TestProductClaimChecksAllCredentialsBeforeWriting(t *testing.T) {
	gateway := hookdeck.ProductToken{Product: "gateway", ProjectID: "tm_g", AccessToken: "new-gateway-key"}
	inspect := hookdeck.ProductToken{Product: "inspect", ProjectID: "tm_i", AccessToken: "new-inspect-key"}
	for _, tc := range []struct {
		name    string
		items   []hookdeck.ProductToken
		userID  string
		expired bool
		success bool
	}{
		{"success", []hookdeck.ProductToken{gateway, inspect}, "owner", false, true},
		{"no product list", nil, "owner", false, false},
		{"missing Inspect", []hookdeck.ProductToken{gateway}, "owner", false, false},
		{"missing active Gateway", []hookdeck.ProductToken{inspect}, "owner", false, false},
		{"expired Gateway", []hookdeck.ProductToken{inspect}, "owner", true, true},
		{"duplicate", []hookdeck.ProductToken{gateway, gateway}, "owner", false, false},
		{"different owners", []hookdeck.ProductToken{gateway, inspect}, "other", false, false},
		{"wrong team", []hookdeck.ProductToken{gateway, {Product: "inspect", ProjectID: "tm_bad", AccessToken: inspect.AccessToken}}, "owner", false, false},
		{"revoked key", []hookdeck.ProductToken{gateway, {Product: "inspect", ProjectID: "tm_i", AccessToken: "revoked"}}, "owner", false, false},
		{"old key", []hookdeck.ProductToken{gateway, {Product: "inspect", ProjectID: "tm_i", AccessToken: "guest-inspect-key"}}, "owner", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				key, _, _ := r.BasicAuth()
				assert.Equal(t, hookdeck.APIPathPrefix+"/cli-auth/validate", r.URL.Path)
				switch key {
				case gateway.AccessToken:
					_ = json.NewEncoder(w).Encode(hookdeck.ValidateAPIKeyResponse{UserID: "owner", ProjectID: "tm_g", ProjectType: "event_gateway"})
				case inspect.AccessToken:
					_ = json.NewEncoder(w).Encode(hookdeck.ValidateAPIKeyResponse{UserID: tc.userID, ProjectID: "tm_i", ProjectMode: "console"})
				default:
					w.WriteHeader(http.StatusUnauthorized)
				}
			}))
			defer srv.Close()
			cfg, path := testProductProfile(t, srv.URL)
			if tc.expired {
				cfg.Profile.Products.GatewayExpiresAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
				require.NoError(t, cfg.Profile.SaveProfile())
			}
			before, err := os.ReadFile(path)
			require.NoError(t, err)
			tok := &hookdeck.AgentTokenResponse{Products: tc.items, AccessToken: gateway.AccessToken}
			if len(tc.items) > 0 {
				tok.AccessToken = tc.items[0].AccessToken
			}
			res, err := saveClaimedAgentToken(t.Context(), cfg, "reg_test", "claim-proof", path, tok)
			if !tc.success {
				require.Error(t, err)
				after, readErr := os.ReadFile(path)
				require.NoError(t, readErr)
				assert.Equal(t, before, after)
				assert.Equal(t, "claim-proof", cfg.Profile.AgentClaimToken)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "tm_i", res.ProjectID)
			saved, err := config.LoadConfigFromFile(path)
			require.NoError(t, err)
			assert.Equal(t, inspect.AccessToken, saved.Profile.APIKey)
			assert.Empty(t, saved.Profile.AgentClaimToken)
			assert.Empty(t, saved.Profile.Products.GatewayExpiresAt)
			if tc.expired {
				assert.Empty(t, saved.Profile.Products.Gateway)
			} else {
				assert.Equal(t, gateway.AccessToken, saved.Profile.Products.Gateway.Key)
			}
		})
	}
}

func TestConcurrentFirstCommandsShareOneRegistration(t *testing.T) {
	config.ResetAPIClientForTesting()
	t.Cleanup(config.ResetAPIClientForTesting)
	var newRegistrations atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		if body["claim_token"] == "" {
			newRegistrations.Add(1)
		} else {
			assert.Equal(t, "same-proof", body["claim_token"])
		}
		product := body["product"]
		item := hookdeck.ProductToken{Product: product, ProjectID: "tm_" + product, AccessToken: "restricted-" + product}
		if product == "gateway" {
			item.ExpiresAt = "2099-01-01T00:00:00Z"
		}
		_ = json.NewEncoder(w).Encode(hookdeck.AnonymousProduct{ProductToken: item, RegistrationID: "reg_one", ClaimToken: "same-proof"})
	}))
	defer srv.Close()
	one, path := newAgentLoginTestConfig(t, srv.URL)
	two := &config.Config{APIBaseURL: srv.URL, ConfigFileFlag: path}
	two.InitConfig()
	errors := make(chan error, 2)
	for _, c := range []struct {
		cfg     *config.Config
		product string
	}{{one, "inspect"}, {two, "gateway"}} {
		go func() { _, err := EnsureProduct(t.Context(), c.cfg, c.product); errors <- err }()
	}
	require.NoError(t, <-errors)
	require.NoError(t, <-errors)
	assert.Equal(t, int32(1), newRegistrations.Load())
	saved, err := config.LoadConfigFromFile(path)
	require.NoError(t, err)
	assert.Equal(t, "restricted-inspect", saved.Profile.Products.Inspect.Key)
	assert.Equal(t, "restricted-gateway", saved.Profile.Products.Gateway.Key)
	assert.Equal(t, "same-proof", saved.Profile.AgentClaimToken)
}
