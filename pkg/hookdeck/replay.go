package hookdeck

import (
	"context"
	"encoding/json"
	"fmt"
)

// ReplayRequestBody is the optional body of POST /events/{id}/replay and
// POST /requests/{id}/replay. Both fields are optional and both omit when empty:
// an empty object means "replay to where it went before", and sending an empty
// string for source_id would be read as a target.
type ReplayRequestBody struct {
	// SourceID targets another source. Alone it replays onto every active
	// connection of that source; with WebhookIDs, onto those connections only.
	SourceID string `json:"source_id,omitempty"`
	// WebhookIDs are connection IDs. The API calls a connection a webhook.
	WebhookIDs []string `json:"webhook_ids,omitempty"`
}

// ReplayResponse is what a replay returns: the new requests it created and the
// new events across them. A replay creates new records and leaves the original
// untouched, which is what separates it from a retry.
//
// A replay onto a source with no active connection still succeeds and creates a
// request that is rejected with cause NO_CONNECTION, so an empty Events list is
// a result to report rather than a transport failure.
type ReplayResponse struct {
	Requests []Request `json:"requests"`
	Events   []Event   `json:"events"`
}

// ReplayEvent replays an event by ID (POST /events/{id}/replay).
func (c *Client) ReplayEvent(ctx context.Context, eventID string, body *ReplayRequestBody) (*ReplayResponse, error) {
	return c.replay(ctx, "events", eventID, body)
}

// ReplayRequest replays a request by ID (POST /requests/{id}/replay).
func (c *Client) ReplayRequest(ctx context.Context, requestID string, body *ReplayRequestBody) (*ReplayResponse, error) {
	return c.replay(ctx, "requests", requestID, body)
}

func (c *Client) replay(ctx context.Context, collection, id string, body *ReplayRequestBody) (*ReplayResponse, error) {
	path, err := apiPath(collection, id, "replay")
	if err != nil {
		return nil, err
	}
	if body == nil {
		body = &ReplayRequestBody{}
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal replay body: %w", err)
	}
	resp, err := c.Post(ctx, path, data, nil)
	if err != nil {
		return nil, err
	}
	var out ReplayResponse
	if _, err := postprocessJsonResponse(resp, &out); err != nil {
		return nil, fmt.Errorf("failed to parse replay response: %w", err)
	}
	return &out, nil
}
