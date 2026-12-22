package hookdeck

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newAgentTestClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	baseURL, err := url.Parse(srv.URL)
	require.NoError(t, err)
	return &Client{BaseURL: baseURL, httpClient: srv.Client()}, srv
}

func TestRegisterAnonymousAgentAndExchangeAssertion(t *testing.T) {
	client, _ := newAgentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("Authorization"), "agent auth endpoints must not send existing credentials")

		switch r.URL.Path {
		case "/agent/identity":
			require.Equal(t, http.MethodPost, r.Method)
			require.Equal(t, "application/json", r.Header.Get("Content-Type"))
			var body map[string]string
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, map[string]string{"type": "anonymous"}, body)

			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"registration_id":"reg_anon_1",
				"registration_type":"anonymous",
				"identity_assertion":"jwt.assertion.1",
				"assertion_expires":"2026-12-23T00:00:00.000Z",
				"claim_url":"https://api.hookdeck.com/agent/identity/claim",
				"claim_token":"clm_secret_1",
				"claim_token_expires":"2026-12-23T00:00:00.000Z"
			}`))
		case "/agent/token":
			require.Equal(t, http.MethodPost, r.Method)
			require.Equal(t, "application/x-www-form-urlencoded", r.Header.Get("Content-Type"))
			raw, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			values, err := url.ParseQuery(string(raw))
			require.NoError(t, err)
			assert.Equal(t, AgentGrantTypeJWTBearer, values.Get("grant_type"))
			assert.Equal(t, "jwt.assertion.1", values.Get("assertion"))

			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"access_token":"agent_key_1",
				"token_type":"Bearer",
				"expires_in":1209600,
				"scope":"gateway:read gateway:write"
			}`))
		default:
			t.Fatalf("unexpected request path: %s", r.URL.Path)
		}
	})

	reg, err := client.RegisterAnonymousAgent(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "reg_anon_1", reg.RegistrationID)
	assert.Equal(t, "clm_secret_1", reg.ClaimToken)
	assert.Equal(t, "jwt.assertion.1", reg.IdentityAssertion)

	tok, err := client.ExchangeAgentAssertion(context.Background(), reg.IdentityAssertion)
	require.NoError(t, err)
	assert.Equal(t, "agent_key_1", tok.AccessToken)
	assert.Equal(t, "gateway:read gateway:write", tok.Scope)
}

func TestRegisterAgentWithEmail(t *testing.T) {
	client, _ := newAgentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/agent/identity", r.URL.Path)
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, map[string]string{
			"type":       "service_auth",
			"login_hint": "alice@example.com",
		}, body)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"registration_id":"reg_email_1",
			"registration_type":"service_auth",
			"claim_url":"https://api.hookdeck.com/agent/identity/claim",
			"claim_token":"clm_email_1",
			"claim_token_expires":"2026-12-10T00:00:00.000Z",
			"claim":{
				"user_code":"123456",
				"verification_uri":"https://dashboard.hookdeck.com/claim?claim_attempt_token=cvt_1",
				"expires_in":600,
				"interval":5
			}
		}`))
	})

	reg, err := client.RegisterAgentWithEmail(context.Background(), "  alice@example.com  ")
	require.NoError(t, err)
	assert.Equal(t, "reg_email_1", reg.RegistrationID)
	require.NotNil(t, reg.Claim)
	assert.Equal(t, "123456", reg.Claim.UserCode)
	assert.Equal(t, 5, reg.Claim.Interval)
}

func TestWaitForAgentClaimTokenHandlesPendingRateLimitAndSuccess(t *testing.T) {
	attempts := 0
	var secondAttemptAt, thirdAttemptAt time.Time
	client, _ := newAgentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/agent/token", r.URL.Path)
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		values, err := url.ParseQuery(string(raw))
		require.NoError(t, err)
		// Assert the exact backend wire grant_type string (matches core's CLAIM_GRANT).
		assert.Equal(t, "urn:workos:agent-auth:grant-type:claim", values.Get("grant_type"))
		assert.Equal(t, "clm_poll_1", values.Get("claim_token"))

		attempts++
		w.Header().Set("Content-Type", "application/json")
		switch attempts {
		case 1:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"authorization_pending","error_description":"The person hasn't finished yet."}`))
		case 2:
			secondAttemptAt = time.Now()
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate_limited","error_description":"Slow down"}`))
		default:
			thirdAttemptAt = time.Now()
			_, _ = w.Write([]byte(`{
				"access_token":"post_claim_key",
				"token_type":"Bearer",
				"scope":"gateway:read",
				"identity_assertion":"jwt.post.claim",
				"assertion_expires":"2027-01-01T00:00:00.000Z"
			}`))
		}
	})

	tok, err := client.WaitForAgentClaimToken(context.Background(), "clm_poll_1", 5*time.Millisecond, 5*time.Second)
	require.NoError(t, err)
	assert.Equal(t, 3, attempts)
	assert.GreaterOrEqual(t, thirdAttemptAt.Sub(secondAttemptAt), 900*time.Millisecond, "must honor Retry-After before retrying")
	assert.Equal(t, "post_claim_key", tok.AccessToken)
	assert.Equal(t, "jwt.post.claim", tok.IdentityAssertion)
	assert.Equal(t, "gateway:read", tok.Scope)
}

func TestWaitForAgentClaimTokenHandlesSlowDownBackoff(t *testing.T) {
	attempts := 0
	client, _ := newAgentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.Header().Set("Content-Type", "application/json")
		if attempts == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"slow_down","error_description":"Poll at most every 5 seconds."}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"after_slow_down","token_type":"Bearer","scope":"gateway:read"}`))
	})

	// With slow_down adding 5s, a 50ms timeout must expire during the backoff rather than polling immediately.
	_, err := client.WaitForAgentClaimToken(context.Background(), "clm_slow", 5*time.Millisecond, 50*time.Millisecond)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, 1, attempts)
}

func TestAgentAuthDoesNotFollowRedirects(t *testing.T) {
	evilReached := false
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilReached = true
		w.WriteHeader(http.StatusOK)
	}))
	defer evil.Close()

	client, _ := newAgentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/steal", http.StatusTemporaryRedirect)
	})

	_, err := client.ExchangeAgentAssertion(context.Background(), "secret_jwt_assertion")
	require.Error(t, err)
	assert.False(t, evilReached, "redirect must not be followed with credential-bearing POST body")
	var authErr *AgentAuthError
	require.ErrorAs(t, err, &authErr)
	assert.Equal(t, http.StatusTemporaryRedirect, authErr.StatusCode)
}

func TestWaitForAgentClaimTokenStopsOnExpiredToken(t *testing.T) {
	client, _ := newAgentTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"expired_token","error_description":"No claim code works. Start a new claim."}`))
	})

	_, err := client.WaitForAgentClaimToken(context.Background(), "clm_expired", 5*time.Millisecond, time.Second)
	require.Error(t, err)
	var authErr *AgentAuthError
	require.ErrorAs(t, err, &authErr)
	assert.True(t, authErr.IsExpiredToken())
}

func TestRedactBodyForLogRedactsAgentAuthSecrets(t *testing.T) {
	raw := `{"registration_id":"reg_1","claim_token":"clm_secret","identity_assertion":"jwt_secret","access_token":"key_secret","verification_uri":"https://dashboard.hookdeck.com/claim?claim_attempt_token=cvt_secret"}`
	redacted := redactBodyForLog(raw)
	assert.Contains(t, redacted, `"registration_id":"reg_1"`)
	assert.NotContains(t, redacted, "clm_secret")
	assert.NotContains(t, redacted, "jwt_secret")
	assert.NotContains(t, redacted, "key_secret")
	assert.NotContains(t, redacted, "cvt_secret")
}
