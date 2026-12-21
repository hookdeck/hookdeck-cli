package hookdeck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

const maxAttemptsDefault = 2 * 60
const intervalDefault = 2 * time.Second
const maxBackoffInterval = 30 * time.Second

// ValidateAPIKeyResponse returns the user and team associated with a key
type ValidateAPIKeyResponse struct {
	UserID           string `json:"user_id"`
	UserName         string `json:"user_name"`
	UserEmail        string `json:"user_email"`
	UserIsGuest      bool   `json:"user_is_guest"`
	OrganizationName string `json:"organization_name"`
	OrganizationID   string `json:"organization_id"`
	ProjectID        string `json:"team_id"`
	ProjectName      string `json:"team_name_no_org"`
	ProjectType      string `json:"team_type"`
	// ProjectMode is the pre-2026-09-01 name for the same field, read so a
	// response from an API serving the older shape still resolves a project
	// type rather than blanking it.
	ProjectMode string `json:"team_mode"`
	ClientID    string `json:"client_id"`
	// OrgLevel is true for an organization API key (GET /cli-auth/api-key). It
	// has no user and no project of its own: the answer names the organization
	// only, unless the request names a project with X-Hookdeck-Team-ID. user_name is then
	// the key's label.
	OrgLevel bool `json:"org_level"`
	// APIKeyID is the ID of the API key described, from GET /cli-auth/api-key.
	// Empty for a CLI key.
	APIKeyID string `json:"api_key_id"`
}

// PollAPIKeyResponse returns the data of the polling client login
type PollAPIKeyResponse struct {
	Claimed          bool   `json:"claimed"`
	UserID           string `json:"user_id"`
	UserName         string `json:"user_name"`
	UserEmail        string `json:"user_email"`
	OrganizationName string `json:"organization_name"`
	OrganizationID   string `json:"organization_id"`
	ProjectID        string `json:"team_id"`
	ProjectName      string `json:"team_name"`
	ProjectType      string `json:"team_type"`
	// ProjectMode is the pre-2026-09-01 name for the same field, read so a
	// response from an API serving the older shape still resolves a project
	// type rather than blanking it.
	ProjectMode string `json:"team_mode"`
	APIKey      string `json:"key"`
	ClientID    string `json:"client_id"`
}

// UpdateClientInput represents the input for updating a CLI client
type UpdateClientInput struct {
	DeviceName string `json:"device_name"`
}

// LoginSession represents an in-progress login flow
type LoginSession struct {
	BrowserURL string
	pollURL    string
}

// GuestSession represents an in-progress guest login flow
type GuestSession struct {
	BrowserURL string
	GuestURL   string
	pollURL    string
}

// StartLogin initiates the login flow and returns a session to wait for completion
func (c *Client) StartLogin(deviceName string) (*LoginSession, error) {
	data := struct {
		DeviceName string `json:"device_name"`
	}{
		DeviceName: deviceName,
	}

	jsonData, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}

	res, err := c.Post(context.Background(), APIPathPrefix+"/cli-auth", jsonData, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}

	var links struct {
		BrowserURL string `json:"browser_url"`
		PollURL    string `json:"poll_url"`
	}
	err = json.Unmarshal(body, &links)
	if err != nil {
		return nil, err
	}

	return &LoginSession{
		BrowserURL: links.BrowserURL,
		pollURL:    links.PollURL,
	}, nil
}

// StartGuestLogin initiates a guest login flow and returns a session to wait for completion
func (c *Client) StartGuestLogin(deviceName string) (*GuestSession, error) {
	guest, err := c.CreateGuestUser(CreateGuestUserInput{
		DeviceName:  deviceName,
		LinkContext: "signup",
	})
	if err != nil {
		return nil, err
	}

	return &GuestSession{
		BrowserURL: guest.BrowserURL,
		GuestURL:   guest.Url,
		pollURL:    guest.PollURL,
	}, nil
}

// WaitForAPIKey polls until the user completes login and returns the API key response
func (s *LoginSession) WaitForAPIKey(interval time.Duration, maxAttempts int) (*PollAPIKeyResponse, error) {
	return pollForAPIKey(s.pollURL, interval, maxAttempts)
}

// WaitForAPIKey polls until the user completes login and returns the API key response
func (s *GuestSession) WaitForAPIKey(interval time.Duration, maxAttempts int) (*PollAPIKeyResponse, error) {
	return pollForAPIKey(s.pollURL, interval, maxAttempts)
}

// PollForAPIKeyWithKey polls for login completion using a CLI API key (for interactive login)
func (c *Client) PollForAPIKeyWithKey(apiKey string, interval time.Duration, maxAttempts int) (*PollAPIKeyResponse, error) {
	pollURL := c.BaseURL.String() + APIPathPrefix + "/cli-auth/poll?key=" + apiKey
	return pollForAPIKey(pollURL, interval, maxAttempts)
}

// clientForCLIAuthValidate returns a shallow copy of the client that omits
// X-Hookdeck-Team-ID / X-Project-ID on requests. Stale project_id in config must not
// be sent to /cli-auth/validate — the server may prefer headers over the key's
// bound team and reject a valid key with 401.
func (c *Client) clientForCLIAuthValidate() *Client {
	return c.withoutProjectScope()
}

// withoutProjectScope copies the client with ProjectID cleared.
//
// ProjectID goes out as X-Hookdeck-Team-ID / X-Project-ID on every request. Account-level
// routes — /organizations/current, /projects and everything under it, the API
// key routes — reject a request scoped to one project, with a bare 401 that
// reads as a bad credential rather than a wrong scope. Anything account-level
// has to go through here.
func (c *Client) withoutProjectScope() *Client {
	return &Client{
		BaseURL:                 c.BaseURL,
		APIKey:                  c.APIKey,
		ProjectID:               "",
		OrgAPIKey:               c.OrgAPIKey,
		ProjectOrg:              c.ProjectOrg,
		ProjectName:             c.ProjectName,
		Verbose:                 c.Verbose,
		SuppressRateLimitErrors: c.SuppressRateLimitErrors,
		Telemetry:               c.Telemetry,
		TelemetryDisabled:       c.TelemetryDisabled,
		httpClient:              c.httpClient,
	}
}

// ValidateAPIKey validates an API key and returns user/project information
func (c *Client) ValidateAPIKey() (*ValidateAPIKeyResponse, error) {
	return c.ValidateAPIKeyContext(context.Background())
}

// ValidateAPIKeyContext is ValidateAPIKey bounded by ctx, for callers that must
// not wait indefinitely on the API.
func (c *Client) ValidateAPIKeyContext(ctx context.Context) (*ValidateAPIKeyResponse, error) {
	return c.clientForCLIAuthValidate().validate(ctx)
}

// InspectAPIKey describes an API key that is not a CLI key: an organization or
// project API key, sent as it is (GET /cli-auth/api-key). `hookdeck ci` uses it
// to tell an organization key, which the CLI keeps and sends directly, from a
// project key, which it exchanges for a CLI key.
func (c *Client) InspectAPIKey(ctx context.Context) (*ValidateAPIKeyResponse, error) {
	inspect := c.withoutProjectScope()
	inspect.OrgAPIKey = true
	return inspect.validate(ctx)
}

// ValidateAPIKeyForProject is ValidateAPIKey, plus the selected project for an
// organization key.
//
// ValidateAPIKey describes the key alone. For a key bound to a project that is
// also the project the CLI works in. An organization API key has no project of
// its own, so the plain validate answers with the organization only, and the
// project type that gateway and outpost commands check is missing. When the key
// is org-level and a project is selected, this asks again with the project
// named, and returns that answer.
//
// The second request fails when the key can't reach the selected project: it was
// deleted, it belongs to another organization, or the key's scopes and grants
// give it nothing in that project. The error says which project, so the fix,
// `hookdeck project use`, is clear. Callers that must work with a stale project,
// such as `project use` itself, use ValidateAPIKey instead.
func (c *Client) ValidateAPIKeyForProject(ctx context.Context) (*ValidateAPIKeyResponse, error) {
	response, err := c.ValidateAPIKeyContext(ctx)
	if err != nil || !response.OrgLevel || c.ProjectID == "" {
		return response, err
	}
	inProject, err := c.validate(ctx)
	if err != nil {
		return nil, &ProjectUnreachableError{ProjectID: c.ProjectID, Err: err}
	}
	return inProject, nil
}

// ProjectUnreachableError means an organization key is valid but can't reach the
// selected project: it was deleted, or the key's scopes and grants leave it out. The API
// answers 401, so callers must show this message rather than one about an
// invalid key, which would send the user to sign in again for nothing.
type ProjectUnreachableError struct {
	ProjectID string
	Err       error
}

func (e *ProjectUnreachableError) Error() string {
	return fmt.Sprintf("this organization key can't reach the selected project %s: the project may have been deleted, or the key has no access to it (%v). Run 'hookdeck project use' to select another project, or pass --project <id or name>", e.ProjectID, e.Err)
}

func (e *ProjectUnreachableError) Unwrap() error { return e.Err }

// validate asks the API to describe the client's key, in the project the client
// names, if any. A CLI key is checked by GET /cli-auth/validate, which refuses
// any other kind of key; an organization API key by GET /cli-auth/api-key.
func (c *Client) validate(ctx context.Context) (*ValidateAPIKeyResponse, error) {
	path := APIPathPrefix + "/cli-auth/validate"
	if c.OrgAPIKey {
		path = APIPathPrefix + "/cli-auth/api-key"
	}
	res, err := c.Get(ctx, path, "", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}

	var response ValidateAPIKeyResponse
	err = json.Unmarshal(body, &response)
	if err != nil {
		return nil, err
	}

	return &response, nil
}

// pollForAPIKey polls Hookdeck at the specified interval until either the API key is available or we've reached the max attempts.
// This is an internal function that creates its own client for polling with rate limit suppression.
func pollForAPIKey(pollURL string, interval time.Duration, maxAttempts int) (*PollAPIKeyResponse, error) {
	if maxAttempts == 0 {
		maxAttempts = maxAttemptsDefault
	}

	if interval == 0 {
		interval = intervalDefault
	}

	parsedURL, err := url.Parse(pollURL)
	if err != nil {
		return nil, err
	}

	baseURL := &url.URL{Scheme: parsedURL.Scheme, Host: parsedURL.Host}

	client := &Client{
		BaseURL:                 baseURL,
		SuppressRateLimitErrors: true, // Rate limiting is expected during polling
		// The server chooses this URL, and it is not under APIPathPrefix: the
		// real API answers POST /cli-auth with an unversioned poll_url. Pin the
		// guard to the exact path we were handed, so the request still cannot be
		// retargeted anywhere else, and a versioned poll_url keeps working too.
		PathPrefix: parsedURL.EscapedPath(),
	}

	var count = 0
	currentInterval := interval
	consecutiveRateLimits := 0

	for count < maxAttempts {
		res, err := client.Get(context.TODO(), parsedURL.Path, parsedURL.Query().Encode(), nil)

		// Check if error is due to rate limiting (429)
		if err != nil && isRateLimitError(err) {
			consecutiveRateLimits++
			backoffInterval := calculateBackoff(currentInterval, consecutiveRateLimits)

			log.WithFields(log.Fields{
				"attempt":          count + 1,
				"max_attempts":     maxAttempts,
				"backoff_interval": backoffInterval,
				"rate_limits":      consecutiveRateLimits,
			}).Debug("Rate limited while polling, waiting before retry...")

			time.Sleep(backoffInterval)
			currentInterval = backoffInterval
			count++
			continue
		}

		// Reset back-off on successful request
		if err == nil {
			consecutiveRateLimits = 0
			currentInterval = interval
		}

		// Handle other errors (non-429)
		if err != nil {
			return nil, err
		}

		var response PollAPIKeyResponse

		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			return nil, err
		}
		err = json.Unmarshal(body, &response)
		if err != nil {
			return nil, err
		}

		if response.Claimed {
			return &response, nil
		}

		count++
		time.Sleep(currentInterval)
	}

	return nil, errors.New("exceeded max attempts")
}

// UpdateClient updates a CLI client's device name
func (c *Client) UpdateClient(clientID string, input UpdateClientInput) error {
	path, err := apiPath("cli", clientID)
	if err != nil {
		return err
	}

	jsonData, err := json.Marshal(input)
	if err != nil {
		return err
	}

	_, err = c.Put(context.Background(), path, jsonData, nil)
	return err
}

// isRateLimitError checks if an error is a 429 rate limit error
func isRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	errMsg := err.Error()
	return strings.Contains(errMsg, "429") || strings.Contains(errMsg, "Too Many Requests")
}

// calculateBackoff implements exponential back-off with a maximum cap
func calculateBackoff(baseInterval time.Duration, consecutiveFailures int) time.Duration {
	// Exponential: baseInterval * 2^consecutiveFailures
	backoff := baseInterval * time.Duration(1<<uint(consecutiveFailures))

	// Cap at maxBackoffInterval
	if backoff > maxBackoffInterval {
		backoff = maxBackoffInterval
	}

	return backoff
}
