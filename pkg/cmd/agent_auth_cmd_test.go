package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/login"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func captureStdoutAndStderr(t *testing.T, fn func() error) (string, string, error) {
	t.Helper()
	origStdout := os.Stdout
	origStderr := os.Stderr
	outR, outW, err := os.Pipe()
	require.NoError(t, err)
	errR, errW, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = outW
	os.Stderr = errW

	runErr := fn()

	_ = outW.Close()
	_ = errW.Close()
	os.Stdout = origStdout
	os.Stderr = origStderr

	var outBuf, errBuf bytes.Buffer
	_, readOutErr := io.Copy(&outBuf, outR)
	_, readErrErr := io.Copy(&errBuf, errR)
	_ = outR.Close()
	_ = errR.Close()
	require.NoError(t, readOutErr)
	require.NoError(t, readErrErr)
	return outBuf.String(), errBuf.String(), runErr
}

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	stdout, _, err := captureStdoutAndStderr(t, fn)
	return stdout, err
}

func TestClaimCommandRegisteredOnRoot(t *testing.T) {
	found, _, err := rootCmd.Find([]string{"claim"})
	require.NoError(t, err)
	assert.Equal(t, "claim", found.Name())
}

func TestLoginAgentFlagValidation(t *testing.T) {
	cases := []struct {
		name      string
		configure func(*loginCmd)
		wantErr   string
	}{
		{
			name:      "email without agent",
			configure: func(lc *loginCmd) { lc.email = "alice@example.com" },
			wantErr:   "--email can only be used with --agent",
		},
		{
			name:      "no-wait without email",
			configure: func(lc *loginCmd) { lc.agent = true; lc.noWait = true },
			wantErr:   "--no-wait can only be used with --agent --email",
		},
		{
			name:      "output without agent",
			configure: func(lc *loginCmd) { lc.output = "json" },
			wantErr:   "--output is only supported with --agent",
		},
		{
			name:      "agent with interactive",
			configure: func(lc *loginCmd) { lc.agent = true; lc.interactive = true },
			wantErr:   "--agent cannot be used with --interactive or --cli-key",
		},
		{
			name:      "agent with cli-key",
			configure: func(lc *loginCmd) { lc.agent = true; lc.cli_key = "some_key" },
			wantErr:   "--agent cannot be used with --interactive or --cli-key",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lc := newLoginCmd()
			tc.configure(lc)
			err := lc.runLoginCmd(nil, []string{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestClaimLocalAndConfigFlagConflict(t *testing.T) {
	cc := newClaimCmd()
	cc.local = true

	origFlag := Config.ConfigFileFlag
	Config.ConfigFileFlag = "/some/custom/path.toml"
	defer func() { Config.ConfigFileFlag = origFlag }()

	err := cc.runClaimCmd(nil, []string{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be used together")
}

func TestLoginAgentAndClaimJSONEndToEnd(t *testing.T) {
	claimed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/agent/identity":
			_, _ = w.Write([]byte(`{
				"registration_id":"reg_cmd_1",
				"registration_type":"anonymous",
				"identity_assertion":"jwt_cmd_1",
				"assertion_expires":"2026-12-23T00:00:00.000Z",
				"claim_url":"https://api.hookdeck.com/agent/identity/claim",
				"claim_token":"clm_cmd_1",
				"claim_token_expires":"2026-12-23T00:00:00.000Z"
			}`))
		case "/agent/identity/claim":
			_, _ = w.Write([]byte(`{
				"registration_id":"reg_cmd_1",
				"claim_attempt_id":"cla_cmd_1",
				"status":"initiated",
				"expires_at":"2026-12-09T21:10:00.000Z",
				"claim_attempt":{
					"user_code":"112233",
					"verification_uri":"https://dashboard.hookdeck.com/claim?claim_attempt_token=cvt_cmd_1",
					"expires_in":600,
					"interval":5
				}
			}`))
		case "/agent/token":
			require.NoError(t, r.ParseForm())
			if r.FormValue("grant_type") == hookdeck.AgentGrantTypeJWTBearer {
				_, _ = w.Write([]byte(`{
					"access_token":"pre_key_cmd",
					"token_type":"Bearer",
					"expires_in":1209600,
					"scope":"gateway:read gateway:write"
				}`))
				return
			}
			if !claimed {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"authorization_pending","error_description":"Pending"}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"access_token":"post_key_cmd",
				"token_type":"Bearer",
				"scope":"gateway:read",
				"identity_assertion":"jwt_post_cmd"
			}`))
		case hookdeck.APIPathPrefix + "/cli-auth/validate":
			user, _, ok := r.BasicAuth()
			require.True(t, ok)
			if user == "pre_key_cmd" {
				_, _ = w.Write([]byte(`{
					"user_id":"usr_placeholder",
					"user_name":"agent_abc",
					"user_email":"agent_abc",
					"user_is_guest":true,
					"organization_name":"Agent organization",
					"organization_id":"org_cmd_1",
					"team_id":"tm_cmd_1",
					"team_name_no_org":"Default",
					"team_type":"gateway"
				}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"user_id":"usr_alice",
				"user_name":"Alice",
				"user_email":"alice@example.com",
				"user_is_guest":false,
				"organization_name":"Acme",
				"organization_id":"org_cmd_1",
				"team_id":"tm_cmd_1",
				"team_name_no_org":"Default",
				"team_type":"gateway"
			}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	configPath := filepath.Join(t.TempDir(), "config.toml")
	origConfig := Config
	defer func() {
		Config = origConfig
		config.ResetAPIClientForTesting()
	}()

	config.ResetAPIClientForTesting()
	Config = config.Config{
		APIBaseURL:        srv.URL,
		ConfigFileFlag:    configPath,
		LogLevel:          "info",
		TelemetryDisabled: true,
	}
	Config.InitConfig()

	// 1. hookdeck login --agent --output json
	lc := newLoginCmd()
	lc.agent = true
	lc.output = "json"
	stdout, err := captureStdout(t, func() error {
		return lc.runLoginCmd(nil, []string{})
	})
	require.NoError(t, err)

	var loginOut login.AgentLoginResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &loginOut))
	assert.Equal(t, "authenticated", loginOut.Status)
	assert.Equal(t, "reg_cmd_1", loginOut.RegistrationID)
	assert.NotContains(t, stdout, "pre_key_cmd")
	assert.NotContains(t, stdout, "clm_cmd_1")

	// 2. hookdeck claim --no-wait --output json
	cc := newClaimCmd()
	cc.noWait = true
	cc.output = "json"
	stdout, err = captureStdout(t, func() error {
		return cc.runClaimCmd(nil, []string{})
	})
	require.NoError(t, err)

	var startOut login.AgentLoginResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &startOut))
	assert.Equal(t, "pending_claim", startOut.Status)
	assert.Equal(t, "112233", startOut.UserCode)
	assert.Equal(t, "https://dashboard.hookdeck.com/claim?claim_attempt_token=cvt_cmd_1", startOut.VerificationURI)

	// 3. hookdeck claim --poll --no-wait --output json (still pending)
	ccPollPending := newClaimCmd()
	ccPollPending.poll = true
	ccPollPending.noWait = true
	ccPollPending.output = "json"
	stdout, err = captureStdout(t, func() error {
		return ccPollPending.runClaimCmd(nil, []string{})
	})
	require.NoError(t, err)

	var pendingOut login.AgentLoginResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &pendingOut))
	assert.Equal(t, "pending_claim", pendingOut.Status)

	// 4. Complete claim on server, then hookdeck claim --poll --output json
	claimed = true
	ccPollDone := newClaimCmd()
	ccPollDone.poll = true
	ccPollDone.output = "json"
	stdout, err = captureStdout(t, func() error {
		return ccPollDone.runClaimCmd(nil, []string{})
	})
	require.NoError(t, err)

	var claimedOut login.AgentLoginResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &claimedOut))
	assert.Equal(t, "claimed", claimedOut.Status)
	assert.Equal(t, "Alice", claimedOut.UserName)
	assert.Equal(t, "post_key_cmd", Config.Profile.APIKey)
	assert.Empty(t, Config.Profile.AgentClaimToken)
}

func TestAgentJSONFlagValidationWritesToStderrOnly(t *testing.T) {
	t.Run("login --agent --no-wait --output json", func(t *testing.T) {
		lc := newLoginCmd()
		lc.agent = true
		lc.noWait = true
		lc.output = "json"
		stdout, stderr, err := captureStdoutAndStderr(t, func() error {
			return lc.runLoginCmd(nil, []string{})
		})
		require.Error(t, err)
		assert.Empty(t, stdout, "JSON mode errors must never write to stdout")
		assert.Contains(t, stderr, "--no-wait can only be used with --agent --email")
	})

	t.Run("claim --local --hookdeck-config --output json", func(t *testing.T) {
		cc := newClaimCmd()
		cc.local = true
		cc.output = "json"

		origFlag := Config.ConfigFileFlag
		Config.ConfigFileFlag = "/some/custom/path.toml"
		defer func() { Config.ConfigFileFlag = origFlag }()

		stdout, stderr, err := captureStdoutAndStderr(t, func() error {
			return cc.runClaimCmd(nil, []string{})
		})
		require.Error(t, err)
		assert.Empty(t, stdout, "JSON mode errors must never write to stdout")
		assert.Contains(t, stderr, "cannot be used together")
	})
}

func TestAgentJSONWaitModePrintsLinkToStderrAndJSONToStdout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/agent/identity":
			_, _ = w.Write([]byte(`{
				"registration_id":"reg_wait_1",
				"registration_type":"service_auth",
				"claim_token":"clm_wait_1",
				"claim_token_expires":"2026-12-23T00:00:00.000Z",
				"claim":{
					"user_code":"778899",
					"verification_uri":"https://dashboard.hookdeck.com/claim?claim_attempt_token=cvt_wait",
					"expires_in":600,
					"interval":1
				}
			}`))
		case "/agent/token":
			_, _ = w.Write([]byte(`{
				"access_token":"post_wait_key",
				"token_type":"Bearer",
				"scope":"gateway:read"
			}`))
		case hookdeck.APIPathPrefix + "/cli-auth/validate":
			_, _ = w.Write([]byte(`{
				"user_id":"usr_alice",
				"user_name":"Alice",
				"user_email":"alice@example.com",
				"user_is_guest":false,
				"organization_name":"Acme",
				"organization_id":"org_wait",
				"team_id":"tm_wait",
				"team_name_no_org":"Default",
				"team_type":"gateway"
			}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	origDir, err := os.Getwd()
	require.NoError(t, err)
	tmpDir := t.TempDir()
	require.NoError(t, os.Chdir(tmpDir))
	defer func() { _ = os.Chdir(origDir) }()

	origConfig := Config
	defer func() {
		Config = origConfig
		config.ResetAPIClientForTesting()
	}()

	config.ResetAPIClientForTesting()
	Config = config.Config{
		APIBaseURL:        srv.URL,
		ConfigFileFlag:    filepath.Join(t.TempDir(), "global.toml"),
		LogLevel:          "info",
		TelemetryDisabled: true,
	}
	Config.InitConfig()
	// Clear ConfigFileFlag so --local is accepted cleanly.
	Config.ConfigFileFlag = ""

	lc := newLoginCmd()
	lc.agent = true
	lc.email = "alice@example.com"
	lc.local = true
	lc.output = "json"
	stdout, stderr, err := captureStdoutAndStderr(t, func() error {
		return lc.runLoginCmd(nil, []string{})
	})
	require.NoError(t, err)

	// Stderr gets the claim prompt + local config Created notice, while stdout stays pure JSON.
	assert.Contains(t, stderr, "https://dashboard.hookdeck.com/claim?claim_attempt_token=cvt_wait")
	assert.Contains(t, stderr, "778899")
	assert.Contains(t, stderr, "Created:")

	var out login.AgentLoginResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &out))
	assert.Equal(t, "claimed", out.Status)
	assert.Equal(t, "Alice", out.UserName)
	assert.NotContains(t, stdout, "post_wait_key")
}
