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

// ProjectSignInHelp keeps the current profile intact, including any other
// product that still works. Inspect-only owners can sign in from their sandbox.
const ProjectSignInHelp = "For Gateway, run 'hookdeck login --profile gateway-recovery' with a new profile name. For Inspect, use the listen command from your sandbox's Localhost destination."

// ReadOnlyListenError returns recovery instructions only when an API write
// failed because of the login's permissions. Other failures keep their cause.
func ReadOnlyListenError(err error) error {
	var apiErr *hookdeck.APIError
	if errors.As(err, &apiErr) && apiErr.Code == "READ_ONLY_SIGN_IN" {
		return errors.New("listening requires Read and write access. " + ProjectSignInHelp)
	}
	return nil
}

// EnsureProduct selects the requested credential for this invocation. Only an
// empty profile can start a registration. The other product is always added
// using that registration's private claim token, never the first product's key.
// It reports whether a new credential was saved.
func EnsureProduct(ctx context.Context, cfg *config.Config, product string) (bool, error) {
	return ensureProduct(ctx, cfg, product, false)
}

func savedProduct(p *config.Profile, product string) config.ProductLogin {
	if product == hookdeck.ProductInspect {
		return p.Products.Inspect
	}
	if p.GatewayExpired() {
		return config.ProductLogin{}
	}
	return p.Products.Gateway
}

func ensureProduct(ctx context.Context, cfg *config.Config, product string, keepSelection bool) (bool, error) {
	if product != hookdeck.ProductInspect && product != hookdeck.ProductGateway {
		return false, errors.New("unknown anonymous product")
	}
	p := &cfg.Profile
	if err := p.CheckProductOrigin(); err != nil {
		return false, err
	}
	selected := p.ProjectId
	fresh := p.APIKey == "" && p.AgentRegistrationID == "" && p.AgentClaimToken == ""
	adding := p.HasProductLogins() && p.AgentClaimToken != "" && savedProduct(p, product).Key == ""
	// Serialise changes to the product list. A second process may already
	// have saved the requested login by the time we acquire the lock.
	if path := cfg.GetConfigFile(); path != "" && (fresh || adding) {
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
		if adding && (current.AgentRegistrationID != p.AgentRegistrationID || current.AgentClaimToken != p.AgentClaimToken || current.Products.Origin != p.Products.Origin) {
			return false, ErrAgentClaimSuperseded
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
		target := savedProduct(p, product)
		if target.Key != "" && p.SelectProduct(target.ProjectID) {
			if keepSelection {
				p.SelectProduct(selected)
			}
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
		return false, profileError(p, err)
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
		if disk.APIKey != p.APIKey || disk.AgentRegistrationID != p.AgentRegistrationID || disk.AgentClaimToken != p.AgentClaimToken || disk.Products != p.Products {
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
	if keepSelection {
		p.SelectProduct(selected)
	}
	if err := persistAgentProfile(cfg); err != nil {
		return false, err
	}
	return true, nil
}

// Never discard the only proof automatically. Another copy of this profile
// may know about a project that was added after this file was saved.
var ErrGatewayExpired = errors.New("the unclaimed Gateway project expired. Run 'hookdeck logout' to clear this profile before starting again, or use a different profile")

func profileError(p *config.Profile, err error) error {
	var authErr *hookdeck.AgentAuthError
	if p.HasProductLogins() && p.GatewayExpired() && p.Products.Inspect.Key == "" &&
		errors.As(err, &authErr) && (authErr.Code == "claim_expired" || authErr.Code == "invalid_claim_token") {
		return ErrGatewayExpired
	}
	return err
}

// A local and global copy can share a claim proof but know different
// products. Sync a missing login before showing the approval link. While
// a claim is open Core only returns existing products for that proof.
func syncClaimProducts(ctx context.Context, cfg *config.Config, start *hookdeck.AgentClaimStartResponse) error {
	p := &cfg.Profile
	if !p.HasProductLogins() {
		return nil
	}
	if start.RegistrationID != p.AgentRegistrationID {
		return ErrAgentClaimSuperseded
	}
	items := start.Products
	if items == nil {
		return nil
	}
	if (!items.Inspect && !items.Gateway) || (!items.Inspect && p.Products.Inspect.Key != "") ||
		(!items.Gateway && savedProduct(p, hookdeck.ProductGateway).Key != "") {
		return errors.New("the projects in the claim don't match this profile. Use the most recent copy of the profile")
	}
	for _, item := range []struct {
		product string
		present bool
	}{{hookdeck.ProductInspect, items.Inspect}, {hookdeck.ProductGateway, items.Gateway}} {
		if item.present && savedProduct(p, item.product).Key == "" {
			if _, err := ensureProduct(ctx, cfg, item.product, true); err != nil {
				return fmt.Errorf("could not refresh %s before claiming: %w", item.product, err)
			}
		}
	}
	return nil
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
	// A second copy may predate one activation. Only the same registration
	// can add a sibling, and at least one known project must still match.
	// Older servers omit the ID, so their responses must match in full.
	if tok.RegistrationID != "" && tok.RegistrationID != saved.AgentRegistrationID {
		return result, nil, invalid
	}
	matched := false
	var selected *hookdeck.ValidateAPIKeyResponse
	for _, token := range tok.Products {
		project := config.ProductLogin{Key: token.AccessToken, ProjectID: token.ProjectID}
		var known config.ProductLogin
		var expectedType string
		switch token.Product {
		case hookdeck.ProductInspect:
			if result.Inspect.Key != "" {
				return result, nil, invalid
			}
			known = saved.Products.Inspect
			expectedType = config.ProjectTypeConsole
			result.Inspect = project
		case hookdeck.ProductGateway:
			if result.Gateway.Key != "" {
				return result, nil, invalid
			}
			known = saved.Products.Gateway
			expectedType = config.ProjectTypeEventGateway
			result.Gateway = project
		default:
			return result, nil, invalid
		}
		if token.ProjectID == "" || token.AccessToken == "" || token.AccessToken == saved.Products.Inspect.Key || token.AccessToken == saved.Products.Gateway.Key {
			return result, nil, invalid
		}
		if token.ProjectID == known.ProjectID {
			matched = true
		} else if known != (config.ProductLogin{}) || tok.RegistrationID == "" {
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
	if !matched || (saved.Products.Inspect.Key != "" && result.Inspect.Key == "") || (saved.Products.Gateway.Key != "" && result.Gateway.Key == "" && !saved.GatewayExpired()) {
		return result, nil, invalid
	}
	return result, selected, nil
}
