package login

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configpkg "github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

const (
	mintedCIKey   = "hk_test_minted_ci_key_123"
	orgAPIKey     = "org_api_key_full_access"
	projectAPIKey = "project_api_key"
)

func basicAuth(key string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(key+":"))
}

// ciServer answers the requests `hookdeck ci` makes, as the API does:
//
//   - POST /cli-auth/ci mints a CLI key for a project API key. An organization
//     API key gets 401 PROJECT_REQUIRED without a project header.
//   - GET /cli-auth/api-key describes an API key: the organization alone for an
//     organization key, the project when the request names one it can reach,
//     401 for one it can't.
//   - GET /projects lists the organization's projects, for an organization key
//     whose scopes allow it, with plain names (no "[Org]" prefix).
type ciServer struct {
	// reachable lists the projects the organization key can work in.
	reachable map[string]string
	// listDenied makes GET /projects refuse, as for a key scoped to some projects.
	listDenied bool

	mintHeaders    []string
	inspectHeaders []string
	listAuth       []string
}

func newCIServer() *ciServer {
	return &ciServer{reachable: map[string]string{"tm_prod": "Production", "tm_stage": "Staging"}}
}

func (s *ciServer) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		team := r.Header.Get("X-Hookdeck-Team-ID")
		unauthorized := func(body string) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(body))
		}
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cli-auth/ci"):
			s.mintHeaders = append(s.mintHeaders, team)
			switch auth {
			case basicAuth(projectAPIKey):
				require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
					"claimed": true, "organization_name": "Acme", "organization_id": "org_1",
					"team_id": "tm_prod", "team_name": "Production", "team_type": "gateway",
					"key": mintedCIKey, "client_id": "cl_1",
				}))
			case basicAuth(orgAPIKey):
				unauthorized(`{"code":"PROJECT_REQUIRED","status":401,"message":"This organization API key requires a project"}`)
			default:
				unauthorized(`{"code":"UNAUTHORIZED","status":401,"message":"Unauthorized"}`)
			}
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/cli-auth/api-key"):
			s.inspectHeaders = append(s.inspectHeaders, team)
			if auth != basicAuth(orgAPIKey) {
				unauthorized(`{"status":401,"message":"Unauthorized"}`)
				return
			}
			body := map[string]any{
				"organization_name": "Acme", "organization_id": "org_1", "user_name": "ci",
				"team_id": nil, "team_name_no_org": nil, "client_id": nil,
				"api_key_id": "apk_1", "org_level": true,
			}
			if team != "" {
				name, ok := s.reachable[team]
				if !ok {
					unauthorized(`{"status":401,"message":"Unauthorized"}`)
					return
				}
				body["team_id"] = team
				body["team_name_no_org"] = name
				body["team_type"] = map[string]string{"tm_prod": "gateway", "tm_stage": "outpost"}[team]
			}
			require.NoError(t, json.NewEncoder(w).Encode(body))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/projects"):
			s.listAuth = append(s.listAuth, auth)
			if s.listDenied || auth != basicAuth(orgAPIKey) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"code":"INSUFFICIENT_SCOPE","status":403,"message":"This API key lacks the projects.read scope"}`))
				return
			}
			_, _ = w.Write([]byte(`[{"id":"tm_prod","name":"Production","type":"gateway"},{"id":"tm_stage","name":"Staging","type":"outpost"},{"id":"tm_other","name":"Other","type":"gateway"}]`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/organizations/current"):
			_, _ = w.Write([]byte(`{"id":"org_1","name":"Acme"}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}
}

func ciTestConfig(t *testing.T, serverURL string) (*configpkg.Config, string) {
	t.Helper()
	return ciTestConfigWith(t, serverURL, `profile = "default"

[default]
api_key = "hk_test_old_login_key_12"
project_id = "tm_from_old_login"
project_type = "Gateway"
`)
}

func ciTestConfigWith(t *testing.T, serverURL, contents string) (*configpkg.Config, string) {
	t.Helper()
	configpkg.ResetAPIClientForTesting()
	t.Cleanup(configpkg.ResetAPIClientForTesting)
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	cfg, err := configpkg.LoadConfigFromFile(path)
	require.NoError(t, err)
	cfg.APIBaseURL = serverURL
	cfg.LogLevel = "error"
	cfg.TelemetryDisabled = true
	return cfg, path
}

func readTOML(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(raw)
}

func TestCILogin_OrgAPIKeyIsSavedAsItIsWithNoProject(t *testing.T) {
	srv := newCIServer()
	ts := httptest.NewServer(srv.handler(t))
	defer ts.Close()
	cfg, path := ciTestConfig(t, ts.URL)

	require.NoError(t, CILoginWithProject(cfg, orgAPIKey, "", ""))

	assert.Equal(t, []string{""}, srv.mintHeaders, "the mint is tried once, with no project")
	assert.Equal(t, []string{""}, srv.inspectHeaders, "then the key is inspected")
	assert.Equal(t, orgAPIKey, cfg.Profile.APIKey, "the organization key itself is kept, not a minted CLI key")
	assert.True(t, cfg.Profile.IsOrgAPIKey())
	assert.Empty(t, cfg.Profile.ProjectId)
	text := readTOML(t, path)
	assert.Contains(t, text, `api_key = '`+orgAPIKey+`'`)
	assert.Contains(t, text, `api_key_type = 'organization'`)
	assert.NotContains(t, text, "tm_from_old_login", "a project from another key must not carry over")

	// The type survives a reload, so the next command validates the key the right way.
	reloaded, err := configpkg.LoadConfigFromFile(path)
	require.NoError(t, err)
	assert.True(t, reloaded.Profile.IsOrgAPIKey())
	assert.True(t, reloaded.GetAPIClient().OrgAPIKey)
}

func TestCILogin_OrgAPIKeyWithProjectSavesSelection(t *testing.T) {
	for _, ref := range []string{"Staging", "tm_stage", "Acme/Staging"} {
		t.Run(ref, func(t *testing.T) {
			srv := newCIServer()
			ts := httptest.NewServer(srv.handler(t))
			defer ts.Close()
			cfg, path := ciTestConfig(t, ts.URL)

			require.NoError(t, CILoginWithProject(cfg, orgAPIKey, "", ref))

			assert.Equal(t, []string{""}, srv.mintHeaders, "--project selects; nothing is minted for it")
			assert.Equal(t, []string{basicAuth(orgAPIKey)}, srv.listAuth, "projects are listed with the organization key")
			assert.Equal(t, []string{"", "", "tm_stage"}, srv.inspectHeaders, "the key is checked in the project before it is saved")
			assert.Equal(t, "tm_stage", cfg.Profile.ProjectId)
			assert.Equal(t, configpkg.ProjectTypeOutpost, cfg.Profile.ProjectType)
			text := readTOML(t, path)
			assert.Contains(t, text, `project_id = 'tm_stage'`)
			assert.Contains(t, text, `project_type = 'Outpost'`)
			assert.Contains(t, text, `api_key_type = 'organization'`)
		})
	}
}

// Nothing is saved when --project can't be resolved: the old login stays usable.
func TestCILogin_OrgAPIKeyBadProjectSavesNothing(t *testing.T) {
	cases := map[string]struct {
		ref        string
		listDenied bool
		wantErr    string
	}{
		"unknown name":                           {ref: "Nope", wantErr: "not found"},
		"listed but unreachable":                 {ref: "tm_other", wantErr: "can't reach the selected project tm_other"},
		"name when the key can't list projects":  {ref: "Staging", listDenied: true, wantErr: "listing projects failed"},
		"unreachable ID when the key can't list": {ref: "tm_other", listDenied: true, wantErr: "can't reach the selected project tm_other"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := newCIServer()
			srv.listDenied = tc.listDenied
			ts := httptest.NewServer(srv.handler(t))
			defer ts.Close()
			cfg, path := ciTestConfig(t, ts.URL)
			before := readTOML(t, path)

			err := CILoginWithProject(cfg, orgAPIKey, "", tc.ref)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
			assert.Equal(t, before, readTOML(t, path))
		})
	}
}

// A key scoped to some projects may not list projects, but can still select one
// by ID once the API confirms the key reaches it.
func TestCILogin_OrgAPIKeyThatCantListSelectsByID(t *testing.T) {
	srv := newCIServer()
	srv.listDenied = true
	ts := httptest.NewServer(srv.handler(t))
	defer ts.Close()
	cfg, _ := ciTestConfig(t, ts.URL)

	require.NoError(t, CILoginWithProject(cfg, orgAPIKey, "", "tm_prod"))
	assert.Equal(t, "tm_prod", cfg.Profile.ProjectId)
	assert.Equal(t, configpkg.ProjectTypeEventGateway, cfg.Profile.ProjectType)
}

// An invalid key is refused by the mint and by the inspection; the mint's error
// is the one returned, and nothing is saved.
func TestCILogin_InvalidKeySavesNothing(t *testing.T) {
	srv := newCIServer()
	ts := httptest.NewServer(srv.handler(t))
	defer ts.Close()
	cfg, path := ciTestConfig(t, ts.URL)
	before := readTOML(t, path)

	err := CILoginWithProject(cfg, "not_a_real_key", "", "")
	require.Error(t, err)
	assert.True(t, hookdeck.IsUnauthorizedError(err))
	assert.Equal(t, before, readTOML(t, path))
}

func TestCILogin_ProjectKeyMustNameItsOwnProject(t *testing.T) {
	// The key can't list projects (core refuses it), so its own project is
	// matched from the mint response, by ID, name or Organization/Project.
	for _, ref := range []string{"Production", "tm_prod", "Acme/Production"} {
		t.Run("same project "+ref, func(t *testing.T) {
			srv := newCIServer()
			ts := httptest.NewServer(srv.handler(t))
			defer ts.Close()
			cfg, path := ciTestConfig(t, ts.URL)
			require.NoError(t, CILoginWithProject(cfg, projectAPIKey, "", ref))
			assert.Equal(t, "tm_prod", cfg.Profile.ProjectId)
			assert.Empty(t, srv.listAuth, "a bound key can't list projects, so it must not try")
			assert.Contains(t, readTOML(t, path), `project_id = 'tm_prod'`)
		})
	}
	for _, ref := range []string{"tm_stage", "Staging"} {
		t.Run("other project "+ref, func(t *testing.T) {
			srv := newCIServer()
			ts := httptest.NewServer(srv.handler(t))
			defer ts.Close()
			cfg, path := ciTestConfig(t, ts.URL)
			before := readTOML(t, path)
			err := CILoginWithProject(cfg, projectAPIKey, "", ref)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "belongs to project Production (tm_prod)")
			assert.Equal(t, before, readTOML(t, path))
		})
	}
}

// A project API key works exactly as before: one mint, and no call to the newer
// GET /cli-auth/api-key, so it doesn't depend on an API that has it.
func TestCILogin_ProjectKeyWithoutFlagUnchanged(t *testing.T) {
	srv := newCIServer()
	ts := httptest.NewServer(srv.handler(t))
	defer ts.Close()
	cfg, _ := ciTestConfig(t, ts.URL)
	require.NoError(t, CILogin(cfg, projectAPIKey, ""))
	assert.Equal(t, "tm_prod", cfg.Profile.ProjectId)
	assert.Equal(t, mintedCIKey, cfg.Profile.APIKey)
	assert.False(t, cfg.Profile.IsOrgAPIKey())
	assert.Empty(t, srv.listAuth, "no --project, no project list")
	assert.Empty(t, srv.inspectHeaders, "a project key is never inspected")
}

// A project key saved over an organization key must not keep its type, or the
// next command would validate a CLI key as an API key and fail.
func TestCILogin_ProjectKeyReplacesOrgAPIKeyType(t *testing.T) {
	srv := newCIServer()
	ts := httptest.NewServer(srv.handler(t))
	defer ts.Close()
	cfg, path := ciTestConfigWith(t, ts.URL, `profile = "default"

[default]
api_key = "`+orgAPIKey+`"
api_key_type = "organization"
project_id = "tm_stage"
`)
	require.True(t, cfg.Profile.IsOrgAPIKey())

	require.NoError(t, CILogin(cfg, projectAPIKey, ""))
	assert.False(t, cfg.Profile.IsOrgAPIKey())
	assert.NotContains(t, readTOML(t, path), "api_key_type")
}

// listen reads HOOKDECK_API_KEY and needs a key that carries a project. An
// organization key has none, so it is refused and not saved: a failed listen
// must not leave the config holding a key it just said it can't use.
func TestCILoginProjectKey_OrgAPIKeyIsRefusedUnsaved(t *testing.T) {
	srv := newCIServer()
	ts := httptest.NewServer(srv.handler(t))
	defer ts.Close()
	cfg, path := ciTestConfigWith(t, ts.URL, "profile = \"default\"\n")

	err := CILoginProjectKey(cfg, orgAPIKey, "")

	var needsProject *OrgKeyNeedsProjectError
	require.ErrorAs(t, err, &needsProject)
	assert.Equal(t, "Acme", needsProject.OrganizationName)
	assert.Empty(t, cfg.Profile.APIKey)
	assert.NotContains(t, readTOML(t, path), orgAPIKey, "the organization key is not written to config")
	assert.NotContains(t, readTOML(t, path), "api_key_type")
}

// The same key through `hookdeck ci` is still saved with no project: the
// refusal belongs to the caller that can't use it, not to the design.
func TestCILoginProjectKey_ProjectKeyIsSavedAsBefore(t *testing.T) {
	srv := newCIServer()
	ts := httptest.NewServer(srv.handler(t))
	defer ts.Close()
	cfg, path := ciTestConfigWith(t, ts.URL, "profile = \"default\"\n")

	require.NoError(t, CILoginProjectKey(cfg, projectAPIKey, ""))

	assert.Equal(t, mintedCIKey, cfg.Profile.APIKey)
	assert.Contains(t, readTOML(t, path), mintedCIKey)
}
