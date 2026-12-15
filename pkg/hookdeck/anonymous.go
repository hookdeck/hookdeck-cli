package hookdeck

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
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

// Launchers can supply the same campaign tags as Inspect. Never infer
// attribution from the shell, collect click IDs or forward a referrer's path.
func (c *Client) signupAttribution() map[string]string {
	if telemetryOptedOut(os.Getenv("HOOKDECK_CLI_TELEMETRY_DISABLED"), c.TelemetryDisabled || GetTelemetryInstance().Disabled) {
		return nil
	}
	tags := make(map[string]string)
	for _, name := range []string{"utm_source", "utm_medium", "utm_campaign", "utm_content", "utm_term"} {
		value := []rune(strings.TrimSpace(os.Getenv("HOOKDECK_" + strings.ToUpper(name))))
		if len(value) > 0 {
			tags[name] = string(value[:min(255, len(value))])
		}
	}
	ref, err := url.Parse(strings.TrimSpace(os.Getenv("HOOKDECK_REFERRER")))
	if err == nil && (ref.Scheme == "http" || ref.Scheme == "https") && ref.Hostname() != "" && len(ref.Hostname()) <= 255 {
		tags["referrer"] = ref.Hostname()
	}
	return tags
}

// ProvisionAnonymousProduct creates a profile on first use or resumes the one
// identified by the claim token. Never send project credentials to this route.
func (c *Client) ProvisionAnonymousProduct(ctx context.Context, product, claimToken string) (*AnonymousProduct, error) {
	body := struct {
		Product     string            `json:"product"`
		ClaimToken  string            `json:"claim_token,omitempty"`
		Attribution map[string]string `json:"attribution,omitempty"`
	}{Product: product, ClaimToken: claimToken}
	if claimToken == "" {
		body.Attribution = c.signupAttribution()
	}
	payload, err := json.Marshal(body)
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
