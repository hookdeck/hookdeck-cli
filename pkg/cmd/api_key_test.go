package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
)

const cmdTestSecret = "hd_live_CMD_SECRET_xyz"

// keyAPI is a stub of the API key and organization routes that records what it
// was sent.
type keyAPI struct {
	requests []keyAPIRequest
}

type keyAPIRequest struct {
	method, path, team string
	body               map[string]interface{}
}

func (a *keyAPI) server(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		req := keyAPIRequest{method: r.Method, path: r.URL.Path, team: r.Header.Get("X-Hookdeck-Team-ID")}
		if len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, &req.body))
		}
		a.requests = append(a.requests, req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/projects"):
			_, _ = w.Write([]byte(`[{"id":"tm_prod","name":"[Acme] Production","type":"gateway"},{"id":"tm_stage","name":"[Acme] Staging","type":"gateway"}]`))
		case strings.HasSuffix(r.URL.Path, "/organizations/current"):
			name := "Acme"
			if n, ok := req.body["name"].(string); ok {
				name = n
			}
			_, _ = w.Write([]byte(`{"id":"org_1","name":"` + name + `","slug":"acme","sandbox":false,"mfa_required":true,"domains":["acme.com"]}`))
		case r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[{"id":"apk_1","label":"app","team_id":"tm_prod","key":"` + cmdTestSecret + `","scopes":["*"],"key_fingerprint":"fp1"}]`))
		case r.Method == http.MethodDelete:
			_, _ = w.Write([]byte(`{"id":"apk_1"}`))
		default:
			_, _ = w.Write([]byte(`{"id":"apk_1","label":"app","team_id":null,"key":"` + cmdTestSecret + `","scopes":["*"],"key_fingerprint":"fp1"}`))
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

// keyRequests returns the requests other than the project list that --grants
// and --project may need.
func (a *keyAPI) keyRequests() []keyAPIRequest {
	var out []keyAPIRequest
	for _, r := range a.requests {
		if !strings.HasSuffix(r.path, "/projects") {
			out = append(out, r)
		}
	}
	return out
}

func useKeyAPI(t *testing.T, ts *httptest.Server, projectID string) {
	t.Helper()
	old := Config
	t.Cleanup(func() { Config = old })
	config.ResetAPIClientForTesting()
	t.Cleanup(config.ResetAPIClientForTesting)
	Config = config.Config{}
	Config.LogLevel = "info"
	Config.TelemetryDisabled = true
	Config.APIBaseURL = ts.URL
	Config.Profile.APIKey = "hk_test_key_123456789"
	Config.Profile.ProjectId = projectID
}

// captureStdoutErr runs fn and returns what it printed to os.Stdout.
func captureStdoutErr(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	old := os.Stdout
	os.Stdout = w
	runErr := fn()
	os.Stdout = old
	require.NoError(t, w.Close())
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(out), runErr
}

func TestAPIKeyList_neverPrintsSecrets(t *testing.T) {
	for _, output := range []string{"", "json"} {
		t.Run("output="+output, func(t *testing.T) {
			api := &keyAPI{}
			useKeyAPI(t, api.server(t), "tm_prod")
			lc := newAPIKeyListCmd()
			if output != "" {
				require.NoError(t, lc.cmd.Flags().Set("output", output))
			}
			out, err := captureStdoutErr(t, func() error { return lc.run(lc.cmd, nil) })
			require.NoError(t, err)
			assert.Contains(t, out, "apk_1", "the stub's key is listed, so the check below means something")
			assert.NotContains(t, out, cmdTestSecret)
		})
	}
}

func TestAPIKeyCreate_printsSecretOnce(t *testing.T) {
	for _, output := range []string{"", "json"} {
		t.Run("output="+output, func(t *testing.T) {
			api := &keyAPI{}
			useKeyAPI(t, api.server(t), "")
			cc := newAPIKeyCreateCmd()
			require.NoError(t, cc.cmd.Flags().Set("type", "organization"))
			require.NoError(t, cc.cmd.Flags().Set("label", "ci"))
			require.NoError(t, cc.cmd.Flags().Set("force", "true"))
			if output != "" {
				require.NoError(t, cc.cmd.Flags().Set("output", output))
			}
			out, err := captureStdoutErr(t, func() error { return cc.run(cc.cmd, nil) })
			require.NoError(t, err)
			assert.Equal(t, 1, strings.Count(out, cmdTestSecret))
		})
	}
}

// Without --force and without a terminal to confirm in, nothing is created.
func TestAPIKeyWrites_needConfirmation(t *testing.T) {
	withTerminal(t, false)
	cases := map[string]func() error{
		"create": func() error {
			cc := newAPIKeyCreateCmd()
			_ = cc.cmd.Flags().Set("type", "organization")
			_ = cc.cmd.Flags().Set("label", "ci")
			return cc.run(cc.cmd, nil)
		},
		"roll": func() error {
			rc := newAPIKeyRollCmd()
			return rc.run(rc.cmd, []string{"apk_1"})
		},
		"delete": func() error {
			dc := newAPIKeyDeleteCmd()
			return dc.run(dc.cmd, []string{"apk_1"})
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			api := &keyAPI{}
			useKeyAPI(t, api.server(t), "")
			err := run()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "--force")
			assert.Empty(t, api.keyRequests(), "no request without confirmation")
		})
	}
}

// Every command that asks for confirmation skips it with --force, as the
// CLI's delete commands do: one flag across the CLI, so a script doesn't need
// to know which command takes which.
func TestAPIKeyCommands_skipConfirmationWithForce(t *testing.T) {
	cmds := map[string]*cobra.Command{
		"create": newAPIKeyCreateCmd().cmd,
		"roll":   newAPIKeyRollCmd().cmd,
		"delete": newAPIKeyDeleteCmd().cmd,
	}
	for name, cmd := range cmds {
		t.Run(name, func(t *testing.T) {
			force := cmd.Flags().Lookup("force")
			require.NotNil(t, force, "--force should be registered")
			assert.False(t, force.Hidden, "--force should be listed in help")
			assert.Nil(t, cmd.Flags().Lookup("yes"), "--yes should not be registered")
			assert.Nil(t, cmd.Flags().ShorthandLookup("y"), "-y should not be registered")
		})
	}
}

func TestAPIKeyCreate_bodies(t *testing.T) {
	cases := []struct {
		name     string
		project  string
		flags    map[string]string
		wantBody map[string]interface{}
		wantErr  string
	}{
		{
			name:     "project key uses the selected project",
			project:  "tm_prod",
			flags:    map[string]string{"type": "project", "label": "app"},
			wantBody: map[string]interface{}{"type": "project", "label": "app", "team_id": "tm_prod"},
		},
		{
			name:    "project key with no project selected",
			flags:   map[string]string{"type": "project", "label": "app"},
			wantErr: "needs a project",
		},
		{
			name:     "organization key never sends the selected project",
			project:  "tm_prod",
			flags:    map[string]string{"type": "organization", "label": "ci", "scopes": "gateway.events.read, gateway.requests.read"},
			wantBody: map[string]interface{}{"type": "organization", "label": "ci", "scopes": []interface{}{"gateway.events.read", "gateway.requests.read"}},
		},
		{
			name:     "grants by name and ID",
			flags:    map[string]string{"type": "organization", "label": "ci", "grants": "Staging,tm_prod"},
			wantBody: map[string]interface{}{"type": "organization", "label": "ci", "grants": map[string]interface{}{"tm_stage": true, "tm_prod": true}},
		},
		{
			name:    "grants with an unknown name",
			flags:   map[string]string{"type": "organization", "label": "ci", "grants": "Nope"},
			wantErr: "not found",
		},
		{
			name:    "grants on a project key",
			project: "tm_prod",
			flags:   map[string]string{"type": "project", "label": "app", "grants": "tm_prod"},
			wantErr: "--grants is for organization keys",
		},
		{
			name:    "bad type",
			flags:   map[string]string{"type": "team", "label": "app"},
			wantErr: "invalid --type",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := &keyAPI{}
			useKeyAPI(t, api.server(t), tc.project)
			cc := newAPIKeyCreateCmd()
			for k, v := range tc.flags {
				require.NoError(t, cc.cmd.Flags().Set(k, v))
			}
			require.NoError(t, cc.cmd.Flags().Set("force", "true"))
			_, err := captureStdoutErr(t, func() error { return cc.run(cc.cmd, nil) })
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				assert.Empty(t, api.keyRequests())
				return
			}
			require.NoError(t, err)
			reqs := api.keyRequests()
			require.Len(t, reqs, 1)
			assert.Equal(t, "POST", reqs[0].method)
			assert.Equal(t, tc.wantBody, reqs[0].body)
		})
	}
}

func TestAPIKeyUpdate_bodies(t *testing.T) {
	cases := []struct {
		name     string
		flags    map[string]string
		wantBody map[string]interface{}
		wantErr  string
	}{
		{"scopes", map[string]string{"scopes": "gateway.events.read"}, map[string]interface{}{"scopes": []interface{}{"gateway.events.read"}}, ""},
		{"grants, json output", map[string]string{"grants": "Production", "output": "json"}, map[string]interface{}{"grants": map[string]interface{}{"tm_prod": true}}, ""},
		{"all projects", map[string]string{"all-projects": "true"}, map[string]interface{}{"grants": map[string]interface{}{}}, ""},
		{"nothing to update", map[string]string{}, nil, "no updates specified"},
		{"grants and all projects", map[string]string{"grants": "tm_prod", "all-projects": "true"}, nil, "can't be used together"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := &keyAPI{}
			useKeyAPI(t, api.server(t), "")
			uc := newAPIKeyUpdateCmd()
			for k, v := range tc.flags {
				require.NoError(t, uc.cmd.Flags().Set(k, v))
			}
			out, err := captureStdoutErr(t, func() error { return uc.run(uc.cmd, []string{"apk_1"}) })
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				assert.Empty(t, api.keyRequests())
				return
			}
			require.NoError(t, err)
			reqs := api.keyRequests()
			require.Len(t, reqs, 1)
			assert.Equal(t, "PUT", reqs[0].method)
			assert.Equal(t, tc.wantBody, reqs[0].body)
			assert.NotContains(t, out, cmdTestSecret, "update doesn't change the secret, so it isn't printed")
		})
	}
}

func TestAPIKeyRoll_delay(t *testing.T) {
	for delay, want := range map[string]float64{"": 3600, "0": 0, "1h": 3600, "24h": 86400} {
		t.Run("delay="+delay, func(t *testing.T) {
			api := &keyAPI{}
			useKeyAPI(t, api.server(t), "")
			rc := newAPIKeyRollCmd()
			if delay != "" {
				require.NoError(t, rc.cmd.Flags().Set("delay", delay))
			}
			require.NoError(t, rc.cmd.Flags().Set("force", "true"))
			out, err := captureStdoutErr(t, func() error { return rc.run(rc.cmd, []string{"apk_1"}) })
			require.NoError(t, err)
			reqs := api.keyRequests()
			require.Len(t, reqs, 1)
			assert.True(t, strings.HasSuffix(reqs[0].path, "/api-keys/apk_1/roll"))
			assert.Equal(t, map[string]interface{}{"delay_sec": want}, reqs[0].body)
			assert.Contains(t, out, cmdTestSecret)
		})
	}
	t.Run("invalid delay", func(t *testing.T) {
		api := &keyAPI{}
		useKeyAPI(t, api.server(t), "")
		rc := newAPIKeyRollCmd()
		require.NoError(t, rc.cmd.Flags().Set("delay", "2h"))
		require.NoError(t, rc.cmd.Flags().Set("force", "true"))
		err := rc.run(rc.cmd, []string{"apk_1"})
		require.Error(t, err)
		assert.Empty(t, api.keyRequests())
	})
}

func TestOrganizationCommands(t *testing.T) {
	t.Run("get", func(t *testing.T) {
		api := &keyAPI{}
		useKeyAPI(t, api.server(t), "tm_prod")
		gc := newOrganizationGetCmd()
		out, err := captureStdoutErr(t, func() error { return gc.run(gc.cmd, nil) })
		require.NoError(t, err)
		assert.Contains(t, out, "Acme")
		assert.Contains(t, out, "org_1")
		assert.Contains(t, out, "MFA required:    true")
		require.Len(t, api.requests, 1)
		assert.Empty(t, api.requests[0].team, "an organization route must not name a project")
	})
	t.Run("update", func(t *testing.T) {
		api := &keyAPI{}
		useKeyAPI(t, api.server(t), "tm_prod")
		uc := newOrganizationUpdateCmd()
		require.NoError(t, uc.cmd.Flags().Set("name", "  Acme Inc "))
		out, err := captureStdoutErr(t, func() error { return uc.run(uc.cmd, nil) })
		require.NoError(t, err)
		require.Len(t, api.requests, 1)
		assert.Equal(t, "PUT", api.requests[0].method)
		assert.Equal(t, map[string]interface{}{"name": "Acme Inc"}, api.requests[0].body)
		assert.Empty(t, api.requests[0].team, "an organization route must not name a project")
		assert.Contains(t, out, "renamed to Acme Inc")
	})
	t.Run("update with no name", func(t *testing.T) {
		api := &keyAPI{}
		useKeyAPI(t, api.server(t), "tm_prod")
		uc := newOrganizationUpdateCmd()
		require.Error(t, uc.run(uc.cmd, nil))
		assert.Empty(t, api.requests)
	})
}

// currentKeyAPI stands in for the API with the CLI signed in on an organization
// key: GET /cli-auth/api-key says which key that is, and roll and delete answer.
func currentKeyAPI(t *testing.T, currentID string, describeFails bool) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/cli-auth/api-key"):
			if describeFails {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"boom"}`))
				return
			}
			_, _ = w.Write([]byte(`{"org_level":true,"organization_name":"Acme","api_key_id":"` + currentID + `"}`))
		case r.Method == http.MethodDelete:
			_, _ = w.Write([]byte(`{"id":"apk_1"}`))
		default:
			_, _ = w.Write([]byte(`{"id":"apk_2","label":"app","team_id":null,"key":"` + cmdTestSecret + `","scopes":["*"]}`))
		}
	}))
	t.Cleanup(ts.Close)
	return ts, &seen
}

func useOrgKeyAPI(t *testing.T, ts *httptest.Server) {
	t.Helper()
	useKeyAPI(t, ts, "")
	Config.Profile.APIKeyType = config.APIKeyTypeOrganization
}

// captureStderr runs fn with os.Stderr and currentKeyWriter on one pipe, and
// feeds answer to stdin for a confirmation prompt.
func captureStderr(t *testing.T, answer string, fn func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	inR, inW, err := os.Pipe()
	require.NoError(t, err)
	_, _ = inW.WriteString(answer)
	require.NoError(t, inW.Close())
	oldErr, oldIn, oldWriter := os.Stderr, os.Stdin, currentKeyWriter
	os.Stderr, os.Stdin, currentKeyWriter = w, inR, w
	runErr := fn()
	os.Stderr, os.Stdin, currentKeyWriter = oldErr, oldIn, oldWriter
	require.NoError(t, w.Close())
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(out), runErr
}

// Rolling or deleting the key the CLI is signed in with takes the CLI's own
// access away. The confirmation says so before, and the command says how to
// sign in again after. Neither blocks the action.
func TestAPIKeyRollDelete_warnWhenItIsTheCLIsKey(t *testing.T) {
	t.Run("the confirmation text warns, and declining does nothing", func(t *testing.T) {
		withTerminal(t, true)
		for name, newCmd := range map[string]func() (*cobra.Command, func(*cobra.Command, []string) error){
			"roll": func() (*cobra.Command, func(*cobra.Command, []string) error) {
				c := newAPIKeyRollCmd()
				return c.cmd, c.run
			},
			"delete": func() (*cobra.Command, func(*cobra.Command, []string) error) {
				c := newAPIKeyDeleteCmd()
				return c.cmd, c.run
			},
		} {
			t.Run(name, func(t *testing.T) {
				ts, seen := currentKeyAPI(t, "apk_1", false)
				useOrgKeyAPI(t, ts)
				cmd, run := newCmd()
				out, err := captureStderr(t, "n\n", func() error { return run(cmd, []string{"apk_1"}) })
				require.NoError(t, err)
				assert.Contains(t, out, "This is the key the CLI is signed in with")
				assert.NotContains(t, strings.Join(*seen, "\n"), "DELETE")
				assert.NotContains(t, strings.Join(*seen, "\n"), "POST")
			})
		}
	})

	t.Run("roll says how to sign in again, and still rolls", func(t *testing.T) {
		ts, seen := currentKeyAPI(t, "apk_1", false)
		useOrgKeyAPI(t, ts)
		rc := newAPIKeyRollCmd()
		require.NoError(t, rc.cmd.Flags().Set("force", "true"))
		out, err := captureStderr(t, "", func() error { return rc.run(rc.cmd, []string{"apk_1"}) })
		require.NoError(t, err)
		assert.Contains(t, out, "stops working in 1h")
		assert.Contains(t, out, "hookdeck ci --api-key <the new secret>")
		assert.NotContains(t, out, cmdTestSecret, "the secret is printed once, on stdout")
		assert.Contains(t, strings.Join(*seen, "\n"), "POST")
	})

	t.Run("delete says how to sign in again, and still deletes", func(t *testing.T) {
		ts, seen := currentKeyAPI(t, "apk_1", false)
		useOrgKeyAPI(t, ts)
		dc := newAPIKeyDeleteCmd()
		require.NoError(t, dc.cmd.Flags().Set("force", "true"))
		out, err := captureStderr(t, "", func() error { return dc.run(dc.cmd, []string{"apk_1"}) })
		require.NoError(t, err)
		assert.Contains(t, out, "signed out")
		assert.Contains(t, out, "hookdeck login")
		assert.Contains(t, strings.Join(*seen, "\n"), "DELETE")
	})

	t.Run("another key is not warned about", func(t *testing.T) {
		ts, _ := currentKeyAPI(t, "apk_9", false)
		useOrgKeyAPI(t, ts)
		dc := newAPIKeyDeleteCmd()
		require.NoError(t, dc.cmd.Flags().Set("force", "true"))
		out, err := captureStderr(t, "", func() error { return dc.run(dc.cmd, []string{"apk_1"}) })
		require.NoError(t, err)
		assert.Empty(t, out)
	})

	t.Run("a CLI key is not asked about and is not warned about", func(t *testing.T) {
		ts, seen := currentKeyAPI(t, "apk_1", false)
		useKeyAPI(t, ts, "")
		dc := newAPIKeyDeleteCmd()
		require.NoError(t, dc.cmd.Flags().Set("force", "true"))
		out, err := captureStderr(t, "", func() error { return dc.run(dc.cmd, []string{"apk_1"}) })
		require.NoError(t, err)
		assert.Empty(t, out)
		assert.NotContains(t, strings.Join(*seen, "\n"), "cli-auth")
	})

	t.Run("a failed check doesn't block the delete", func(t *testing.T) {
		ts, seen := currentKeyAPI(t, "apk_1", true)
		useOrgKeyAPI(t, ts)
		dc := newAPIKeyDeleteCmd()
		require.NoError(t, dc.cmd.Flags().Set("force", "true"))
		_, err := captureStderr(t, "", func() error { return dc.run(dc.cmd, []string{"apk_1"}) })
		require.NoError(t, err)
		assert.Contains(t, strings.Join(*seen, "\n"), "DELETE")
	})
}
