package cmd

import (
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestShouldExchangeEnvAPIKey covers the precedence rule behind #334. listen
// ignored HOOKDECK_API_KEY entirely and fell through to a guest account, so
// traffic arrived locally but in a throwaway project. The env var must now
// authenticate — but only when nothing better already has, so an existing login
// is never repointed by a stray shell variable.
func TestShouldExchangeEnvAPIKey(t *testing.T) {
	tests := []struct {
		name          string
		currentAPIKey string
		guestURL      string
		envKey        string
		want          bool
	}{
		{
			name:          "no credential and env var set: exchange",
			currentAPIKey: "",
			envKey:        "proj_api_key",
			want:          true,
		},
		{
			name:          "no credential and no env var: leave guest fallback reachable",
			currentAPIKey: "",
			envKey:        "",
			want:          false,
		},
		{
			name:          "stored login wins over the env var",
			currentAPIKey: "cli_stored_key",
			envKey:        "proj_api_key",
			want:          false,
		},
		{
			name:          "--cli-key wins over the env var",
			currentAPIKey: "cli_key_from_flag",
			envKey:        "proj_api_key",
			want:          false,
		},
		{
			// GuestLogin persists its key, so after one guest run Profile.APIKey
			// is non-empty. Treating that as a real login would leave every later
			// run on the throwaway project despite an exported Project API key —
			// #334 again, one run later.
			name:          "guest profile does NOT win over the env var",
			currentAPIKey: "cli_guest_key",
			guestURL:      "https://console.hookdeck.com/e/2v20grezcbj6yw",
			envKey:        "proj_api_key",
			want:          true,
		},
		{
			name:          "guest profile with no env var is left alone",
			currentAPIKey: "cli_guest_key",
			guestURL:      "https://console.hookdeck.com/e/2v20grezcbj6yw",
			envKey:        "",
			want:          false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want,
				shouldExchangeEnvAPIKey(tt.currentAPIKey, tt.guestURL, tt.envKey))
		})
	}
}

// TestEnvAPIKeyReadsAndTrims guards the reader itself. A trailing newline from
// `export HOOKDECK_API_KEY=$(cat key.txt)` must not become a credential, and an
// all-whitespace value must be treated as absent rather than exchanged.
func TestEnvAPIKeyReadsAndTrims(t *testing.T) {
	t.Setenv("HOOKDECK_API_KEY", "  proj_key_with_spaces\n")
	assert.Equal(t, "proj_key_with_spaces", envAPIKey())

	t.Setenv("HOOKDECK_API_KEY", "   ")
	assert.Empty(t, envAPIKey(), "a whitespace-only value must not trigger an exchange")
	assert.False(t, shouldExchangeEnvAPIKey("", "", envAPIKey()))

	os.Unsetenv("HOOKDECK_API_KEY")
	assert.Empty(t, envAPIKey())
}

// TestEnvAPIKeyIsInjectable guards the seam applyEnvAPIKey depends on.
func TestEnvAPIKeyIsInjectable(t *testing.T) {
	original := envAPIKey
	t.Cleanup(func() { envAPIKey = original })

	envAPIKey = func() string { return "proj_injected" }
	assert.True(t, shouldExchangeEnvAPIKey("", "", envAPIKey()))
}

// HOOKDECK_API_KEY holding an organization API key, with no saved key: listen
// can't run without a project, so it says so, names how to give it one, and
// saves nothing. It used to save the key as an organization key and then fail
// with "no project selected" while the error text said only project keys work.
func TestApplyEnvAPIKey_OrgKeyNeedsProjectAndIsNotSaved(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cli-auth/ci"):
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"PROJECT_REQUIRED","status":401,"message":"This organization API key requires a project"}`))
		case strings.HasSuffix(r.URL.Path, "/cli-auth/api-key"):
			_, _ = w.Write([]byte(`{"org_level":true,"organization_name":"Acme","user_name":"ci","team_id":null,"api_key_id":"apk_1"}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(ts.Close)
	cfg, path := testConfigWith(t, ts.URL, "profile = \"default\"\n")

	old := Config
	t.Cleanup(func() { Config = old })
	Config = *cfg
	original := envAPIKey
	t.Cleanup(func() { envAPIKey = original })
	envAPIKey = func() string { return testOrgAPIKey }

	err := (&listenCmd{}).applyEnvAPIKey()

	require.Error(t, err)
	var actionable *actionableError
	require.ErrorAs(t, err, &actionable, "Execute must keep this text, not swap in the generic one")
	assert.Contains(t, err.Error(), "organization API key for Acme")
	assert.Contains(t, err.Error(), "Nothing was saved")
	assert.Contains(t, err.Error(), "hookdeck ci --api-key $HOOKDECK_API_KEY --project")
	assert.NotContains(t, err.Error(), "must be a Project API key", "the old text said only project keys work")
	assert.Empty(t, Config.Profile.APIKey)
	raw, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	assert.NotContains(t, string(raw), testOrgAPIKey, "a failed listen must not write the key to config")
}
