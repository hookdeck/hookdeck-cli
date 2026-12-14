package cmd

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A 401 from an organization route means the sign-in has no role there, not
// that the key expired. Every command that calls one is checked, because each
// wraps its own error.
func TestOrgRoutes_unauthorizedExplainsWhichSignIn(t *testing.T) {
	cases := map[string]struct {
		role string
		run  func() error
	}{
		"organization get": {"viewer", func() error { c := newOrganizationGetCmd(); return c.run(c.cmd, nil) }},
		"organization update": {"admin", func() error {
			c := newOrganizationUpdateCmd()
			_ = c.cmd.Flags().Set("name", "x")
			return c.run(c.cmd, nil)
		}},
		"api-key list": {"admin", func() error { c := newAPIKeyListCmd(); return c.run(c.cmd, nil) }},
		"api-key create": {"admin", func() error {
			c := newAPIKeyCreateCmd()
			_ = c.cmd.Flags().Set("type", "organization")
			_ = c.cmd.Flags().Set("label", "ci")
			_ = c.cmd.Flags().Set("force", "true")
			return c.run(c.cmd, nil)
		}},
		"api-key update": {"admin", func() error {
			c := newAPIKeyUpdateCmd()
			_ = c.cmd.Flags().Set("scopes", "gateway.events.read")
			return c.run(c.cmd, []string{"apk_1"})
		}},
		"api-key roll": {"admin", func() error {
			c := newAPIKeyRollCmd()
			_ = c.cmd.Flags().Set("force", "true")
			return c.run(c.cmd, []string{"apk_1"})
		}},
		"api-key delete": {"admin", func() error {
			c := newAPIKeyDeleteCmd()
			_ = c.cmd.Flags().Set("force", "true")
			return c.run(c.cmd, []string{"apk_1"})
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"handled":true,"status":401,"message":"Unauthorized"}`))
			}))
			t.Cleanup(ts.Close)
			useKeyAPI(t, ts, "tm_prod")

			err := tc.run()
			require.Error(t, err)
			var actionable *actionableError
			require.ErrorAs(t, err, &actionable, "Execute must not swap this for the generic expired-key text")
			assert.Contains(t, err.Error(), "hookdeck login as an organization "+tc.role)
			assert.Contains(t, err.Error(), "organization API key")
		})
	}
}

// Any other failure keeps the API's own message, unwrapped by the 401 text.
func TestOrgRoutes_otherErrorsPassThrough(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"handled":true,"status":422,"message":"name is too long"}`))
	}))
	t.Cleanup(ts.Close)
	useKeyAPI(t, ts, "tm_prod")

	c := newOrganizationUpdateCmd()
	require.NoError(t, c.cmd.Flags().Set("name", "x"))
	err := c.run(c.cmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name is too long")
	assert.NotContains(t, err.Error(), "can't manage the organization")
}
