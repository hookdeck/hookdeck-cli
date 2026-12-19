package hookdeck

import (
	"context"
	"encoding/json"
	"fmt"
)

// Organization is the current organization, as the 2026-09-01 API returns it
// from /organizations/current.
type Organization struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Slug                 string   `json:"slug,omitempty"`
	Domains              []string `json:"domains,omitempty"`
	Sandbox              bool     `json:"sandbox"`
	MFARequired          bool     `json:"mfa_required"`
	SSOEnabled           bool     `json:"sso_enabled"`
	DirectorySyncEnabled bool     `json:"directory_sync_enabled"`
	UpdatedAt            string   `json:"updated_at,omitempty"`
	CreatedAt            string   `json:"created_at,omitempty"`
}

// OrganizationUpdateRequest is the body of PUT /organizations/current. The
// API takes only the name (50 characters at most).
type OrganizationUpdateRequest struct {
	Name string `json:"name,omitempty"`
}

// GetOrganization returns the organization the key belongs to. Called without
// a project, like every organization route (see withoutProjectScope).
func (c *Client) GetOrganization(ctx context.Context) (*Organization, error) {
	path, err := apiPath("organizations", "current")
	if err != nil {
		return nil, err
	}
	res, err := c.withoutProjectScope().Get(ctx, path, "", nil)
	if err != nil {
		return nil, err
	}
	org := &Organization{}
	if _, err := postprocessJsonResponse(res, org); err != nil {
		return nil, fmt.Errorf("failed to parse organization response: %w", err)
	}
	return org, nil
}

// UpdateOrganization renames the current organization.
func (c *Client) UpdateOrganization(ctx context.Context, input OrganizationUpdateRequest) (*Organization, error) {
	path, err := apiPath("organizations", "current")
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	res, err := c.withoutProjectScope().Put(ctx, path, data, nil)
	if err != nil {
		return nil, err
	}
	org := &Organization{}
	if _, err := postprocessJsonResponse(res, org); err != nil {
		return nil, fmt.Errorf("failed to parse organization response: %w", err)
	}
	return org, nil
}
