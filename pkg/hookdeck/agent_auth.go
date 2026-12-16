package hookdeck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hookdeck/hookdeck-cli/pkg/useragent"
)

const (
	// AgentAuthPathPrefix is the unversioned mount prefix for auth.md agent sign-up endpoints.
	AgentAuthPathPrefix = "/agent"

	AgentGrantTypeJWTBearer  = "urn:ietf:params:oauth:grant-type:jwt-bearer"
	AgentGrantTypeAgentClaim = "urn:workos:agent-auth:grant-type:claim"

	defaultAgentClaimPollInterval = 5 * time.Second
	maxAgentClaimPollInterval     = 30 * time.Second
	defaultAgentClaimPollTimeout  = 11 * time.Minute
)

// AgentClaimBlock holds the code and link a person uses to approve an agent claim.
type AgentClaimBlock struct {
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

// AgentRegistrationResponse is returned by POST /agent/identity.
type AgentRegistrationResponse struct {
	UnifiedProfile    bool             `json:"unified_profile,omitempty"`
	RegistrationID    string           `json:"registration_id"`
	RegistrationType  string           `json:"registration_type"`
	IdentityAssertion string           `json:"identity_assertion,omitempty"`
	AssertionExpires  string           `json:"assertion_expires,omitempty"`
	PreClaimScopes    []string         `json:"pre_claim_scopes,omitempty"`
	ClaimURL          string           `json:"claim_url"`
	ClaimToken        string           `json:"claim_token"`
	ClaimTokenExpires string           `json:"claim_token_expires"`
	PostClaimScopes   []string         `json:"post_claim_scopes,omitempty"`
	Claim             *AgentClaimBlock `json:"claim,omitempty"`
}

// A unified claim authorises only Gateway. Decode Inspect too, so a client
// can refuse an older joint approval before it displays the link.
type ClaimProducts struct {
	Inspect bool `json:"inspect"`
	Gateway bool `json:"gateway"`
}

// AgentClaimStartResponse is returned by POST /agent/identity/claim.
type AgentClaimStartResponse struct {
	Products       *ClaimProducts  `json:"products,omitempty"`
	RegistrationID string          `json:"registration_id"`
	ClaimAttemptID string          `json:"claim_attempt_id"`
	Status         string          `json:"status"`
	ExpiresAt      string          `json:"expires_at"`
	ClaimAttempt   AgentClaimBlock `json:"claim_attempt"`
}

// AgentTokenResponse is returned by POST /agent/token.
type AgentTokenResponse struct {
	RegistrationID    string         `json:"registration_id,omitempty"`
	Products          []ProductToken `json:"products,omitempty"`
	AccessToken       string         `json:"access_token"`
	TokenType         string         `json:"token_type"`
	ExpiresIn         int            `json:"expires_in,omitempty"`
	Scope             string         `json:"scope"`
	IdentityAssertion string         `json:"identity_assertion,omitempty"`
	AssertionExpires  string         `json:"assertion_expires,omitempty"`
}

// AgentAuthError represents a structured error from /agent/* endpoints.
type AgentAuthError struct {
	StatusCode int
	Code       string
	Message    string
	RetryAfter time.Duration
}

func (e *AgentAuthError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Code != "" {
		return fmt.Sprintf("agent auth failed (%d %s)", e.StatusCode, e.Code)
	}
	return fmt.Sprintf("agent auth failed (status %d)", e.StatusCode)
}

func (e *AgentAuthError) IsAuthorizationPending() bool {
	return e.Code == "authorization_pending"
}

func (e *AgentAuthError) IsSlowDown() bool {
	return e.Code == "slow_down"
}

func (e *AgentAuthError) IsExpiredToken() bool {
	return e.Code == "expired_token" || e.Code == "claim_expired"
}

func (e *AgentAuthError) IsAlreadyClaimed() bool {
	return e.StatusCode == http.StatusConflict && e.Code == "claimed_or_in_flight"
}

func (e *AgentAuthError) IsNotEnabled() bool {
	return e.StatusCode == http.StatusNotFound
}

func (e *AgentAuthError) IsRateLimited() bool {
	return e.StatusCode == http.StatusTooManyRequests || e.Code == "rate_limited"
}

// RegisterAnonymousAgent registers an unclaimed agent account via POST /agent/identity.
func (c *Client) RegisterAnonymousAgent(ctx context.Context) (*AgentRegistrationResponse, error) {
	payload, err := json.Marshal(struct {
		Type        string            `json:"type"`
		Attribution map[string]string `json:"attribution,omitempty"`
	}{Type: "anonymous", Attribution: c.signupAttribution()})
	if err != nil {
		return nil, err
	}

	var resp AgentRegistrationResponse
	if err := c.postAgentAuthJSON(ctx, AgentAuthPathPrefix+"/identity", payload, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// RegisterAgentWithEmail requests access to an existing person's account via POST /agent/identity.
func (c *Client) RegisterAgentWithEmail(ctx context.Context, email string) (*AgentRegistrationResponse, error) {
	payload, err := json.Marshal(struct {
		Type      string `json:"type"`
		LoginHint string `json:"login_hint"`
	}{
		Type:      "service_auth",
		LoginHint: strings.TrimSpace(email),
	})
	if err != nil {
		return nil, err
	}

	var resp AgentRegistrationResponse
	if err := c.postAgentAuthJSON(ctx, AgentAuthPathPrefix+"/identity", payload, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// StartAgentClaim initiates a claim attempt for an existing registration via POST /agent/identity/claim.
func (c *Client) StartAgentClaim(ctx context.Context, claimToken string) (*AgentClaimStartResponse, error) {
	payload, err := json.Marshal(struct {
		ClaimToken string `json:"claim_token"`
	}{ClaimToken: claimToken})
	if err != nil {
		return nil, err
	}

	var resp AgentClaimStartResponse
	if err := c.postAgentAuthJSON(ctx, AgentAuthPathPrefix+"/identity/claim", payload, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ExchangeAgentAssertion trades an identity_assertion JWT for an access token via POST /agent/token.
func (c *Client) ExchangeAgentAssertion(ctx context.Context, assertion string) (*AgentTokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", AgentGrantTypeJWTBearer)
	form.Set("assertion", assertion)

	var resp AgentTokenResponse
	if err := c.postAgentAuthForm(ctx, AgentAuthPathPrefix+"/token", form, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// PollAgentClaimToken performs a single poll of POST /agent/token with the agent-claim grant.
func (c *Client) PollAgentClaimToken(ctx context.Context, claimToken string) (*AgentTokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", AgentGrantTypeAgentClaim)
	form.Set("claim_token", claimToken)

	var resp AgentTokenResponse
	if err := c.postAgentAuthForm(ctx, AgentAuthPathPrefix+"/token", form, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// WaitForAgentClaimToken polls POST /agent/token until the person finishes claiming,
// the claim expires, or ctx is cancelled. It sleeps before each poll, honors full
// Retry-After durations from 429 responses, and backs off on 400 slow_down.
func (c *Client) WaitForAgentClaimToken(
	ctx context.Context,
	claimToken string,
	interval time.Duration,
	timeout time.Duration,
) (*AgentTokenResponse, error) {
	return c.WaitForAgentClaimTokenAfter(ctx, claimToken, interval, interval, timeout)
}

// WaitForAgentClaimTokenAfter is like WaitForAgentClaimToken, with an explicit initialDelay
// before the first poll (for callers that already attempted one poll and received Retry-After).
func (c *Client) WaitForAgentClaimTokenAfter(
	ctx context.Context,
	claimToken string,
	initialDelay time.Duration,
	interval time.Duration,
	timeout time.Duration,
) (*AgentTokenResponse, error) {
	if interval <= 0 {
		interval = defaultAgentClaimPollInterval
	}
	if initialDelay <= 0 {
		initialDelay = interval
	}
	if timeout <= 0 {
		timeout = defaultAgentClaimPollTimeout
	}

	pollCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	currentInterval := interval
	nextDelay := initialDelay
	for {
		timer := time.NewTimer(nextDelay)
		select {
		case <-pollCtx.Done():
			timer.Stop()
			return nil, pollCtx.Err()
		case <-timer.C:
		}

		tokenResp, err := c.PollAgentClaimToken(pollCtx, claimToken)
		if err == nil {
			return tokenResp, nil
		}

		var authErr *AgentAuthError
		if !errors.As(err, &authErr) {
			return nil, err
		}

		switch {
		case authErr.IsAuthorizationPending():
			nextDelay = currentInterval
			continue
		case authErr.IsSlowDown():
			currentInterval += 5 * time.Second
			if currentInterval > maxAgentClaimPollInterval {
				currentInterval = maxAgentClaimPollInterval
			}
			nextDelay = currentInterval
			continue
		case authErr.IsRateLimited():
			// Honor the server's full Retry-After (e.g. 60s token limiter) without capping at 30s.
			nextDelay = currentInterval
			if authErr.RetryAfter > nextDelay {
				nextDelay = authErr.RetryAfter
			}
			continue
		default:
			return nil, err
		}
	}
}

func (c *Client) postAgentAuthJSON(ctx context.Context, path string, body []byte, out interface{}) error {
	return c.postAgentAuth(ctx, path, "application/json", body, out)
}

func (c *Client) postAgentAuthForm(ctx context.Context, path string, form url.Values, out interface{}) error {
	return c.postAgentAuth(ctx, path, "application/x-www-form-urlencoded", []byte(form.Encode()), out)
}

func (c *Client) postAgentAuth(
	ctx context.Context,
	path string,
	contentType string,
	body []byte,
	out interface{},
) error {
	if ctx == nil {
		ctx = context.Background()
	}

	resolved, err := c.resolveAgentAuthURL(path)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, resolved.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", useragent.GetEncodedUserAgent())
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")

	baseClient := c.httpClient
	if baseClient == nil {
		baseClient = &http.Client{Timeout: 30 * time.Second}
	}
	// Never follow redirects on credential-bearing POSTs: a 307/308 could forward
	// assertion or claim_token outside the checked origin and /agent path prefix.
	httpClient := *baseClient
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return parseAgentAuthError(resp.StatusCode, resp.Header, respBody)
	}

	if out == nil || len(bytes.TrimSpace(respBody)) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("failed to decode agent auth response: %w", err)
	}
	return nil
}

func (c *Client) resolveAgentAuthURL(path string) (*url.URL, error) {
	if c.BaseURL == nil {
		return nil, fmt.Errorf("API base URL is not configured")
	}
	ref, err := url.Parse(path)
	if err != nil {
		return nil, err
	}
	resolved := c.BaseURL.ResolveReference(ref)
	if err := checkResolvedPath(c.BaseURL, ref, resolved, AgentAuthPathPrefix); err != nil {
		return nil, err
	}
	return resolved, nil
}

func parseAgentAuthError(statusCode int, headers http.Header, body []byte) *AgentAuthError {
	var parsed struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		Message          string `json:"message"`
		Code             string `json:"code"`
	}
	_ = json.Unmarshal(body, &parsed)

	code := parsed.Error
	if code == "" {
		code = parsed.Code
	}
	msg := parsed.ErrorDescription
	if msg == "" {
		msg = parsed.Message
	}
	if msg == "" && statusCode == http.StatusNotFound {
		msg = "Agent sign-up is not enabled on this Hookdeck API."
	}
	if msg == "" && statusCode >= http.StatusMultipleChoices && statusCode < http.StatusBadRequest {
		msg = fmt.Sprintf("agent auth endpoint returned unexpected redirect (status %d)", statusCode)
	}

	var retryAfter time.Duration
	if raw := strings.TrimSpace(headers.Get("Retry-After")); raw != "" {
		if seconds, err := strconv.Atoi(raw); err == nil && seconds > 0 {
			retryAfter = time.Duration(seconds) * time.Second
		}
	}

	return &AgentAuthError{
		StatusCode: statusCode,
		Code:       code,
		Message:    msg,
		RetryAfter: retryAfter,
	}
}
