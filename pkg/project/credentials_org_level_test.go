package project

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	configpkg "github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/stretchr/testify/require"
)

// Each of the three checks must let an org-level `hookdeck ci` key through: it
// has no user, but it can list and switch the projects of its organization.
func TestCredentialChecks_acceptOrgLevelKey(t *testing.T) {
	newServer := func(t *testing.T) *httptest.Server {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Empty(t, r.Header.Get("X-Hookdeck-Team-ID"), "the check describes the key, not a project")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"org_level":true,"organization_id":"org_1","organization_name":"Org","team_id":null}`))
		}))
		t.Cleanup(ts.Close)
		return ts
	}

	t.Run("EnsureUserAssociatedCredentials", func(t *testing.T) {
		configpkg.ResetAPIClientForTesting()
		t.Cleanup(configpkg.ResetAPIClientForTesting)
		ts := newServer(t)
		cfg := &configpkg.Config{APIBaseURL: ts.URL, LogLevel: "error", TelemetryDisabled: true}
		cfg.Profile = configpkg.Profile{Name: "default", APIKey: "hk_test_org_level_abcdefgh", ProjectId: "tm_stale", Config: cfg}
		require.NoError(t, EnsureUserAssociatedCredentials(cfg))
	})
	t.Run("EnsureUserAssociatedClient", func(t *testing.T) {
		ts := newServer(t)
		base, _ := url.Parse(ts.URL)
		require.NoError(t, EnsureUserAssociatedClient(&hookdeck.Client{BaseURL: base, APIKey: "hk_test_org_level_abcdefgh", ProjectID: "tm_stale"}))
	})
	t.Run("CredentialsLackUserAssociation", func(t *testing.T) {
		ts := newServer(t)
		base, _ := url.Parse(ts.URL)
		scoped, err := CredentialsLackUserAssociation(&hookdeck.Client{BaseURL: base, APIKey: "hk_test_org_level_abcdefgh"})
		require.NoError(t, err)
		require.False(t, scoped)
	})
}
