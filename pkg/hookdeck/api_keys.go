package hookdeck

import (
	"context"
	"encoding/json"
	"fmt"
)

// APIKey is an organization or project API key, as the 2026-09-01 API returns
// it from /organizations/current/api-keys.
type APIKey struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Key is the secret. The API returns it on create and roll, and in the list
	// for project keys the caller may see. The CLI prints it only on create and
	// roll; the list command clears it before printing.
	Key            string                 `json:"key,omitempty"`
	TeamID         string                 `json:"team_id"`
	OrganizationID string                 `json:"organization_id,omitempty"`
	KeyFingerprint string                 `json:"key_fingerprint,omitempty"`
	Scopes         []string               `json:"scopes,omitempty"`
	Grants         map[string]APIKeyGrant `json:"grants,omitempty"`
	ExpiresAt      string                 `json:"expires_at,omitempty"`
	UpdatedAt      string                 `json:"updated_at,omitempty"`
	CreatedAt      string                 `json:"created_at,omitempty"`
}

// APIKeyGrant is the scopes an organization key holds on one granted project.
type APIKeyGrant struct {
	Scopes []string `json:"scopes,omitempty"`
}

// Type is "organization" for a key with no project, "project" otherwise: the
// two values the API takes for `type` on create.
func (k APIKey) Type() string {
	if k.TeamID == "" {
		return "organization"
	}
	return "project"
}

// APIKeyCreateRequest is the body of POST /organizations/current/api-keys.
// TeamID is required for a project key and refused for an organization key.
type APIKeyCreateRequest struct {
	Label  string          `json:"label"`
	Type   string          `json:"type"`
	TeamID string          `json:"team_id,omitempty"`
	Scopes []string        `json:"scopes,omitempty"`
	Grants map[string]bool `json:"grants,omitempty"`
}

// APIKeyUpdateRequest is the body of PUT /organizations/current/api-keys/{id}.
// The API takes only scopes and grants (at least one); the label and secret
// can't be changed. Grants is a pointer so that an empty map, which removes an
// organization key's project limit, is sent rather than omitted.
type APIKeyUpdateRequest struct {
	Scopes []string         `json:"scopes,omitempty"`
	Grants *map[string]bool `json:"grants,omitempty"`
}

// APIKeyRollRequest is the body of POST /organizations/current/api-keys/{id}/roll.
// DelaySec is how long the current key keeps working: 0, 3600 or 86400.
type APIKeyRollRequest struct {
	DelaySec int `json:"delay_sec"`
}

// API key routes belong to the organization: they are called without a
// project (see withoutProjectScope).

// ListAPIKeys lists the organization's active API keys.
func (c *Client) ListAPIKeys(ctx context.Context) ([]APIKey, error) {
	path, err := apiPath("organizations", "current", "api-keys")
	if err != nil {
		return nil, err
	}
	res, err := c.withoutProjectScope().Get(ctx, path, "", nil)
	if err != nil {
		return nil, err
	}
	keys := []APIKey{}
	if _, err := postprocessJsonResponse(res, &keys); err != nil {
		return nil, fmt.Errorf("failed to parse API key list response: %w", err)
	}
	return keys, nil
}

// CreateAPIKey creates an API key. The response carries the secret.
func (c *Client) CreateAPIKey(ctx context.Context, input APIKeyCreateRequest) (*APIKey, error) {
	path, err := apiPath("organizations", "current", "api-keys")
	if err != nil {
		return nil, err
	}
	return c.sendAPIKeyRequest(ctx, "POST", path, input)
}

// UpdateAPIKey changes the scopes or grants of an API key.
func (c *Client) UpdateAPIKey(ctx context.Context, id string, input APIKeyUpdateRequest) (*APIKey, error) {
	path, err := apiPath("organizations", "current", "api-keys", id)
	if err != nil {
		return nil, err
	}
	return c.sendAPIKeyRequest(ctx, "PUT", path, input)
}

// RollAPIKey replaces an API key's secret. The response carries the new secret;
// the old one keeps working for input.DelaySec seconds.
func (c *Client) RollAPIKey(ctx context.Context, id string, input APIKeyRollRequest) (*APIKey, error) {
	path, err := apiPath("organizations", "current", "api-keys", id, "roll")
	if err != nil {
		return nil, err
	}
	return c.sendAPIKeyRequest(ctx, "POST", path, input)
}

// DeleteAPIKey deletes an API key; it stops authenticating at once.
func (c *Client) DeleteAPIKey(ctx context.Context, id string) error {
	path, err := apiPath("organizations", "current", "api-keys", id)
	if err != nil {
		return err
	}
	client := c.withoutProjectScope()
	req, err := client.newRequest(ctx, "DELETE", path, nil)
	if err != nil {
		return err
	}
	res, err := client.PerformRequest(ctx, req)
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

func (c *Client) sendAPIKeyRequest(ctx context.Context, method, path string, body interface{}) (*APIKey, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	client := c.withoutProjectScope()
	req, err := client.newRequest(ctx, method, path, data)
	if err != nil {
		return nil, err
	}
	res, err := client.PerformRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	key := &APIKey{}
	if _, err := postprocessJsonResponse(res, key); err != nil {
		return nil, fmt.Errorf("failed to parse API key response: %w", err)
	}
	return key, nil
}
