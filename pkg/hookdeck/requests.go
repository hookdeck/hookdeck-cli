package hookdeck

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"time"
)

// Request represents a raw inbound webhook received by a source
type Request struct {
	ID                  string       `json:"id"`
	SourceID            string       `json:"source_id"`
	Verified            bool         `json:"verified"`
	RejectionCause      *string      `json:"rejection_cause,omitempty"`
	EventsCount         int          `json:"events_count"`
	CliEventsCount      int          `json:"cli_events_count"`
	IgnoredCount        int          `json:"ignored_count"`
	CreatedAt           time.Time    `json:"created_at"`
	UpdatedAt           time.Time    `json:"updated_at"`
	IngestedAt          *time.Time   `json:"ingested_at,omitempty"`
	OriginalEventDataID *string      `json:"original_event_data_id,omitempty"`
	Data                *RequestData `json:"data,omitempty"`
	TeamID              string       `json:"team_id"`
}

// RequestData is the payload on a request (the spec's ShortEventData),
// returned by GET /requests with include=data and on a single request.
//
// headers and parsed_query are typed `any` for the reason given on EventData:
// the spec allows a string or an object, and one record in the string form
// would otherwise fail a whole page. body_format is left out because it
// carries x-docs-hide.
type RequestData struct {
	Headers     interface{} `json:"headers,omitempty"`
	Body        interface{} `json:"body,omitempty"`
	Path        string      `json:"path,omitempty"`
	Query       *string     `json:"query,omitempty"`
	ParsedQuery interface{} `json:"parsed_query,omitempty"`
	// IsLargePayload is the API's flag for a payload it considers large and
	// does not index for search.
	IsLargePayload *bool `json:"is_large_payload,omitempty"`
}

// RequestListResponse is the response from listing requests
type RequestListResponse struct {
	Models     []Request          `json:"models"`
	Pagination PaginationResponse `json:"pagination"`
}

// RequestRetryRequest is the body for POST /requests/{id}/retry. WebhookIDs limits retry to those connections; omit or empty for all.
type RequestRetryRequest struct {
	WebhookIDs []string `json:"webhook_ids,omitempty"`
}

// ListRequests retrieves requests with optional filters
func (c *Client) ListRequests(ctx context.Context, params map[string]string) (*RequestListResponse, error) {
	queryParams := listQuery(params)
	resp, err := c.Get(ctx, APIPathPrefix+"/requests", queryParams.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var result RequestListResponse
	_, err = postprocessJsonResponse(resp, &result)
	if err != nil {
		return nil, fmt.Errorf("failed to parse request list response: %w", err)
	}
	return &result, nil
}

// GetRequest retrieves a single request by ID
func (c *Client) GetRequest(ctx context.Context, id string, params map[string]string) (*Request, error) {
	path, err := apiPath("requests", id)
	if err != nil {
		return nil, err
	}
	queryStr := ""
	if len(params) > 0 {
		q := url.Values{}
		for k, v := range params {
			q.Add(k, v)
		}
		queryStr = q.Encode()
	}
	resp, err := c.Get(ctx, path, queryStr, nil)
	if err != nil {
		return nil, err
	}
	var req Request
	_, err = postprocessJsonResponse(resp, &req)
	if err != nil {
		return nil, fmt.Errorf("failed to parse request response: %w", err)
	}
	return &req, nil
}

// RequestRetryResponse is what a retry returns: the request as it now stands
// and the events the retry created.
//
// Events is the part that matters. A retry that matches no connection is
// accepted and creates nothing, so the caller has to be able to tell those
// apart — reporting "retried" without reading this said the same thing either
// way.
type RequestRetryResponse struct {
	Request *Request `json:"request"`
	Events  []Event  `json:"events"`
}

// RetryRequest retries a request by ID. Pass nil or empty WebhookIDs to retry on all connections; otherwise only for the given connection IDs.
func (c *Client) RetryRequest(ctx context.Context, requestID string, body *RequestRetryRequest) (*RequestRetryResponse, error) {
	path, err := apiPath("requests", requestID, "retry")
	if err != nil {
		return nil, err
	}
	if body == nil {
		body = &RequestRetryRequest{}
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request retry body: %w", err)
	}
	resp, err := c.Post(ctx, path, data, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := checkAndPrintError(resp); err != nil {
		return nil, err
	}

	var out RequestRetryResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("failed to parse request retry response: %w", err)
	}
	return &out, nil
}

// RequestReplayRequest is the body for POST /requests/{id}/replay.
//
// Both fields are optional. With neither, the API replays onto every connection
// that is active on the original request's source now, which includes
// connections added after the request first arrived. SourceID retargets the
// replay at another source; WebhookIDs narrows it to specific connections, and
// may name connections on any source in the project when SourceID is empty.
type RequestReplayRequest struct {
	SourceID   string   `json:"source_id,omitempty"`
	WebhookIDs []string `json:"webhook_ids,omitempty"`
}

// RequestReplayResponse is what a replay returns: the new requests it created
// (one per target source) and every event they produced. The original request
// and its events are left as they were.
type RequestReplayResponse struct {
	Requests []Request `json:"requests"`
	Events   []Event   `json:"events"`
}

// ReplayRequest replays a request through the full pipeline (POST
// /requests/{id}/replay). Unlike RetryRequest it has no eligibility check: it
// creates a new request and new events, re-running the connections' current
// filters, transformations and deduplication. Pass nil for the default target.
func (c *Client) ReplayRequest(ctx context.Context, requestID string, body *RequestReplayRequest) (*RequestReplayResponse, error) {
	path, err := apiPath("requests", requestID, "replay")
	if err != nil {
		return nil, err
	}
	if body == nil {
		body = &RequestReplayRequest{}
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request replay body: %w", err)
	}
	resp, err := c.Post(ctx, path, data, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := checkAndPrintError(resp); err != nil {
		return nil, err
	}

	var out RequestReplayResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("failed to parse request replay response: %w", err)
	}
	return &out, nil
}

// GetRequestEvents returns the list of events for a request (GET /requests/{id}/events)
func (c *Client) GetRequestEvents(ctx context.Context, requestID string, params map[string]string) (*EventListResponse, error) {
	path, err := apiPath("requests", requestID, "events")
	if err != nil {
		return nil, err
	}
	// Through listQuery like the other event lists, so a comma-separated
	// list-valued filter is sent as a list. This built its own query and was
	// missed by #411, so --delivery-group a,b still went out as one value.
	queryStr := ""
	if len(params) > 0 {
		queryStr = listQuery(params).Encode()
	}
	resp, err := c.Get(ctx, path, queryStr, nil)
	if err != nil {
		return nil, err
	}
	var result EventListResponse
	_, err = postprocessJsonResponse(resp, &result)
	if err != nil {
		return nil, fmt.Errorf("failed to parse request events response: %w", err)
	}
	return &result, nil
}

// GetRequestIgnoredEvents returns the list of ignored events for a request (GET /requests/{id}/ignored_events)
func (c *Client) GetRequestIgnoredEvents(ctx context.Context, requestID string, params map[string]string) (*IgnoredEventListResponse, error) {
	path, err := apiPath("requests", requestID, "ignored_events")
	if err != nil {
		return nil, err
	}
	queryStr := ""
	if len(params) > 0 {
		q := url.Values{}
		for k, v := range params {
			q.Add(k, v)
		}
		queryStr = q.Encode()
	}
	resp, err := c.Get(ctx, path, queryStr, nil)
	if err != nil {
		return nil, err
	}
	var result IgnoredEventListResponse
	_, err = postprocessJsonResponse(resp, &result)
	if err != nil {
		return nil, fmt.Errorf("failed to parse request ignored events response: %w", err)
	}
	return &result, nil
}

// GetRequestRawBody returns the raw body of a request (GET /requests/{id}/raw_body)
func (c *Client) GetRequestRawBody(ctx context.Context, requestID string) ([]byte, error) {
	path, err := apiPath("requests", requestID, "raw_body")
	if err != nil {
		return nil, err
	}
	resp, err := c.Get(ctx, path, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := checkAndPrintError(resp); err != nil {
		return nil, err
	}
	return io.ReadAll(resp.Body)
}
