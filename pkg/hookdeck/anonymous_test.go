package hookdeck

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOnlyFirstActivationSendsExplicitCampaignFields(t *testing.T) {
	t.Setenv("HOOKDECK_UTM_SOURCE", " docs ")
	t.Setenv("HOOKDECK_UTM_MEDIUM", "")
	t.Setenv("HOOKDECK_UTM_TERM", "  ")
	t.Setenv("HOOKDECK_UTM_CONTENT", strings.Repeat("x", 300))
	t.Setenv("HOOKDECK_UTM_CAMPAIGN", "spring")
	t.Setenv("HOOKDECK_GCLID", "omit")
	t.Setenv("HOOKDECK_REFERRER", "https://docs.example.com/path?private=123")
	for _, tc := range []struct {
		name, claim, optOut string
		disabled, want      bool
	}{
		{"first", "", "", false, true},
		{"resume", "saved-proof", "", false, false},
		{"opt out", "", "1", false, false},
		{"configured opt out", "", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOOKDECK_CLI_TELEMETRY_DISABLED", tc.optOut)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload struct {
					Attribution map[string]string `json:"attribution"`
				}
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
				if tc.want {
					assert.Equal(t, map[string]string{"utm_source": "docs", "utm_campaign": "spring", "utm_content": strings.Repeat("x", 255), "referrer": "docs.example.com"}, payload.Attribution)
				} else {
					assert.Nil(t, payload.Attribution)
				}
				_, _ = w.Write([]byte(`{"registration_id":"reg_test","claim_token":"saved-proof","product":"inspect","team_id":"tm_test","access_token":"restricted-test"}`))
			}))
			defer srv.Close()
			base, err := url.Parse(srv.URL)
			require.NoError(t, err)
			client := Client{BaseURL: base, TelemetryDisabled: tc.disabled}
			_, err = client.ProvisionAnonymousProduct(t.Context(), ProductInspect, tc.claim)
			require.NoError(t, err)
			if tc.claim == "" {
				_, err = client.RegisterAnonymousAgent(t.Context())
				require.NoError(t, err)
			}
		})
	}
}
