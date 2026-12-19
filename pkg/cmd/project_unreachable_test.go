package cmd

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
)

// An organization API key whose selected project was deleted, or is outside its
// scopes and grants, gets a 401 from GET /cli-auth/api-key with the project
// named. The command must say the project is out of reach, not that the key is
// invalid: Execute rewrites a bare 401 into "sign in again", which can't help.
// gateway and outpost each wrap the error themselves, so each is checked.
func TestRequireProject_unreachableProjectExplained(t *testing.T) {
	cases := map[string]func(*config.Config) error{
		"gateway": requireGatewayProject,
		"outpost": requireOutpostProject,
	}
	for name, require_ := range cases {
		t.Run(name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "/cli-auth/api-key") {
					t.Fatalf("unexpected request %s", r.URL.Path)
				}
				if r.Header.Get("X-Hookdeck-Team-ID") != "" {
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"status":401,"message":"Unauthorized"}`))
					return
				}
				_, _ = w.Write([]byte(`{"org_level":true,"organization_name":"Acme","team_id":null}`))
			}))
			t.Cleanup(ts.Close)
			// A selected project with no stored type, so the command asks the API.
			cfg, _ := testConfigWith(t, ts.URL, "profile = \"default\"\n\n[default]\napi_key = \""+testOrgAPIKey+"\"\napi_key_type = \"organization\"\nproject_id = \"tm_deleted\"\n")

			err := require_(cfg)
			require.Error(t, err)
			var actionable *actionableError
			require.ErrorAs(t, err, &actionable, "Execute must not swap this for the generic expired-key text")
			assert.Contains(t, err.Error(), "can't reach the selected project tm_deleted")
			assert.Contains(t, err.Error(), "--project")
		})
	}
}
