package login

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	configpkg "github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newAgentLoginTestConfig(t *testing.T, serverURL string) (*configpkg.Config, string) {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	cfg := &configpkg.Config{
		APIBaseURL:        serverURL,
		ConfigFileFlag:    configPath,
		TelemetryDisabled: true,
	}
	cfg.InitConfig()
	return cfg, configPath
}

func TestAgentAnonymousLoginAndClaimFlow(t *testing.T) {
	pollCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/agent/identity":
			_, _ = w.Write([]byte(`{
				"registration_id":"reg_1",
				"registration_type":"anonymous",
				"identity_assertion":"jwt_pre_claim",
				"assertion_expires":"2026-12-23T00:00:00.000Z",
				"claim_url":"https://api.hookdeck.com/agent/identity/claim",
				"claim_token":"clm_secret_1",
				"claim_token_expires":"2026-12-23T00:00:00.000Z"
			}`))
		case "/agent/identity/claim":
			_, _ = w.Write([]byte(`{
				"registration_id":"reg_1",
				"claim_attempt_id":"cla_1",
				"status":"initiated",
				"expires_at":"2026-12-09T21:10:00.000Z",
				"claim_attempt":{
					"user_code":"654321",
					"verification_uri":"https://dashboard.hookdeck.com/claim?claim_attempt_token=cvt_1",
					"expires_in":600,
					"interval":1
				}
			}`))
		case "/agent/token":
			require.NoError(t, r.ParseForm())
			if r.FormValue("grant_type") == hookdeck.AgentGrantTypeJWTBearer {
				_, _ = w.Write([]byte(`{
					"access_token":"pre_claim_key",
					"token_type":"Bearer",
					"expires_in":1209600,
					"scope":"gateway:read gateway:write"
				}`))
				return
			}
			pollCount++
			if pollCount == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"authorization_pending","error_description":"Waiting"}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"access_token":"post_claim_key",
				"token_type":"Bearer",
				"scope":"gateway:read",
				"identity_assertion":"jwt_post_claim",
				"assertion_expires":"2027-01-01T00:00:00.000Z"
			}`))
		case hookdeck.APIPathPrefix + "/cli-auth/validate":
			user, _, ok := r.BasicAuth()
			require.True(t, ok)
			if user == "pre_claim_key" {
				_, _ = w.Write([]byte(`{
					"user_id":"usr_placeholder",
					"user_name":"agent_123",
					"user_email":"agent_123",
					"user_is_guest":true,
					"organization_name":"Agent organization",
					"organization_id":"org_agent_1",
					"team_id":"tm_agent_1",
					"team_name_no_org":"Default",
					"team_type":"gateway"
				}`))
				return
			}
			require.Equal(t, "post_claim_key", user)
			_, _ = w.Write([]byte(`{
				"user_id":"usr_real",
				"user_name":"Alice",
				"user_email":"alice@example.com",
				"user_is_guest":false,
				"organization_name":"Acme",
				"organization_id":"org_agent_1",
				"team_id":"tm_agent_1",
				"team_name_no_org":"Default",
				"team_type":"gateway"
			}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	cfg, configPath := newAgentLoginTestConfig(t, srv.URL)

	// 1. Anonymous sign-up stores key, claim token, and assertion.
	res, err := AgentAnonymousLogin(context.Background(), cfg)
	require.NoError(t, err)
	assert.Equal(t, "authenticated", res.Status)
	assert.Equal(t, "reg_1", res.RegistrationID)
	assert.Equal(t, "tm_agent_1", res.ProjectID)
	assert.Equal(t, "pre_claim_key", cfg.Profile.APIKey)
	assert.Equal(t, "clm_secret_1", cfg.Profile.AgentClaimToken)

	// Verify secrets never appear in JSON output.
	encoded, err := json.Marshal(res)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "pre_claim_key")
	assert.NotContains(t, string(encoded), "clm_secret_1")
	assert.NotContains(t, string(encoded), "jwt_pre_claim")

	// Reload from disk to verify persistence.
	reloaded, err := configpkg.LoadConfigFromFile(configPath)
	require.NoError(t, err)
	assert.Equal(t, "pre_claim_key", reloaded.Profile.APIKey)
	assert.Equal(t, "clm_secret_1", reloaded.Profile.AgentClaimToken)
	assert.Equal(t, "jwt_pre_claim", reloaded.Profile.AgentIdentityAssertion)

	// 2. Start claim with --no-wait returns the link + code immediately.
	pending, err := AgentStartClaim(context.Background(), cfg, true, nil)
	require.NoError(t, err)
	assert.Equal(t, "pending_claim", pending.Status)
	assert.Equal(t, "654321", pending.UserCode)
	assert.Equal(t, "https://dashboard.hookdeck.com/claim?claim_attempt_token=cvt_1", pending.VerificationURI)

	// 3. Single poll while still pending returns pending_claim.
	stillPending, err := AgentPollClaim(context.Background(), cfg, true)
	require.NoError(t, err)
	assert.Equal(t, "pending_claim", stillPending.Status)

	// 4. Next poll completes claim, swaps key + assertion, and clears claim_token.
	claimed, err := AgentPollClaim(context.Background(), cfg, true)
	require.NoError(t, err)
	assert.Equal(t, "claimed", claimed.Status)
	assert.Equal(t, "Alice", claimed.UserName)
	assert.Equal(t, "alice@example.com", claimed.UserEmail)
	assert.Equal(t, "Acme", claimed.OrganizationName)
	assert.Equal(t, "post_claim_key", cfg.Profile.APIKey)
	assert.Empty(t, cfg.Profile.AgentClaimToken)
	assert.Equal(t, "jwt_post_claim", cfg.Profile.AgentIdentityAssertion)
}

func TestAgentLoginKeepsInspectSavedDuringRegistration(t *testing.T) {
	for _, mode := range []string{"anonymous", "service_auth"} {
		t.Run(mode, func(t *testing.T) {
			const original = "[default]\ninspect_cli_key='other-command'\n"
			cfg, path := newAgentLoginTestConfig(t, "")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/agent/identity":
					assert.NoError(t, os.WriteFile(path, []byte(original), 0600))
					_ = json.NewEncoder(w).Encode(hookdeck.AgentRegistrationResponse{
						RegistrationID: "reg_1", RegistrationType: mode, ClaimToken: "pending",
						IdentityAssertion: "jwt", Claim: &hookdeck.AgentClaimBlock{UserCode: "112233"},
					})
				case "/agent/token":
					_, _ = w.Write([]byte(`{"access_token":"new_key"}`))
				case hookdeck.APIPathPrefix + "/cli-auth/validate":
					_, _ = w.Write([]byte(`{"user_id":"usr_1","team_id":"tm_1","team_type":"gateway"}`))
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			cfg.APIBaseURL = srv.URL
			var err error
			if mode == "anonymous" {
				_, err = AgentAnonymousLogin(t.Context(), cfg)
			} else {
				_, err = AgentEmailLogin(t.Context(), cfg, "owner@example.com", true, nil)
			}
			require.ErrorIs(t, err, configpkg.ErrLoginWouldReplaceAccess)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, original, string(data))
		})
	}
}

func TestAgentStartClaimErrorsWithoutSavedClaimToken(t *testing.T) {
	cfg, _ := newAgentLoginTestConfig(t, "http://127.0.0.1:1")
	_, err := AgentStartClaim(context.Background(), cfg, true, nil)
	require.ErrorIs(t, err, ErrNoUnclaimedAgent)
}

func TestAgentEmailLoginPreservesExistingLoginUntilClaimed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		require.Equal(t, "/agent/identity", r.URL.Path)
		_, _ = w.Write([]byte(`{
			"registration_id":"reg_email_1",
			"registration_type":"service_auth",
			"claim_token":"clm_email_1",
			"claim_token_expires":"2026-12-23T00:00:00.000Z",
			"claim":{
				"user_code":"112233",
				"verification_uri":"https://dashboard.hookdeck.com/claim?claim_attempt_token=cvt_email",
				"expires_in":600,
				"interval":1
			}
		}`))
	}))
	defer srv.Close()

	cfg, configPath := newAgentLoginTestConfig(t, srv.URL)
	cfg.Profile.APIKey = "existing_user_key"
	cfg.Profile.ProjectId = "tm_existing"
	require.NoError(t, cfg.Profile.SaveProfile())
	require.NoError(t, cfg.Profile.UseProfile())

	res, err := AgentEmailLogin(context.Background(), cfg, "alice@example.com", true, nil)
	require.NoError(t, err)
	assert.Equal(t, "pending_claim", res.Status)
	assert.Equal(t, "112233", res.UserCode)

	reloaded, err := configpkg.LoadConfigFromFile(configPath)
	require.NoError(t, err)
	assert.Equal(t, "existing_user_key", reloaded.Profile.APIKey, "existing login must remain intact while claim is pending")
	assert.Equal(t, "tm_existing", reloaded.Profile.ProjectId)
	assert.Equal(t, "reg_email_1", reloaded.Profile.AgentRegistrationID)
	assert.Equal(t, "clm_email_1", reloaded.Profile.AgentClaimToken)
}

func TestAgentEmailLoginLocalPersistsPendingClaimBeforeWait(t *testing.T) {
	origDir, err := os.Getwd()
	require.NoError(t, err)
	tmpDir := t.TempDir()
	require.NoError(t, os.Chdir(tmpDir))
	defer func() { _ = os.Chdir(origDir) }()

	pollCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/agent/identity":
			_, _ = w.Write([]byte(`{
				"registration_id":"reg_local_1",
				"registration_type":"service_auth",
				"claim_token":"clm_local_1",
				"claim_token_expires":"2026-12-23T00:00:00.000Z",
				"claim":{
					"user_code":"998877",
					"verification_uri":"https://dashboard.hookdeck.com/claim?claim_attempt_token=cvt_local",
					"expires_in":600,
					"interval":5
				}
			}`))
		case "/agent/token":
			pollCalls++
			t.Errorf("unexpected immediate poll before interval elapsed")
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	cfg, globalConfigPath := newAgentLoginTestConfig(t, srv.URL)
	cfg.SetLocalOnly(true)

	ctx, cancel := context.WithCancel(context.Background())
	_, err = AgentEmailLogin(ctx, cfg, "alice@example.com", false, func(claim *hookdeck.AgentClaimBlock) {
		assert.Equal(t, "998877", claim.UserCode)
		// Simulate user pressing Ctrl+C right after seeing the code.
		cancel()
	})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 0, pollCalls, "newly started claim must not fire an immediate t=0ms poll")

	localConfigPath := filepath.Join(tmpDir, ".hookdeck", "config.toml")
	info, err := os.Stat(localConfigPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())

	reloadedLocal, err := configpkg.LoadConfigFromFile(localConfigPath)
	require.NoError(t, err)
	assert.Equal(t, "reg_local_1", reloadedLocal.Profile.AgentRegistrationID)
	assert.Equal(t, "clm_local_1", reloadedLocal.Profile.AgentClaimToken)

	reloadedGlobal, err := configpkg.LoadConfigFromFile(globalConfigPath)
	require.NoError(t, err)
	assert.Empty(t, reloadedGlobal.Profile.AgentClaimToken, "--local must not write to the global config")
}

func TestAgentStartClaimRecoversWhenAlreadyClaimed(t *testing.T) {
	t.Run("recovers post-claim token on 409", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/agent/identity/claim":
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":"claimed_or_in_flight","error_description":"Already claimed"}`))
			case "/agent/token":
				_, _ = w.Write([]byte(`{
					"access_token":"recovered_post_claim_key",
					"token_type":"Bearer",
					"scope":"gateway:read",
					"identity_assertion":"jwt_recovered"
				}`))
			case hookdeck.APIPathPrefix + "/cli-auth/validate":
				_, _ = w.Write([]byte(`{
					"user_id":"usr_real",
					"user_name":"Bob",
					"user_email":"bob@example.com",
					"user_is_guest":false,
					"organization_name":"Acme",
					"organization_id":"org_1",
					"team_id":"tm_1",
					"team_name_no_org":"Default",
					"team_type":"gateway"
				}`))
			default:
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
		}))
		defer srv.Close()

		cfg, _ := newAgentLoginTestConfig(t, srv.URL)
		cfg.Profile.AgentRegistrationID = "reg_done"
		cfg.Profile.AgentClaimToken = "clm_done"
		require.NoError(t, cfg.Profile.SaveProfile())

		res, err := AgentStartClaim(context.Background(), cfg, true, nil)
		require.NoError(t, err)
		assert.Equal(t, "claimed", res.Status)
		assert.Equal(t, "Bob", res.UserName)
		assert.Equal(t, "recovered_post_claim_key", cfg.Profile.APIKey)
		assert.Empty(t, cfg.Profile.AgentClaimToken)
	})

	t.Run("surfaces 409 when attempt is merely in flight", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/agent/identity/claim":
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":"claimed_or_in_flight","error_description":"In flight"}`))
			case "/agent/token":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"authorization_pending","error_description":"Still waiting"}`))
			default:
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
		}))
		defer srv.Close()

		cfg, _ := newAgentLoginTestConfig(t, srv.URL)
		cfg.Profile.AgentRegistrationID = "reg_inflight"
		cfg.Profile.AgentClaimToken = "clm_inflight"
		require.NoError(t, cfg.Profile.SaveProfile())

		_, err := AgentStartClaim(context.Background(), cfg, true, nil)
		require.Error(t, err)
		var authErr *hookdeck.AgentAuthError
		require.ErrorAs(t, err, &authErr)
		assert.True(t, authErr.IsAlreadyClaimed())
	})
}

func TestAgentClaimAbortsIfLoggedOutWhileWaiting(t *testing.T) {
	var configPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/agent/token":
			// Simulate concurrent `hookdeck logout` in another terminal while claim completes.
			otherCfg := &configpkg.Config{ConfigFileFlag: configPath, TelemetryDisabled: true}
			otherCfg.InitConfig()
			require.NoError(t, otherCfg.Profile.RemoveProfile())

			_, _ = w.Write([]byte(`{
				"access_token":"post_claim_key_should_not_write",
				"token_type":"Bearer",
				"scope":"gateway:read"
			}`))
		case hookdeck.APIPathPrefix + "/cli-auth/validate":
			_, _ = w.Write([]byte(`{
				"user_id":"usr_real",
				"user_name":"Alice",
				"user_email":"alice@example.com",
				"user_is_guest":false,
				"organization_name":"Acme",
				"organization_id":"org_1",
				"team_id":"tm_1",
				"team_name_no_org":"Default",
				"team_type":"gateway"
			}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	var cfg *configpkg.Config
	cfg, configPath = newAgentLoginTestConfig(t, srv.URL)
	cfg.Profile.AgentRegistrationID = "reg_logout"
	cfg.Profile.AgentClaimToken = "clm_logout"
	require.NoError(t, cfg.Profile.SaveProfile())
	require.NoError(t, cfg.Profile.UseProfile())

	_, err := AgentPollClaim(context.Background(), cfg, true)
	require.ErrorIs(t, err, ErrAgentClaimSuperseded)

	reloaded, err := configpkg.LoadConfigFromFile(configPath)
	require.NoError(t, err)
	assert.Empty(t, reloaded.Profile.APIKey, "logged-out profile must not be overwritten by a superseded claim")
}

func TestAgentClaimPreservesConcurrentOtherProfileEdits(t *testing.T) {
	var configPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/agent/token":
			// Simulate another terminal saving a second named profile during the poll.
			otherCfg := &configpkg.Config{
				ConfigFileFlag:    configPath,
				TelemetryDisabled: true,
				Profile:           configpkg.Profile{Name: "staging"},
			}
			otherCfg.InitConfig()
			otherCfg.Profile.APIKey = "staging_api_key"
			otherCfg.Profile.ProjectId = "tm_staging"
			require.NoError(t, otherCfg.Profile.SaveProfile())

			_, _ = w.Write([]byte(`{
				"access_token":"post_claim_default_key",
				"token_type":"Bearer",
				"scope":"gateway:read"
			}`))
		case hookdeck.APIPathPrefix + "/cli-auth/validate":
			_, _ = w.Write([]byte(`{
				"user_id":"usr_real",
				"user_name":"Alice",
				"user_email":"alice@example.com",
				"user_is_guest":false,
				"organization_name":"Acme",
				"organization_id":"org_1",
				"team_id":"tm_1",
				"team_name_no_org":"Default",
				"team_type":"gateway"
			}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	var cfg *configpkg.Config
	cfg, configPath = newAgentLoginTestConfig(t, srv.URL)
	cfg.Profile.AgentRegistrationID = "reg_multi"
	cfg.Profile.AgentClaimToken = "clm_multi"
	require.NoError(t, cfg.Profile.SaveProfile())
	require.NoError(t, cfg.Profile.UseProfile())

	res, err := AgentPollClaim(context.Background(), cfg, true)
	require.NoError(t, err)
	assert.Equal(t, "claimed", res.Status)

	// Verify both default and concurrently written staging profiles are present on disk.
	defaultReloaded, err := configpkg.LoadConfigFromFile(configPath)
	require.NoError(t, err)
	assert.Equal(t, "post_claim_default_key", defaultReloaded.Profile.APIKey)

	stagingReloaded := &configpkg.Config{
		ConfigFileFlag:    configPath,
		TelemetryDisabled: true,
		Profile:           configpkg.Profile{Name: "staging"},
	}
	stagingReloaded.InitConfig()
	assert.Equal(t, "staging_api_key", stagingReloaded.Profile.APIKey)
	assert.Equal(t, "tm_staging", stagingReloaded.Profile.ProjectId)
}
