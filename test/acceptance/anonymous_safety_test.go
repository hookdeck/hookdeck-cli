//go:build guest

package acceptance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Run the compiled command so these checks exercise Cobra's real hook order,
// flag shadowing, config discovery and the environment key exchange.
func TestGatewayCredentialSelectionAcceptance(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "hookdeck")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".")
	build.Dir = "../.."
	output, err := build.CombinedOutput()
	require.NoError(t, err, string(output))
	var requests, signups, exchanges, lists, validations, listens, pinnedListens atomic.Int32
	var inspectSignup atomic.Bool
	const prefix = hookdeck.APIPathPrefix
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		key, _, _ := r.BasicAuth()
		switch r.URL.Path {
		case prefix + "/cli/guest":
			assert.Equal(t, "signup-inspect", key)
			inspectSignup.Store(true)
			_, _ = w.Write([]byte(`{"link":"https://example.invalid/inspect-signup"}`))
		case "/agent/anonymous", "/cli/guest":
			signups.Add(1)
			http.Error(w, "unexpected signup", http.StatusBadRequest)
		case prefix + "/cli-auth/ci":
			exchanges.Add(1)
			if key == "account-api" || key == "wrong-response" {
				assert.Equal(t, "tm_pin", r.Header.Get("X-Project-ID"))
				project := "tm_pin"
				if key == "wrong-response" {
					project = "tm_other"
				}
				_, _ = w.Write([]byte(`{"team_id":"` + project + `","team_type":"event_gateway","key":"pinned-login-key"}`))
				return
			}
			http.Error(w, "unexpected exchange", http.StatusBadRequest)
		case prefix + "/cli-auth/validate":
			validations.Add(1)
			switch key {
			case "explicit-cli", "account-cli":
				_, _ = w.Write([]byte(`{"user_id":"usr_one","team_id":"tm_right","team_type":"event_gateway","team_name":"Gateway"}`))
			case "guest-inspect":
				_, _ = w.Write([]byte(`{"user_id":"usr_guest","team_id":"tm_i","team_type":"console","user_is_guest":true}`))
			case "signup-inspect":
				if inspectSignup.Load() {
					_, _ = w.Write([]byte(`{"user_id":"usr_owner","user_name":"Inspect owner","team_id":"tm_i","team_type":"console"}`))
				} else {
					_, _ = w.Write([]byte(`{"user_id":"usr_guest","team_id":"tm_i","team_type":"console","user_is_guest":true}`))
				}
			case "active-inspect":
				_, _ = w.Write([]byte(`{"user_id":"usr_two","team_id":"tm_i","team_type":"console","team_name":"Alive"}`))
			default:
				http.Error(w, "incorrect credential", http.StatusUnauthorized)
			}
		case prefix + "/projects":
			assert.Empty(t, r.Header.Get("X-Team-ID"))
			assert.Empty(t, r.Header.Get("X-Project-ID"))
			if key == "account-cli" || key == "account-api" || key == "wrong-response" {
				_, _ = w.Write([]byte(`[{"id":"tm_right","type":"event_gateway"},{"id":"tm_pin","type":"event_gateway"}]`))
				return
			}
			assert.Equal(t, "explicit-project", key)
			_, _ = w.Write([]byte(`[{"id":"tm_right","name":"Chosen","type":"event_gateway"}]`))
		case prefix + "/connections":
			if key == "account-cli" || key == "account-api" {
				assert.Equal(t, "tm_pin", r.Header.Get("X-Project-ID"))
			} else {
				assert.Contains(t, []string{"explicit-cli", "explicit-project"}, key)
				assert.Equal(t, "tm_right", r.Header.Get("X-Project-ID"))
			}
			lists.Add(1)
			_, _ = w.Write([]byte(`{"models":[],"pagination":{}}`))
		case prefix + "/sources":
			if key == "pinned-login-key" {
				assert.Equal(t, "tm_pin", r.Header.Get("X-Project-ID"))
				pinnedListens.Add(1)
				_, _ = w.Write([]byte(`{"models":[],"pagination":{}}`))
				return
			}
			if key == "read-only" {
				if r.Method == http.MethodPost {
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"code":"READ_ONLY_SIGN_IN","message":"Read only"}`))
					return
				}
				_, _ = w.Write([]byte(`{"models":[],"pagination":{}}`))
				return
			}
			if key != "active-inspect" {
				assert.Equal(t, "approved-gateway", key)
			}
			listens.Add(1)
			_, _ = w.Write([]byte(`{"models":[],"pagination":{}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	run := func(t *testing.T, profile, envKey, ci string, args ...string) (string, error) {
		t.Helper()
		file := filepath.Join(t.TempDir(), "config.toml")
		if profile != "" {
			require.NoError(t, os.WriteFile(file, []byte(profile), 0600))
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, append([]string{"--hookdeck-config", file, "--api-base", srv.URL}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "CI=" + ci, "HOOKDECK_API_KEY=" + envKey, "HOOKDECK_CLI_TELEMETRY_DISABLED=1"}
		if len(args) == 1 && args[0] == "login" {
			cmd.Env = append(cmd.Env, "SSH_TTY=local-test")
		}
		out, err := cmd.CombinedOutput()
		require.NoError(t, ctx.Err())
		saved, readErr := os.ReadFile(file)
		if !os.IsNotExist(readErr) {
			require.NoError(t, readErr)
		}
		assert.Equal(t, profile, string(saved), "the command must not replace stored credentials")
		return string(out), err
	}
	t.Run("empty explicit credentials never use a saved key", func(t *testing.T) {
		const saved = "[default]\napi_key='saved-key'\nproject_id='tm_saved'\nproject_type='event_gateway'\n"
		for _, command := range [][]string{
			{"gateway", "connection", "list"},
			{"listen", "3000", "example"},
			{"gateway", "listen", "3000", "example"},
			{"login"},
			{"ci"},
			{"whoami"},
		} {
			for _, flag := range []string{"--cli-key", "--api-key"} {
				t.Run(strings.Join(command, " ")+" "+flag, func(t *testing.T) {
					before := requests.Load()
					msg, err := run(t, saved, "ci-project", "true", append(command, flag, "")...)
					require.Error(t, err)
					assert.Contains(t, msg, flag)
					assert.NotContains(t, msg, "saved-key")
					assert.Equal(t, before, requests.Load())
				})
			}
		}
	})
	badJSON := filepath.Join(dir, "bad.json")
	require.NoError(t, os.WriteFile(badJSON, []byte("{"), 0600))
	metrics := func(resource string, args ...string) []string {
		return append([]string{"gateway", "metrics", resource, "--start", "2026-01-01T00:00:00Z", "--end", "2026-02-01T00:00:00Z"}, args...)
	}
	for _, tc := range []struct {
		name, envKey, ci string
		args             []string
	}{
		{"missing connection fields", "", "", []string{"gateway", "connection", "create", "--name", "example"}},
		{"missing attempt event", "", "", []string{"gateway", "attempt", "list"}},
		{"invalid event status", "", "", []string{"gateway", "event", "list", "--status", "bogus"}},
		{"invalid request status", "ci-project", "", []string{"gateway", "request", "list", "--status", "bogus"}},
		{"invalid request event status", "", "", []string{"gateway", "request", "events", "req_one", "--status", "bogus"}},
		{"event data without json", "", "", []string{"gateway", "event", "list", "--include", "data"}},
		{"request data without json", "", "", []string{"gateway", "request", "list", "--include", "data"}},
		{"request event data without json", "ci-project", "", []string{"gateway", "request", "events", "req_one", "--include", "data"}},
		{"no source changes", "", "", []string{"gateway", "source", "update", "src_one"}},
		{"empty source config", "ci-project", "", []string{"gateway", "source", "update", "src_one", "--config", "{}"}},
		{"invalid destination", "", "", []string{"gateway", "destination", "create", "--type", "HTTP", "--name", "example"}},
		{"invalid config", "", "", []string{"gateway", "source", "create", "--name", "example", "--type", "WEBHOOK", "--config", "{"}},
		{"missing config file", "", "", []string{"gateway", "source", "create", "--name", "example", "--type", "WEBHOOK", "--config-file", "absent.json"}},
		{"missing code file", "", "", []string{"gateway", "transformation", "create", "--name", "example", "--code-file", "absent.js"}},
		{"request array", "", "", []string{"gateway", "transformation", "run", "--id", "trs_a", "--request", "[]"}},
		{"request invalid headers", "ci-project", "", []string{"gateway", "transformation", "run", "--id", "trs_a", "--request", `{"headers":[]}`}},
		{"request null", "", "", []string{"gateway", "transformation", "run", "--id", "trs_a", "--request", "null"}},
		{"invalid environment", "ci-project", "", []string{"gateway", "transformation", "run", "--id", "trs_a", "--request", "{}", "--env", "missing-equals"}},
		{"empty update", "", "", []string{"gateway", "transformation", "update", "trs_a"}},
		{"invalid request file", "", "", []string{"gateway", "transformation", "run", "--id", "trs_a", "--request-file", badJSON}},
		{"missing request file", "ci-project", "", []string{"gateway", "transformation", "run", "--id", "trs_a", "--request-file", "absent.json"}},
		{"rules object", "", "", []string{"gateway", "connection", "upsert", "example", "--rules", "{}"}},
		{"rules null", "", "", []string{"gateway", "connection", "update", "web_test", "--rules", "null"}},
		{"invalid rules file", "ci-project", "", []string{"gateway", "connection", "upsert", "example", "--rules-file", badJSON}},
		{"missing rules file", "", "", []string{"gateway", "connection", "update", "web_test", "--rules-file", "absent.json"}},
		{"rule flags conflict", "", "", []string{"gateway", "connection", "update", "web_test", "--rules", "[]", "--rules-file", badJSON}},
		{"metrics mixed routes", "", "", metrics("events", "--measures", "pending,queue_depth")},
		{"metrics route filters", "ci-project", "", metrics("events", "--measures", "pending", "--source-id", "src_1")},
		{"metrics missing issue", "", "", metrics("events", "--measures", "count", "--dimensions", "issue_id")},
		{"metrics invalid dimensions", "ci-project", "", metrics("attempts", "--measures", "count", "--dimensions", "invalid")},
		{"metrics empty measures", "", "", metrics("requests", "--measures", "")},
		{"conflicting keys", "", "", []string{"listen", "3000", "test", "--api-key", "explicit-project", "--cli-key", "explicit-cli"}},
		{"invalid transformation", "", "", []string{"gateway", "transformation", "create", "--name", "example"}},
		{"invalid listen path", "", "", []string{"listen", "3000", "*", "--path", "/hook"}},
		{"invalid gateway path", "", "", []string{"gateway", "listen", "3000", "example", "--path", "bad"}},
		{"invalid before env", "ci-project", "", []string{"gateway", "connection", "create", "--name", "example"}},
		{"dry run", "ci-project", "", []string{"gateway", "connection", "upsert", "example", "--dry-run"}},
		{"missing CI key", "", "true", []string{"gateway", "connection", "upsert", "example"}},
		{"CI numeric", "", "1", []string{"gateway", "connection", "list"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, prior, total := signups.Load(), exchanges.Load(), requests.Load()
			msg, err := run(t, "", tc.envKey, tc.ci, tc.args...)
			require.Error(t, err)
			if tc.ci != "" {
				assert.Contains(t, msg, "HOOKDECK_API_KEY")
			}
			if tc.name == "dry run" {
				assert.Contains(t, msg, "--api-key")
				assert.Contains(t, msg, "hookdeck ci")
			}
			assert.Equal(t, before, signups.Load(), "unexpected project creation")
			assert.Equal(t, prior, exchanges.Load(), "unexpected environment credential exchange")
			assert.Equal(t, total, requests.Load(), "invalid inputs must be rejected locally")
		})
	}
	// Check each command independently so a focused subtest can run on its own.
	listWithKey := func(t *testing.T, profile, envKey, ci, flag, key string) (string, error) {
		t.Helper()
		before, wantValidations, beforeExchanges := lists.Load(), validations.Load(), exchanges.Load()
		if flag == "--cli-key" {
			wantValidations++
		}
		msg, err := run(t, profile, envKey, ci, "gateway", "connection", "list", flag, key)
		if err == nil {
			before++
		}
		assert.Equal(t, before, lists.Load())
		assert.Equal(t, wantValidations, validations.Load())
		assert.Equal(t, beforeExchanges, exchanges.Load())
		return msg, err
	}
	t.Run("explicit key on clean profile", func(t *testing.T) {
		msg, err := listWithKey(t, "", "ci-project", "true", "--cli-key", "explicit-cli")
		require.NoError(t, err, msg)
	})
	t.Run("explicit key over guest", func(t *testing.T) {
		guest := "[default]\napi_key='legacy-guest'\nguest_url='https://example.com/guest'\nproject_id='tm_old'\nproject_type='console'\n"
		msg, err := listWithKey(t, guest, "ci-project", "true", "--cli-key", "explicit-cli")
		require.NoError(t, err, msg)
	})
	t.Run("explicit project key over guest", func(t *testing.T) {
		guest := "[default]\napi_key='legacy-guest'\nguest_url='https://example.com/guest'\nproject_id='tm_old'\nproject_type='console'\n"
		msg, err := listWithKey(t, guest, "ci-project", "true", "--api-key", "explicit-project")
		require.NoError(t, err, msg)
	})
	t.Run("explicit CLI key over unclaimed Gateway", func(t *testing.T) {
		profile := "[default]\napi_key='guest-gateway'\nproject_id='tm_guest'\nproject_type='event_gateway'\nagent_registration_id='reg_1'\nagent_claim_token='claim-proof'\nproduct_api_base='" + srv.URL + "'\ngateway_project_id='tm_guest'\ngateway_cli_key='guest-gateway'\n"
		msg, err := listWithKey(t, profile, "", "true", "--cli-key", "explicit-cli")
		require.NoError(t, err, msg)
	})
	for _, tc := range []struct{ flag, key string }{
		{"--cli-key", "account-cli"},
		{"--api-key", "account-api"},
	} {
		t.Run("preserve project with "+tc.flag, func(t *testing.T) {
			profile := "[default]\napi_key='stored-key'\nproject_id='tm_pin'\nproject_type='event_gateway'\n"
			msg, err := listWithKey(t, profile, "", "", tc.flag, tc.key)
			require.NoError(t, err, msg)
			msg, err = listWithKey(t, strings.Replace(profile, "tm_pin", "tm_unavailable", 1), "", "", tc.flag, tc.key)
			require.Error(t, err)
			assert.Contains(t, msg, "tm_unavailable")
		})
	}
	t.Run("listen refuses a project key for another project before CI exchange", func(t *testing.T) {
		profile := "[default]\napi_key='stored-key'\nproject_id='tm_pin'\nproject_type='event_gateway'\n"
		before := exchanges.Load()
		msg, err := run(t, profile, "", "", "gateway", "listen", "3000", "example", "--api-key", "explicit-project")
		require.Error(t, err)
		assert.Contains(t, msg, "tm_pin")
		assert.Equal(t, before, exchanges.Load())
	})
	t.Run("listen binds the exchange to the selected project and checks the result", func(t *testing.T) {
		const profile = "[default]\napi_key='stored-key'\nproject_id='tm_pin'\nproject_type='event_gateway'\n"
		before := pinnedListens.Load()
		msg, err := run(t, profile, "", "", "gateway", "listen", "3000", "*", "--api-key", "wrong-response")
		require.Error(t, err)
		assert.Contains(t, msg, "tm_pin")
		assert.Equal(t, before, pinnedListens.Load())
		_, _ = run(t, profile, "", "", "gateway", "listen", "3000", "*", "--api-key", "account-api")
		assert.Equal(t, before+1, pinnedListens.Load())
	})
	t.Run("login offers Inspect signup when it is selected after claiming Gateway", func(t *testing.T) {
		profile := "[default]\napi_key='signup-inspect'\nproject_id='tm_i'\nproject_type='console'\nagent_registration_id='reg_test'\nproduct_api_base='" + srv.URL + "'\ninspect_project_id='tm_i'\ninspect_cli_key='signup-inspect'\ngateway_project_id='tm_g'\ngateway_cli_key='approved-gateway'\n"
		message, err := run(t, profile, "", "", "login")
		require.NoError(t, err, message)
		assert.True(t, inspectSignup.Load())
		assert.Contains(t, message, "https://example.invalid/inspect-signup")
		assert.NotContains(t, message, "usr_guest")
	})
	t.Run("Inspect signup cannot copy credentials into a local file", func(t *testing.T) {
		home := t.TempDir()
		configDir := filepath.Join(home, "hookdeck")
		require.NoError(t, os.MkdirAll(configDir, 0700))
		profile := "[default]\napi_key='guest-gateway'\nproject_id='tm_g'\nproject_type='event_gateway'\nagent_registration_id='reg_test'\nagent_claim_token='claim-proof'\nproduct_api_base='" + srv.URL + "'\ngateway_project_id='tm_g'\ngateway_cli_key='guest-gateway'\ninspect_project_id='tm_i'\ninspect_cli_key='active-inspect'\n"
		require.NoError(t, os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(profile), 0600))
		before := requests.Load()
		cmd := exec.CommandContext(t.Context(), binary, "--api-base", srv.URL, "login", "--inspect", "--local")
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home, "HOOKDECK_CLI_TELEMETRY_DISABLED=1"}
		msg, err := cmd.CombinedOutput()
		assert.Error(t, err)
		assert.Contains(t, string(msg), "--local")
		assert.Equal(t, before, requests.Load())
		assert.NoFileExists(t, filepath.Join(home, ".hookdeck", "config.toml"))
	})
	t.Run("expired Gateway project does not suggest creating a project", func(t *testing.T) {
		profile := "[default]\napi_key='expired-gateway'\nproject_id='tm_g'\nproject_type='event_gateway'\nagent_registration_id='reg_2'\nagent_claim_token='claim-proof'\nproduct_api_base='" + srv.URL + "'\ngateway_project_id='tm_g'\ngateway_cli_key='expired-gateway'\ngateway_expires_at='2000-01-01T00:00:00Z'\n"
		before := requests.Load()
		for _, args := range [][]string{{"project", "list"}, {"project", "use", "Example", "Demo"}} {
			message, err := run(t, profile, "", "", args...)
			assert.Error(t, err)
			assert.Contains(t, message, "Gateway project expired")
			assert.NotContains(t, message, "project create")
		}
		assert.Equal(t, before, requests.Load())
	})
	t.Run("read-only during source creation", func(t *testing.T) {
		profile := "[default]\napi_key='read-only'\nproject_id='tm_g'\nproject_type='event_gateway'\n"
		msg, err := run(t, profile, "", "", "listen", "3000", "new-source")
		require.Error(t, err)
		assert.Contains(t, msg, "Read and write")
		assert.Contains(t, msg, "hookdeck login --profile")
	})
	t.Run("signing in over an Inspect key or pending claim requires a separate profile", func(t *testing.T) {
		base := "[default]\napi_key='invalid-key'\nproject_id='tm_g'\nproject_type='event_gateway'\nagent_registration_id='reg_1'\nproduct_api_base='" + srv.URL + "'\ngateway_project_id='tm_g'\ngateway_cli_key='invalid-key'\n"
		mixed := base + "inspect_project_id='tm_i'\ninspect_cli_key='private-inspect'\n"
		pending := base + "agent_claim_token='private-proof'\n"
		for _, profile := range []string{mixed, pending} {
			for _, args := range [][]string{{"login", "-i"}, {"login", "--cli-key", "explicit-cli"}, {"ci", "--api-key", "project-key-for-ci"}} {
				before := requests.Load()
				message, err := run(t, profile, "", "", args...)
				require.Error(t, err)
				assert.Contains(t, message, "--profile")
				assert.NotContains(t, message, "private-")
				assert.Equal(t, before, requests.Load())
			}
		}
		before := requests.Load()
		message, err := run(t, mixed, "", "", "login")
		require.Error(t, err)
		assert.Contains(t, message, "--profile")
		assert.Equal(t, before+1, requests.Load(), "only validate the saved login")
	})
	t.Run("dry-run advice keeps an Inspect-only login", func(t *testing.T) {
		inspect := "[default]\napi_key='guest-inspect'\nproject_id='tm_i'\nproject_type='console'\nagent_registration_id='reg_1'\nproduct_api_base='" + srv.URL + "'\ninspect_project_id='tm_i'\ninspect_cli_key='guest-inspect'\nagent_claim_token='secret-proof'\n"
		message, err := run(t, inspect, "", "", "gateway", "connection", "upsert", "example", "--dry-run")
		require.Error(t, err)
		assert.Contains(t, message, "hookdeck ci --profile")
	})
	t.Run("read-only Gateway writes explain how to sign in separately", func(t *testing.T) {
		project := "[default]\napi_key='read-only'\nproject_id='tm_g'\nproject_type='event_gateway'\nagent_registration_id='reg_1'\nproduct_api_base='" + srv.URL + "'\ngateway_project_id='tm_g'\ngateway_cli_key='read-only'\n"
		message, err := run(t, project, "", "", "gateway", "source", "create", "--name", "demo-source", "--type", "WEBHOOK")
		require.Error(t, err)
		assert.Contains(t, message, "Read and write")
		assert.Contains(t, message, "hookdeck login --profile")
		assert.NotContains(t, message, "Inspect")
	})
	t.Run("claimed Gateway profile can listen", func(t *testing.T) {
		profile := "[default]\napi_key='approved-gateway'\nproject_id='tm_g'\nproject_type='event_gateway'\nagent_registration_id='reg_1'\nproduct_api_base='" + srv.URL + "'\ngateway_project_id='tm_g'\ngateway_cli_key='approved-gateway'\n"
		_, _ = run(t, profile, "", "", "listen", "3000", "*")
		assert.Equal(t, int32(1), listens.Load(), "the listener should reach the Gateway source list")
		msg, err := run(t, profile, "", "", "login", "--agent")
		require.Error(t, err)
		assert.NotContains(t, msg, "to claim this profile")
	})
	t.Run("CI checks the Inspect guest independently of a Gateway claim", func(t *testing.T) {
		mixed := "[default]\napi_key='approved-gateway'\nproject_id='tm_g'\nproject_type='event_gateway'\nagent_registration_id='reg_test'\nproduct_api_base='" + srv.URL + "'\ngateway_project_id='tm_g'\ngateway_cli_key='approved-gateway'\ninspect_project_id='tm_i'\ninspect_cli_key='guest-inspect'\n"
		before := listens.Load()
		msg, err := run(t, mixed, "", "true", "listen", "3000", "*")
		require.Error(t, err)
		assert.Contains(t, msg, "HOOKDECK_ALLOW_ANONYMOUS")
		assert.Equal(t, before, listens.Load())

		// Upgrading Inspect in the browser does not clear an outstanding Gateway proof.
		upgraded := strings.Replace(mixed, "guest-inspect", "active-inspect", 1) + "agent_claim_token='claim-proof'\n"
		msg, _ = run(t, upgraded, "", "true", "listen", "3000", "*")
		assert.NotContains(t, msg, "HOOKDECK_ALLOW_ANONYMOUS")
		assert.Equal(t, before+1, listens.Load())
	})
	t.Run("whoami after expiry", func(t *testing.T) {
		profile := "[default]\napi_key='expired-gateway'\nproject_id='tm_g'\nproject_type='event_gateway'\nagent_registration_id='reg_2'\nagent_claim_token='claim-proof'\nproduct_api_base='" + srv.URL + "'\ngateway_project_id='tm_g'\ngateway_cli_key='expired-gateway'\ngateway_expires_at='2000-01-01T00:00:00Z'\ninspect_project_id='tm_i'\ninspect_cli_key='active-inspect'\n"
		before := validations.Load()
		msg, err := run(t, profile, "", "", "whoami")
		assert.Equal(t, before+1, validations.Load())
		require.NoError(t, err, msg)
		assert.Contains(t, strings.ToLower(msg), "inspect")
	})
}
