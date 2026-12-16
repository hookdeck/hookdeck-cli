//go:build guest

package acceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Exercise separate CLI processes. A fresh process for each command catches
// accidentally relying on the active in-memory key or Cobra's flag state.
func TestAnonymousProfileAcceptance(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "hookdeck")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, ".")
	build.Dir = "../.."
	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))
	path := filepath.Join(dir, "profile.toml")
	var signups, inspectCalls, gatewayCalls, inspectLinks atomic.Int32
	const proof = "clm_private-proof"
	const prefix = hookdeck.APIPathPrefix
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		key, _, _ := r.BasicAuth()
		send := func(body string) { _, _ = w.Write([]byte(body)) }
		switch r.URL.Path {
		case "/agent/anonymous":
			assert.Empty(t, r.Header.Get("Authorization"))
			assert.Empty(t, r.Header.Get("X-Project-ID"))
			var body map[string]string
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			switch signups.Add(1) {
			case 1:
				assert.Equal(t, map[string]string{"product": "gateway"}, body)
				send(`{"registration_id":"reg_1","claim_token":"clm_private-proof","product":"gateway","team_id":"tm_g","access_token":"restricted-gateway","expires_at":"2099-01-01T00:00:00Z"}`)
			case 2:
				assert.Equal(t, map[string]string{"product": "inspect", "claim_token": proof}, body)
				send(`{"registration_id":"reg_1","claim_token":"clm_private-proof","product":"inspect","team_id":"tm_i","access_token":"restricted-inspect","expires_at":null}`)
			default:
				t.Errorf("unexpected extra sign-up")
			}
		case prefix + "/connections":
			assert.Contains(t, []string{"restricted-gateway", "approved-gateway"}, key)
			send(`{"models":[],"pagination":{}}`)
		case prefix + "/sources":
			// An empty source list ends listen before the websocket opens.
			if strings.HasSuffix(key, "inspect") {
				inspectCalls.Add(1)
			} else if strings.HasSuffix(key, "gateway") {
				gatewayCalls.Add(1)
			} else {
				t.Error("missing scoped key")
			}
			send(`{"models":[],"pagination":{}}`)
		case prefix + "/projects":
			assert.Empty(t, r.Header.Get("X-Team-ID"))
			assert.Empty(t, r.Header.Get("X-Project-ID"))
			assert.Equal(t, "true", r.URL.Query().Get("include_inspect"))
			if strings.HasSuffix(key, "inspect") {
				send(`[{"id":"tm_i","name":"[Inspect] Sandbox","type":"console"},{"id":"tm_unrelated","name":"[Other] Hidden","type":"event_gateway"}]`)
			} else {
				assert.True(t, strings.HasSuffix(key, "gateway"))
				send(`[{"id":"tm_g","name":"[Gateway] Delivery","type":"event_gateway"}]`)
			}
		case "/agent/identity/claim":
			var body map[string]any
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, proof, body["claim_token"])
			send(`{"registration_id":"reg_1","products":{"gateway":true},"claim_attempt":{"user_code":"123456","verification_uri":"https://dashboard.example/claim","expires_in":600,"interval":1}}`)
		case "/agent/token":
			assert.Equal(t, proof, r.FormValue("claim_token"))
			assert.Equal(t, hookdeck.AgentGrantTypeAgentClaim, r.FormValue("grant_type"))
			send(`{"registration_id":"reg_1","access_token":"approved-gateway","products":[{"product":"gateway","team_id":"tm_g","access_token":"approved-gateway"}]}`)
		case prefix + "/cli/guest":
			assert.Equal(t, "restricted-inspect", key)
			inspectLinks.Add(1)
			send(`{"id":"usr_sandbox","link":"https://example.invalid/signin/guest?token=temporary"}`)
		case prefix + "/cli-auth/validate":
			if key == "approved-gateway" {
				send(`{"team_id":"tm_g","team_type":"event_gateway","user_id":"usr_1"}`)
			} else {
				assert.Equal(t, "restricted-inspect", key)
				_ = json.NewEncoder(w).Encode(hookdeck.ValidateAPIKeyResponse{
					ProjectID: "tm_i", ProjectType: "console", UserID: "usr_sandbox",
					UserIsGuest: inspectLinks.Load() == 0,
				})
			}
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	run := func(ok bool, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, append([]string{"--hookdeck-config", path, "--api-base", srv.URL}, args...)...)
		cmd.Dir = dir
		cmd.Env = appendEnvOverride(os.Environ(), "HOOKDECK_API_KEY", "")
		cmd.Env = appendEnvOverride(cmd.Env, "HOOKDECK_ALLOW_ANONYMOUS", "true")
		cmd.Env = appendEnvOverride(cmd.Env, "HOOKDECK_CLI_TELEMETRY_DISABLED", "1")
		cmd.Env = appendEnvOverride(cmd.Env, "SSH_TTY", "/dev/pts/test")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		require.NoError(t, ctx.Err())
		for _, secret := range []string{proof, "restricted-", "approved-"} {
			assert.NotContains(t, stdout.String()+stderr.String(), secret)
		}
		if ok {
			require.NoError(t, err, "%s: %s", args, stderr.String())
		} else {
			require.Error(t, err)
		}
		return stdout.String()
	}
	read := func() config.Profile {
		t.Helper()
		cfg, err := config.LoadConfigFromFile(path)
		require.NoError(t, err)
		return cfg.Profile
	}
	run(true, "gateway", "--help")
	run(true, "gateway", "connection", "--help")
	run(true, "gateway", "listen", "--help")
	run(false, "listen", "3000", "--filter-body", "not-json")
	run(false, "gateway", "connection", "create")
	require.Zero(t, signups.Load())
	run(true, "gateway", "connection", "list", "--output", "json")
	run(false, "gateway", "listen", "3000", "*")
	run(false, "listen", "3000", "*")
	run(true, "gateway", "connection", "list", "--output", "json")
	assert.Equal(t, int32(1), inspectCalls.Load())
	assert.Equal(t, int32(1), gatewayCalls.Load())
	var items []hookdeck.Project
	require.NoError(t, json.Unmarshal([]byte(run(true, "project", "list", "--output", "json")), &items))
	require.Len(t, items, 2)
	run(true, "project", "use", "Gateway", "Delivery")
	assert.Equal(t, "restricted-gateway", read().APIKey)
	run(true, "project", "use", "--inspect")
	assert.Equal(t, "restricted-inspect", read().APIKey)
	run(false, "login", "--agent")
	assert.Equal(t, proof, read().AgentClaimToken)
	data := run(true, "login", "--no-wait", "--output", "json")
	require.JSONEq(t, `{"status":"pending_claim","registration_id":"reg_1","user_code":"123456","verification_uri":"https://dashboard.example/claim","expires_in":600,"interval":1}`, data)
	assert.Contains(t, run(true, "claim", "--poll", "--no-wait", "--output", "json"), "claimed")
	saved := read()
	assert.Empty(t, saved.AgentClaimToken)
	assert.Equal(t, "restricted-inspect", saved.APIKey)
	assert.Equal(t, "approved-gateway", saved.Products.Gateway.Key)
	assert.Zero(t, inspectLinks.Load())
	run(false, "login", "--inspect", "--no-wait")
	assert.Zero(t, inspectLinks.Load())
	assert.Contains(t, run(true, "login", "--inspect"), "/signin/guest")
	run(true, "login", "--inspect")
	assert.Equal(t, int32(1), inspectLinks.Load())
	assert.Equal(t, saved.Products, read().Products)
	assert.Empty(t, read().GuestURL)
	run(true, "gateway", "connection", "list")
	assert.Equal(t, "restricted-inspect", read().APIKey)
	assert.Equal(t, int32(2), signups.Load())
	run(true, "logout")
	assert.Empty(t, read().Products)
}
