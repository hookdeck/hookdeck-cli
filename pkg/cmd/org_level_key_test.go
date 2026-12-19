package cmd

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

const testOrgAPIKey = "hk_test_org_api_key_1"

// orgKeyAPI stands in for the API an organization API key talks to: it is
// described by GET /cli-auth/api-key, lists projects with plain names, and is
// minted a project-bound CLI key only when the mint names a project.
type orgKeyAPI struct {
	inspectHits int
	listHits    int
	// listFails makes GET /projects refuse, as for a key without projects.read.
	listFails bool
	// bound makes the saved key a CLI key that hookdeck ci made from a project
	// API key: validate names its project and the project list is refused.
	bound string

	mintHeaders []string
	mintAuth    []string
}

var orgKeyReachable = map[string][2]string{"tm_prod": {"Production", "gateway"}, "tm_stage": {"Staging", "outpost"}}

func (a *orgKeyAPI) server(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		team := r.Header.Get("X-Hookdeck-Team-ID")
		switch {
		case strings.HasSuffix(r.URL.Path, "/cli-auth/validate"):
			if a.bound == "" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"status":401,"message":"Unauthorized"}`))
				return
			}
			_, _ = w.Write([]byte(`{"organization_name":"Acme","team_id":"` + a.bound + `","team_name":"[Acme] Production","team_name_no_org":"Production","team_type":"gateway"}`))
		case strings.HasSuffix(r.URL.Path, "/cli-auth/api-key"):
			a.inspectHits++
			if team == "" {
				_, _ = w.Write([]byte(`{"org_level":true,"organization_name":"Acme","user_name":"ci-runner","team_id":null,"api_key_id":"apk_1"}`))
				return
			}
			project, ok := orgKeyReachable[team]
			if !ok {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"status":401,"message":"Unauthorized"}`))
				return
			}
			_, _ = w.Write([]byte(`{"org_level":true,"organization_name":"Acme","team_id":"` + team + `","team_name_no_org":"` + project[0] + `","team_type":"` + project[1] + `"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cli-auth/ci"):
			a.mintHeaders = append(a.mintHeaders, team)
			a.mintAuth = append(a.mintAuth, r.Header.Get("Authorization"))
			if team == "tm_readonly" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"code":"INSUFFICIENT_SCOPE","status":403,"message":"This API key lacks the * scope"}`))
				return
			}
			_, _ = w.Write([]byte(`{"claimed":true,"team_id":"` + team + `","team_name":"Staging","key":"hk_test_listen_key_123","client_id":"cl_1"}`))
		case strings.HasSuffix(r.URL.Path, "/projects"):
			a.listHits++
			if a.bound != "" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"status":403,"message":"This credential is scoped to a single project and cannot list all projects."}`))
				return
			}
			if a.listFails {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"code":"INSUFFICIENT_SCOPE","status":403,"message":"This API key lacks the projects.read scope"}`))
				return
			}
			_, _ = w.Write([]byte(`[{"id":"tm_prod","name":"Production","type":"gateway"},{"id":"tm_stage","name":"Staging","type":"outpost"}]`))
		case strings.HasSuffix(r.URL.Path, "/organizations/current"):
			_, _ = w.Write([]byte(`{"id":"org_1","name":"Acme"}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

// orgKeyTestConfig saves an organization API key, or, with api.bound set, a
// CLI key bound to one project.
func orgKeyTestConfig(t *testing.T, api *orgKeyAPI, projectLine string) (*config.Config, string) {
	t.Helper()
	key := "api_key = \"" + testOrgAPIKey + "\"\napi_key_type = \"organization\"\n"
	if api.bound != "" {
		key = "api_key = \"hk_test_bound_cli_key_1\"\n"
	}
	return testConfigWith(t, api.server(t).URL, "profile = \"default\"\n\n[default]\n"+key+projectLine)
}

func testConfigWith(t *testing.T, apiBase, contents string) (*config.Config, string) {
	t.Helper()
	config.ResetAPIClientForTesting()
	t.Cleanup(config.ResetAPIClientForTesting)
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	cfg, err := config.LoadConfigFromFile(path)
	require.NoError(t, err)
	cfg.APIBaseURL = apiBase
	cfg.LogLevel = "error"
	cfg.TelemetryDisabled = true
	cfg.Profile.Config = cfg
	return cfg, path
}

func TestResolveProjectFlag_ByNameOverridesWithoutSaving(t *testing.T) {
	for _, ref := range []string{"Staging", "Acme/Staging", "tm_stage"} {
		t.Run(ref, func(t *testing.T) {
			api := &orgKeyAPI{}
			cfg, path := orgKeyTestConfig(t, api, "project_id = \"tm_prod\"\nproject_type = \"Gateway\"\n")
			cfg.ProjectFlag = ref

			require.NoError(t, resolveProjectFlag(cfg))

			assert.Equal(t, "tm_stage", cfg.Profile.ProjectId)
			assert.Equal(t, config.ProjectTypeOutpost, cfg.Profile.ProjectType)
			assert.Equal(t, "tm_stage", cfg.GetAPIClient().ProjectID, "requests go to the overriding project")
			assert.True(t, cfg.GetAPIClient().OrgAPIKey)

			// A command that saves the profile must still leave config on tm_prod.
			require.NoError(t, cfg.Profile.SaveProfile())
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Contains(t, string(raw), "tm_prod")
			assert.NotContains(t, string(raw), "tm_stage")
			assert.Contains(t, string(raw), "api_key_type = 'organization'")
		})
	}
}

func TestResolveProjectFlag_Refusals(t *testing.T) {
	t.Run("unknown name", func(t *testing.T) {
		api := &orgKeyAPI{}
		cfg, _ := orgKeyTestConfig(t, api, "project_id = \"tm_prod\"\n")
		cfg.ProjectFlag = "Nope"
		require.Error(t, resolveProjectFlag(cfg))
		assert.Equal(t, "tm_prod", cfg.Profile.ProjectId, "a failed lookup leaves the selected project alone")
	})
	t.Run("list fails and the value is a name", func(t *testing.T) {
		api := &orgKeyAPI{listFails: true}
		cfg, _ := orgKeyTestConfig(t, api, "")
		cfg.ProjectFlag = "Staging"
		err := resolveProjectFlag(cfg)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "listing projects failed")
		assert.False(t, cfg.Profile.ProjectOverridden())
	})
	t.Run("list fails and the ID is unreachable", func(t *testing.T) {
		api := &orgKeyAPI{listFails: true}
		cfg, _ := orgKeyTestConfig(t, api, "")
		cfg.ProjectFlag = "tm_other"
		require.Error(t, resolveProjectFlag(cfg), "an ID the key can't be shown to reach is not used blind")
		assert.Empty(t, cfg.Profile.ProjectId)
	})
}

// An organization key whose scopes don't let it list projects can still name a
// project by ID, once the API says the key reaches it.
func TestResolveProjectFlag_OrgKeyThatCantListUsesID(t *testing.T) {
	api := &orgKeyAPI{listFails: true}
	cfg, _ := orgKeyTestConfig(t, api, "")
	cfg.ProjectFlag = "tm_stage"
	require.NoError(t, resolveProjectFlag(cfg))
	assert.Equal(t, "tm_stage", cfg.Profile.ProjectId)
	assert.Equal(t, config.ProjectTypeOutpost, cfg.Profile.ProjectType)
}

// A key from hookdeck ci with a project API key can't list projects, and the API
// ignores the project header for it. --project naming another project must be
// refused, not silently run in the key's own project.
func TestResolveProjectFlag_BoundKey(t *testing.T) {
	for _, ref := range []string{"tm_prod", "Production", "Acme/Production"} {
		t.Run("own project "+ref, func(t *testing.T) {
			api := &orgKeyAPI{bound: "tm_prod"}
			cfg, _ := orgKeyTestConfig(t, api, "project_id = \"tm_prod\"\n")
			cfg.ProjectFlag = ref
			require.NoError(t, resolveProjectFlag(cfg))
			assert.Equal(t, "tm_prod", cfg.Profile.ProjectId)
			assert.Equal(t, config.ProjectTypeEventGateway, cfg.Profile.ProjectType)
		})
	}
	for _, ref := range []string{"tm_other", "Staging"} {
		t.Run("other project "+ref, func(t *testing.T) {
			api := &orgKeyAPI{bound: "tm_prod"}
			cfg, _ := orgKeyTestConfig(t, api, "project_id = \"tm_prod\"\n")
			cfg.ProjectFlag = ref
			err := resolveProjectFlag(cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "works only in project Production (tm_prod)")
			assert.False(t, cfg.Profile.ProjectOverridden())
		})
	}
}

// `hookdeck ci --project` must reach ci's own flag (saved), not the root flag
// (one invocation only). Cobra lets a local flag shadow a persistent one.
func TestCIProjectFlagShadowsRootFlag(t *testing.T) {
	ci := newCICmd()
	root := rootCmd
	sub := ci.cmd
	require.NotNil(t, sub.Flags().Lookup("project"))
	require.NotNil(t, root.PersistentFlags().Lookup("project"))

	// Parse as cobra does: the command's own flags plus the inherited ones.
	fs := sub.Flags()
	fs.AddFlagSet(root.PersistentFlags())
	require.NoError(t, fs.Parse([]string{"--project", "Staging"}))
	assert.Equal(t, "Staging", ci.project)
	assert.Empty(t, Config.ProjectFlag, "the root flag stays unset")
}

func TestRequireProjectForOrgLevelKey(t *testing.T) {
	t.Run("organization key, no project", func(t *testing.T) {
		api := &orgKeyAPI{}
		cfg, _ := orgKeyTestConfig(t, api, "")
		require.ErrorIs(t, requireProjectForOrgLevelKey(cfg), errOrgLevelKeyNoProject)
		assert.Zero(t, api.inspectHits, "the saved key type answers it without a request")
	})
	t.Run("organization key, project selected", func(t *testing.T) {
		api := &orgKeyAPI{}
		cfg, _ := orgKeyTestConfig(t, api, "project_id = \"tm_prod\"\n")
		require.NoError(t, requireProjectForOrgLevelKey(cfg))
	})
	t.Run("login key, no project", func(t *testing.T) {
		cfg, _ := testConfigWith(t, "http://127.0.0.1:1", "profile = \"default\"\n\n[default]\napi_key = \"hk_test_login_key_123\"\n")
		require.NoError(t, requireProjectForOrgLevelKey(cfg))
	})
}

// listen swaps the organization key for a CLI key bound to the selected project,
// for this run only: the websocket accepts CLI keys, not API keys.
func TestUseListenKeyForOrgAPIKey(t *testing.T) {
	t.Run("organization key", func(t *testing.T) {
		api := &orgKeyAPI{}
		cfg, path := orgKeyTestConfig(t, api, "project_id = \"tm_stage\"\n")
		before, err := os.ReadFile(path)
		require.NoError(t, err)

		require.NoError(t, useListenKeyForOrgAPIKey(cfg))

		assert.Equal(t, []string{"tm_stage"}, api.mintHeaders, "the mint names the selected project")
		assert.Equal(t, []string{"Basic " + base64.StdEncoding.EncodeToString([]byte(testOrgAPIKey+":"))}, api.mintAuth)
		assert.Equal(t, "hk_test_listen_key_123", cfg.Profile.APIKey)
		assert.False(t, cfg.Profile.IsOrgAPIKey())
		assert.Equal(t, "hk_test_listen_key_123", cfg.GetAPIClient().APIKey)
		assert.False(t, cfg.GetAPIClient().OrgAPIKey)
		after, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, string(before), string(after), "the organization key stays the one on disk")
	})
	t.Run("key without full access to the project", func(t *testing.T) {
		api := &orgKeyAPI{}
		cfg, _ := orgKeyTestConfig(t, api, "project_id = \"tm_readonly\"\n")
		err := useListenKeyForOrgAPIKey(cfg)
		require.Error(t, err)
		var actionable *actionableError
		require.ErrorAs(t, err, &actionable, "the API's refusal must not be rewritten as an invalid key")
		assert.Contains(t, err.Error(), "full access to the project")
		assert.Equal(t, testOrgAPIKey, cfg.Profile.APIKey)
	})
	t.Run("CLI key: nothing to swap", func(t *testing.T) {
		api := &orgKeyAPI{bound: "tm_prod"}
		cfg, _ := orgKeyTestConfig(t, api, "project_id = \"tm_prod\"\n")
		require.NoError(t, useListenKeyForOrgAPIKey(cfg))
		assert.Empty(t, api.mintHeaders)
	})
}

func TestPrintOrgLevelWhoami(t *testing.T) {
	response := &hookdeck.ValidateAPIKeyResponse{OrgLevel: true, OrganizationName: "Acme", UserName: "ci-runner"}

	t.Run("no project", func(t *testing.T) {
		var out bytes.Buffer
		called := false
		require.NoError(t, printOrgLevelWhoami(&out, response, "", func() (*hookdeck.ValidateAPIKeyResponse, error) {
			called = true
			return nil, nil
		}))
		assert.False(t, called)
		assert.Contains(t, out.String(), "Using an organization API key (ci-runner) in organization Acme")
		assert.Contains(t, out.String(), "No project selected")
	})
	t.Run("key with no label", func(t *testing.T) {
		var out bytes.Buffer
		unlabelled := &hookdeck.ValidateAPIKeyResponse{OrgLevel: true, OrganizationName: "Acme"}
		require.NoError(t, printOrgLevelWhoami(&out, unlabelled, "", nil))
		assert.Contains(t, out.String(), "Using an organization API key in organization Acme")
	})
	t.Run("project reachable", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, printOrgLevelWhoami(&out, response, "tm_stage", func() (*hookdeck.ValidateAPIKeyResponse, error) {
			return &hookdeck.ValidateAPIKeyResponse{OrgLevel: true, ProjectID: "tm_stage", ProjectName: "Staging", ProjectType: "outpost"}, nil
		}))
		assert.Contains(t, out.String(), "Selected project: Staging (tm_stage)")
		assert.Contains(t, out.String(), "Project type: Outpost")
	})
	t.Run("project unreachable", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, printOrgLevelWhoami(&out, response, "tm_gone", func() (*hookdeck.ValidateAPIKeyResponse, error) {
			return nil, errors.New("this organization key can't reach the selected project tm_gone")
		}))
		assert.Contains(t, out.String(), "Warning: this organization key can't reach the selected project tm_gone")
	})
}

// --project is resolved while cobra initialises, before any command runs. A
// failure there must reach the user the way a failed command's error does: the
// same stream and the same rewriting of a 401. It used to print "Error: ..."
// itself and exit, so a 401 reached the user as raw API text.
func TestApplyProjectFlag_FailureGoesThroughExecuteErrorHandling(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"status":401,"message":"Unauthorized"}`))
	}))
	t.Cleanup(ts.Close)
	cfg, _ := testConfigWith(t, ts.URL, "profile = \"default\"\n\n[default]\napi_key = \""+testOrgAPIKey+"\"\napi_key_type = \"organization\"\n")
	cfg.ProjectFlag = "Staging"

	old := Config
	oldOut, oldErr, oldExit := execStdout, execStderr, exitProcess
	t.Cleanup(func() { Config = old; execStdout, execStderr, exitProcess = oldOut, oldErr, oldExit })
	Config = *cfg
	var out, errOut bytes.Buffer
	var exitCode int
	execStdout, execStderr, exitProcess = &out, &errOut, func(code int) { exitCode = code }

	applyProjectFlag()

	assert.Equal(t, 1, exitCode)
	assert.Contains(t, out.String(), "Authentication failed", "a 401 is mapped as Execute maps it")
	assert.NotContains(t, out.String(), "Error: ")
}

// A request in a project the key can't reach comes back as a
// ProjectUnreachableError wrapping the API's 401. Execute must show its message,
// not "your API key is invalid or expired", even when a command has wrapped it.
func TestReportExecuteError_UnreachableProjectIsNotAnInvalidKey(t *testing.T) {
	oldOut, oldErr, oldExit := execStdout, execStderr, exitProcess
	t.Cleanup(func() { execStdout, execStderr, exitProcess = oldOut, oldErr, oldExit })
	var out, errOut bytes.Buffer
	execStdout, execStderr, exitProcess = &out, &errOut, func(int) {}

	apiErr := &hookdeck.APIError{StatusCode: http.StatusUnauthorized, Message: "Unauthorized"}
	reportExecuteError(rootCmd, fmt.Errorf("failed to list connections: %w", &hookdeck.ProjectUnreachableError{ProjectID: "tm_limited", Err: apiErr}))

	assert.Contains(t, out.String(), "can't reach the selected project tm_limited")
	assert.Contains(t, out.String(), "--project")
	assert.NotContains(t, out.String(), "invalid or expired")
}
