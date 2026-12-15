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
	var signups, exchanges, lists, validations, listens atomic.Int32
	const prefix = hookdeck.APIPathPrefix
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		key, _, _ := r.BasicAuth()
		switch r.URL.Path {
		case "/agent/anonymous", "/cli/guest":
			signups.Add(1)
			http.Error(w, "unexpected signup", http.StatusBadRequest)
		case prefix + "/cli-auth/ci":
			exchanges.Add(1)
			http.Error(w, "unexpected exchange", http.StatusBadRequest)
		case prefix + "/cli-auth/validate":
			validations.Add(1)
			switch key {
			case "explicit-cli":
				_, _ = w.Write([]byte(`{"user_id":"usr_one","team_id":"tm_right","team_type":"event_gateway","team_name":"Gateway"}`))
			case "active-inspect":
				_, _ = w.Write([]byte(`{"user_id":"usr_two","team_id":"tm_i","team_type":"console","team_name":"Alive"}`))
			default:
				http.Error(w, "incorrect credential", http.StatusUnauthorized)
			}
		case prefix + "/projects":
			assert.Equal(t, "explicit-project", key)
			assert.Empty(t, r.Header.Get("X-Team-ID"))
			assert.Empty(t, r.Header.Get("X-Project-ID"))
			_, _ = w.Write([]byte(`[{"id":"tm_right","name":"Chosen","type":"event_gateway"}]`))
		case prefix + "/connections":
			assert.Contains(t, []string{"explicit-cli", "explicit-project"}, key)
			lists.Add(1)
			_, _ = w.Write([]byte(`{"models":[],"pagination":{}}`))
		case prefix + "/sources":
			assert.Equal(t, "approved-gateway", key)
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
		out, err := cmd.CombinedOutput()
		require.NoError(t, ctx.Err())
		saved, readErr := os.ReadFile(file)
		if !os.IsNotExist(readErr) {
			require.NoError(t, readErr)
		}
		assert.Equal(t, profile, string(saved), "the command must not replace stored credentials")
		return string(out), err
	}
	for _, tc := range []struct {
		name, envKey, ci string
		args             []string
	}{
		{"missing connection fields", "", "", []string{"gateway", "connection", "create", "--name", "example"}},
		{"invalid destination", "", "", []string{"gateway", "destination", "create", "--type", "HTTP", "--name", "example"}},
		{"invalid config", "", "", []string{"gateway", "source", "create", "--name", "example", "--type", "WEBHOOK", "--config", "{"}},
		{"missing config file", "", "", []string{"gateway", "source", "create", "--name", "example", "--type", "WEBHOOK", "--config-file", "absent.json"}},
		{"missing code file", "", "", []string{"gateway", "transformation", "create", "--name", "example", "--code-file", "absent.js"}},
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
			before, prior := signups.Load(), exchanges.Load()
			msg, err := run(t, "", tc.envKey, tc.ci, tc.args...)
			require.Error(t, err)
			if tc.ci != "" {
				assert.Contains(t, msg, "HOOKDECK_API_KEY")
			}
			assert.Equal(t, before, signups.Load(), "unexpected project creation")
			assert.Equal(t, prior, exchanges.Load(), "unexpected environment credential exchange")
		})
	}
	t.Run("explicit key on clean profile", func(t *testing.T) {
		msg, err := run(t, "", "ci-project", "true", "gateway", "connection", "list", "--cli-key", "explicit-cli")
		require.NoError(t, err, msg)
	})
	t.Run("explicit key over guest", func(t *testing.T) {
		guest := "[default]\napi_key='legacy-guest'\nguest_url='https://example.com/guest'\nproject_id='tm_old'\nproject_type='console'\n"
		before := exchanges.Load()
		msg, err := run(t, guest, "ci-project", "true", "gateway", "connection", "list", "--cli-key", "explicit-cli")
		require.NoError(t, err, msg)
		assert.Equal(t, before, exchanges.Load())
	})
	t.Run("explicit project key over guest", func(t *testing.T) {
		guest := "[default]\napi_key='legacy-guest'\nguest_url='https://example.com/guest'\nproject_id='tm_old'\nproject_type='console'\n"
		before := exchanges.Load()
		msg, err := run(t, guest, "ci-project", "true", "gateway", "connection", "list", "--api-key", "explicit-project")
		require.NoError(t, err, msg)
		assert.Equal(t, before, exchanges.Load())
	})
	t.Run("claimed Gateway profile can listen", func(t *testing.T) {
		profile := "[default]\napi_key='approved-gateway'\nproject_id='tm_g'\nproject_type='event_gateway'\nagent_registration_id='reg_1'\nproduct_api_base='" + srv.URL + "'\ngateway_project_id='tm_g'\ngateway_cli_key='approved-gateway'\n"
		_, _ = run(t, profile, "", "", "listen", "3000", "*")
		assert.Equal(t, int32(1), listens.Load(), "the listener should reach the Gateway source list")
		msg, err := run(t, profile, "", "", "login", "--agent")
		require.Error(t, err)
		assert.NotContains(t, msg, "to claim this profile")
	})
	t.Run("whoami after expiry", func(t *testing.T) {
		profile := "[default]\napi_key='expired-gateway'\nproject_id='tm_g'\nproject_type='event_gateway'\nagent_registration_id='reg_2'\nagent_claim_token='claim-proof'\nproduct_api_base='" + srv.URL + "'\ngateway_project_id='tm_g'\ngateway_cli_key='expired-gateway'\ngateway_expires_at='2000-01-01T00:00:00Z'\ninspect_project_id='tm_i'\ninspect_cli_key='active-inspect'\n"
		msg, err := run(t, profile, "", "", "whoami")
		require.NoError(t, err, msg)
		assert.Contains(t, strings.ToLower(msg), "inspect")
	})
	assert.Equal(t, int32(3), lists.Load())
	assert.Equal(t, int32(3), validations.Load())
}
