package hookdeck

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// IssueTrigger is a rule that opens an issue and notifies channels when a
// condition is met (a failed delivery, a transformation error, backpressure or
// a rejected request). Spec: IssueTrigger in the Hookdeck OpenAPI document.
//
// Configs and Channels stay as maps rather than typed structs because their
// shape depends on Type (configs) or on which channels are set (channels), and
// the CLI prints and round-trips them without interpreting them.
type IssueTrigger struct {
	ID         string                 `json:"id"`
	TeamID     *string                `json:"team_id"`
	Name       *string                `json:"name"`
	Type       IssueType              `json:"type"`
	Configs    map[string]interface{} `json:"configs"`
	Channels   map[string]interface{} `json:"channels"`
	DisabledAt *time.Time             `json:"disabled_at"`
	UpdatedAt  time.Time              `json:"updated_at"`
	CreatedAt  time.Time              `json:"created_at"`
}

// IssueTriggerCreateRequest is the body for POST and PUT /issue-triggers.
// The API requires type and channels on both, and name on PUT (upsert).
type IssueTriggerCreateRequest struct {
	Name     string                 `json:"name,omitempty"`
	Type     IssueType              `json:"type"`
	Configs  map[string]interface{} `json:"configs,omitempty"`
	Channels map[string]interface{} `json:"channels"`
}

// IssueTriggerUpdateRequest is the body for PUT /issue-triggers/{id}. No field
// is required, so every field is omitted when unset: an update must send only
// what changed.
type IssueTriggerUpdateRequest struct {
	Name     string                 `json:"name,omitempty"`
	Configs  map[string]interface{} `json:"configs,omitempty"`
	Channels map[string]interface{} `json:"channels,omitempty"`
}

// IssueTriggerListResponse is the response from GET /issue-triggers.
type IssueTriggerListResponse struct {
	Models     []IssueTrigger     `json:"models"`
	Pagination PaginationResponse `json:"pagination"`
	Count      *int               `json:"count,omitempty"`
}

// ListIssueTriggers retrieves issue triggers with optional filters.
func (c *Client) ListIssueTriggers(ctx context.Context, params map[string]string) (*IssueTriggerListResponse, error) {
	queryParams := url.Values{}
	for k, v := range params {
		queryParams.Add(k, v)
	}

	resp, err := c.Get(ctx, APIPathPrefix+"/issue-triggers", queryParams.Encode(), nil)
	if err != nil {
		return nil, err
	}

	var result IssueTriggerListResponse
	if _, err := postprocessJsonResponse(resp, &result); err != nil {
		return nil, fmt.Errorf("failed to parse issue trigger list response: %w", err)
	}
	return &result, nil
}

// GetIssueTrigger retrieves a single issue trigger by ID.
func (c *Client) GetIssueTrigger(ctx context.Context, id string) (*IssueTrigger, error) {
	path, err := apiPath("issue-triggers", id)
	if err != nil {
		return nil, err
	}
	resp, err := c.Get(ctx, path, "", nil)
	if err != nil {
		return nil, err
	}
	return decodeIssueTrigger(resp)
}

// CreateIssueTrigger creates an issue trigger (POST /issue-triggers).
func (c *Client) CreateIssueTrigger(ctx context.Context, req *IssueTriggerCreateRequest) (*IssueTrigger, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal issue trigger create request: %w", err)
	}
	resp, err := c.Post(ctx, APIPathPrefix+"/issue-triggers", data, nil)
	if err != nil {
		return nil, err
	}
	return decodeIssueTrigger(resp)
}

// UpsertIssueTrigger creates or updates an issue trigger by name (PUT /issue-triggers).
func (c *Client) UpsertIssueTrigger(ctx context.Context, req *IssueTriggerCreateRequest) (*IssueTrigger, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal issue trigger upsert request: %w", err)
	}
	resp, err := c.Put(ctx, APIPathPrefix+"/issue-triggers", data, nil)
	if err != nil {
		return nil, err
	}
	return decodeIssueTrigger(resp)
}

// UpdateIssueTrigger updates an issue trigger by ID (PUT /issue-triggers/{id}).
func (c *Client) UpdateIssueTrigger(ctx context.Context, id string, req *IssueTriggerUpdateRequest) (*IssueTrigger, error) {
	path, err := apiPath("issue-triggers", id)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal issue trigger update request: %w", err)
	}
	resp, err := c.Put(ctx, path, data, nil)
	if err != nil {
		return nil, err
	}
	return decodeIssueTrigger(resp)
}

// DeleteIssueTrigger deletes an issue trigger (DELETE /issue-triggers/{id}).
func (c *Client) DeleteIssueTrigger(ctx context.Context, id string) error {
	path, err := apiPath("issue-triggers", id)
	if err != nil {
		return err
	}
	req, err := c.newRequest(ctx, "DELETE", path, nil)
	if err != nil {
		return err
	}
	resp, err := c.PerformRequest(ctx, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

// EnableIssueTrigger enables an issue trigger (PUT /issue-triggers/{id}/enable).
func (c *Client) EnableIssueTrigger(ctx context.Context, id string) (*IssueTrigger, error) {
	return c.setIssueTriggerEnabled(ctx, id, "enable")
}

// DisableIssueTrigger disables an issue trigger (PUT /issue-triggers/{id}/disable).
func (c *Client) DisableIssueTrigger(ctx context.Context, id string) (*IssueTrigger, error) {
	return c.setIssueTriggerEnabled(ctx, id, "disable")
}

func (c *Client) setIssueTriggerEnabled(ctx context.Context, id, action string) (*IssueTrigger, error) {
	path, err := apiPath("issue-triggers", id, action)
	if err != nil {
		return nil, err
	}
	resp, err := c.Put(ctx, path, []byte("{}"), nil)
	if err != nil {
		return nil, err
	}
	return decodeIssueTrigger(resp)
}

func decodeIssueTrigger(resp *http.Response) (*IssueTrigger, error) {
	var trigger IssueTrigger
	if _, err := postprocessJsonResponse(resp, &trigger); err != nil {
		return nil, fmt.Errorf("failed to parse issue trigger response: %w", err)
	}
	return &trigger, nil
}
