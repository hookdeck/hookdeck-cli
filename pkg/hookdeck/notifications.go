package hookdeck

import (
	"context"
	"encoding/json"
	"fmt"
)

// WebhookNotificationsRequest is the body for PUT /notifications/webhooks.
//
// The API requires all three fields on every call, including when disabling,
// and has no GET to read the current settings back. Topics is therefore never
// omitted: an empty list is sent as [] rather than dropped.
type WebhookNotificationsRequest struct {
	Enabled  bool     `json:"enabled"`
	Topics   []string `json:"topics"`
	SourceID string   `json:"source_id"`
}

// WebhookNotifications is the project's webhook notification settings as the
// API returns them after a PUT.
type WebhookNotifications struct {
	Enabled  bool     `json:"enabled"`
	Topics   []string `json:"topics"`
	SourceID string   `json:"source_id"`
}

// SetWebhookNotifications enables or disables webhook notifications for the
// project and sets the topics and source they are delivered to
// (PUT /notifications/webhooks).
func (c *Client) SetWebhookNotifications(ctx context.Context, req *WebhookNotificationsRequest) (*WebhookNotifications, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal webhook notifications request: %w", err)
	}
	resp, err := c.Put(ctx, APIPathPrefix+"/notifications/webhooks", data, nil)
	if err != nil {
		return nil, err
	}
	var result WebhookNotifications
	if _, err := postprocessJsonResponse(resp, &result); err != nil {
		return nil, fmt.Errorf("failed to parse webhook notifications response: %w", err)
	}
	return &result, nil
}
