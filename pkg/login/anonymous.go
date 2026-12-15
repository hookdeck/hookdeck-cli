package login

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gofrs/flock"
	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

// EnsureProduct selects the requested credential for this invocation. Only an
// empty profile can start a registration. The other product is always added
// using that registration's private claim token, never the first product's key.
// It reports whether a new credential was saved.
func EnsureProduct(ctx context.Context, cfg *config.Config, product string) (bool, error) {
	if product != hookdeck.ProductInspect && product != hookdeck.ProductGateway {
		return false, errors.New("unknown anonymous product")
	}
	p := &cfg.Profile
	// Before there is a token, two CLI processes have no shared identity on
	// the server to lock. Serialise first use and adopt a just-created profile.
	if path := cfg.GetConfigFile(); path != "" && p.APIKey == "" && p.AgentRegistrationID == "" && p.AgentClaimToken == "" {
		lock := flock.New(path + ".signup.lock")
		lockCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()
		if _, err := lock.TryLockContext(lockCtx, 50*time.Millisecond); err != nil {
			return false, fmt.Errorf("could not lock the profile for sign-up: %w", err)
		}
		defer lock.Unlock()
		current, _, err := cfg.ReadProfileFromPath(path)
		if err != nil {
			return false, err
		}
		if current.HasProductLogins() && current.AgentClaimToken != "" {
			current.Config = cfg
			*p = current
		} else if current.APIKey != "" || current.AgentRegistrationID != "" || current.AgentClaimToken != "" {
			return false, errors.New("the active profile changed during sign-up. Retry the command")
		}
	}
	if err := p.CheckProductOrigin(); err != nil {
		return false, err
	}
	if !p.HasProductLogins() {
		if p.APIKey != "" {
			return false, nil // Keep the user's existing login and project selection.
		}
		if p.AgentClaimToken != "" || p.AgentRegistrationID != "" {
			return false, errors.New("finish the pending connection with 'hookdeck claim --poll' before starting a new project")
		}
	} else {
		target := p.Products.Inspect
		if product == hookdeck.ProductGateway {
			target = p.Products.Gateway
			if p.GatewayExpired() {
				target = config.ProductLogin{}
			}
		}
		if target.Key != "" && p.SelectProduct(target.ProjectID) {
			cfg.RefreshCachedAPIClient()
			return false, nil
		}
		if p.AgentClaimToken == "" {
			return false, fmt.Errorf("this profile has no approved %s project. Use a different profile or sign in with 'hookdeck login --cli-key'", product)
		}
	}

	client, err := newUnauthenticatedClient(cfg)
	if err != nil {
		return false, err
	}
	resp, err := client.ProvisionAnonymousProduct(ctx, product, p.AgentClaimToken)
	if err != nil {
		var authErr *hookdeck.AgentAuthError
		// Older APIs and disabled deployments keep their original sign-in flow.
		// A failed resume must never create a second anonymous identity.
		if !p.HasProductLogins() && errors.As(err, &authErr) && authErr.IsNotEnabled() {
			return false, nil
		}
		return false, err
	}
	if p.HasProductLogins() && resp.RegistrationID != p.AgentRegistrationID {
		return false, errors.New("the API returned a different anonymous registration")
	}
	if err := validators.APIKey(resp.AccessToken); err != nil {
		return false, err
	}
	products := p.Products
	products.Origin = cfg.APIBaseURL
	credential := config.ProductLogin{Key: resp.AccessToken, ProjectID: resp.ProjectID}
	switch product {
	case hookdeck.ProductInspect:
		products.Inspect = credential
	case hookdeck.ProductGateway:
		expiry, err := time.Parse(time.RFC3339, resp.ExpiresAt)
		if err != nil || !expiry.After(time.Now()) {
			return false, errors.New("the anonymous Gateway project has no valid expiry")
		}
		products.Gateway = credential
		products.GatewayExpiresAt = resp.ExpiresAt
	}
	if products.Inspect.Key == products.Gateway.Key || products.Inspect.ProjectID == products.Gateway.ProjectID {
		return false, errors.New("the API did not return separate project credentials")
	}
	if path := cfg.GetConfigFile(); path != "" {
		disk, _, err := cfg.ReadProfileFromPath(path)
		if err != nil {
			return false, err
		}
		if disk.APIKey != p.APIKey || disk.AgentClaimToken != p.AgentClaimToken || disk.Products != p.Products {
			return false, errors.New("the active profile changed during sign-up. Retry the command")
		}
		if err := cfg.ReloadViperFromDisk(); err != nil {
			return false, err
		}
	}
	p.Products = products
	p.AgentRegistrationID = resp.RegistrationID
	p.AgentClaimToken = resp.ClaimToken
	p.SelectProduct(resp.ProjectID)
	if err := persistAgentProfile(cfg); err != nil {
		return false, err
	}
	return true, nil
}

// validateClaimedProducts verifies the entire response before replacing any
// credentials. Only Gateway can legitimately disappear while approval is pending.
func validateClaimedProducts(ctx context.Context, cfg *config.Config, tok *hookdeck.AgentTokenResponse) (config.ProductLogins, *hookdeck.ValidateAPIKeyResponse, error) {
	saved := &cfg.Profile
	result := config.ProductLogins{Origin: saved.Products.Origin}
	invalid := errors.New("the claim did not return the expected project credentials")
	if len(tok.Products) == 0 || len(tok.Products) > 2 || tok.AccessToken != tok.Products[0].AccessToken {
		return result, nil, invalid
	}
	var selected *hookdeck.ValidateAPIKeyResponse
	for _, token := range tok.Products {
		project := config.ProductLogin{Key: token.AccessToken, ProjectID: token.ProjectID}
		var expectedType string
		switch token.Product {
		case hookdeck.ProductInspect:
			if token.ProjectID != saved.Products.Inspect.ProjectID || result.Inspect.Key != "" {
				return result, nil, invalid
			}
			expectedType = config.ProjectTypeConsole
			result.Inspect = project
		case hookdeck.ProductGateway:
			if token.ProjectID != saved.Products.Gateway.ProjectID || result.Gateway.Key != "" {
				return result, nil, invalid
			}
			expectedType = config.ProjectTypeEventGateway
			result.Gateway = project
		default:
			return result, nil, invalid
		}
		if token.ProjectID == "" || token.AccessToken == "" || token.AccessToken == saved.Products.Inspect.Key || token.AccessToken == saved.Products.Gateway.Key {
			return result, nil, invalid
		}
		user, err := validateAgentAccessToken(ctx, cfg, token.AccessToken)
		if err != nil {
			return result, nil, err
		}
		identity := config.Profile{ProjectType: user.ProjectType, ProjectMode: user.ProjectMode}
		if user.UserID == "" || user.UserIsGuest || user.ProjectID != token.ProjectID || identity.ResolveProjectType() != expectedType || (selected != nil && user.UserID != selected.UserID) {
			return result, nil, invalid
		}
		if selected == nil || token.ProjectID == saved.ProjectId {
			selected = user
		}
	}
	if (saved.Products.Inspect.Key != "" && result.Inspect.Key == "") || (saved.Products.Gateway.Key != "" && result.Gateway.Key == "" && !saved.GatewayExpired()) {
		return result, nil, invalid
	}
	return result, selected, nil
}
