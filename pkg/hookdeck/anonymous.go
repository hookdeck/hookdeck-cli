package hookdeck

import (
	"context"
	"encoding/json"
	"fmt"
)

const (
	ProductInspect = "inspect"
	ProductGateway = "gateway"
)

// ProductToken is one project-scoped login returned by onboarding or a claim.
type ProductToken struct {
	Product     string `json:"product"`
	ProjectID   string `json:"team_id"`
	AccessToken string `json:"access_token"`
	ExpiresAt   string `json:"expires_at,omitempty"`
}

// AnonymousProduct is the credential for the requested product plus the
// registration used for subsequent activations and six-digit approval.
type AnonymousProduct struct {
	ProductToken
	RegistrationID string `json:"registration_id"`
	ClaimToken     string `json:"claim_token"`
}

// ProvisionAnonymousProduct creates a profile on first use or resumes the one
// identified by the claim token. Never send project credentials to this route.
func (c *Client) ProvisionAnonymousProduct(ctx context.Context, product, claimToken string) (*AnonymousProduct, error) {
	payload, err := json.Marshal(struct {
		Product    string `json:"product"`
		ClaimToken string `json:"claim_token,omitempty"`
	}{product, claimToken})
	if err != nil {
		return nil, err
	}
	var result AnonymousProduct
	if err := c.postAgentAuthJSON(ctx, AgentAuthPathPrefix+"/anonymous", payload, &result); err != nil {
		return nil, err
	}
	if result.Product != product || result.RegistrationID == "" || result.ClaimToken == "" || result.AccessToken == "" || result.ProjectID == "" || (claimToken != "" && result.ClaimToken != claimToken) {
		return nil, fmt.Errorf("the API returned an incomplete or mismatched anonymous project")
	}
	return &result, nil
}
