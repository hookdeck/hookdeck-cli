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

// ProjectSignInHelp keeps the existing profile intact during recovery.
const ProjectSignInHelp = "Run 'hookdeck login --profile gateway-recovery' with a new profile name and choose the Gateway project."

// Return recovery instructions only for an explicit permission denial.
// Leave all other failures to the caller so their original cause is visible.
func readOnlyError(err error, action string) error {
	var apiErr *hookdeck.APIError
	if errors.As(err, &apiErr) && apiErr.Code == "READ_ONLY_SIGN_IN" {
		return errors.New(action + " requires Read and write access. " + ProjectSignInHelp)
	}
	return nil
}

func ReadOnlyListenError(err error) error {
	return readOnlyError(err, "listening")
}

func ReadOnlyGatewayError(err error) error {
	return readOnlyError(err, "this action")
}

// EnsureProduct selects the requested credential for this invocation. Only an
// empty profile can start a registration. The other product is always added
// using that registration's private claim token, never the first product's key.
// It reports whether a new credential was saved.
func EnsureProduct(ctx context.Context, cfg *config.Config, product string) (bool, error) {
	return ensureProduct(ctx, cfg, product, false)
}

// ValidateInspect checks the sandbox itself. An optional browser signup
// upgrades the same key and is independent of the Gateway claim token.
func ValidateInspect(ctx context.Context, cfg *config.Config) (*hookdeck.ValidateAPIKeyResponse, error) {
	p := &cfg.Profile
	if err := p.CheckProductOrigin(); err != nil {
		return nil, err
	}
	inspect := p.Products.Inspect
	if !p.HasProductLogins() || inspect.Key == "" || inspect.ProjectID == "" {
		return nil, errors.New("there is no Inspect sandbox on this profile")
	}
	response, err := validateAgentAccessToken(ctx, cfg, inspect.Key)
	if err != nil {
		return nil, err
	}
	if response.UserID == "" || response.ProjectID != inspect.ProjectID || !config.IsConsoleProject(response.ProjectType, response.ProjectMode) {
		return nil, errors.New("the saved key could not be verified for this Inspect sandbox")
	}
	return response, nil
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
	if p.HasProductLogins() && errors.As(err, &authErr) && authErr.Code == "gateway_required" {
		return errors.New("only an active Gateway project needs a claim. Keep using Inspect without an account, or run 'hookdeck login --inspect' for optional sign-up")
	}
	if p.HasProductLogins() && p.GatewayExpired() && p.Products.Inspect.Key == "" &&
		errors.As(err, &authErr) && (authErr.Code == "claim_expired" || authErr.Code == "invalid_claim_token") {
		return ErrGatewayExpired
	}
	return err
}

// A local copy can predate Gateway activation. Never fetch Inspect, which
// stays with its original owner even after the claim is approved.
func syncClaimGateway(ctx context.Context, cfg *config.Config, start *hookdeck.AgentClaimStartResponse) error {
	p := &cfg.Profile
	if !p.HasProductLogins() {
		return nil
	}
	if start.RegistrationID != p.AgentRegistrationID {
		return ErrAgentClaimSuperseded
	}
	if start.Products == nil || !start.Products.Gateway || start.Products.Inspect {
		return errors.New("expected an approval for Gateway only. No credentials were changed")
	}
	if savedProduct(p, hookdeck.ProductGateway).Key == "" {
		if _, err := ensureProduct(ctx, cfg, hookdeck.ProductGateway, true); err != nil {
			return fmt.Errorf("could not refresh Gateway before claiming: %w", err)
		}
	}
	return nil
}

// Accept just one rotated Gateway key. A matching registration also lets a
// stale Inspect-only copy collect the approval without a second signup.
func validateClaimedGateway(ctx context.Context, cfg *config.Config, tok *hookdeck.AgentTokenResponse) (config.ProductLogins, *hookdeck.ValidateAPIKeyResponse, error) {
	p := &cfg.Profile
	result := p.Products
	invalid := errors.New("the claim did not return the expected project credentials for Gateway")
	if tok.RegistrationID == "" || tok.RegistrationID != p.AgentRegistrationID || len(tok.Products) != 1 {
		return result, nil, invalid
	}
	item := tok.Products[0]
	if item.Product != hookdeck.ProductGateway || item.ProjectID == "" || item.ProjectID == result.Inspect.ProjectID ||
		(item.ProjectID != result.Gateway.ProjectID && result.Gateway.ProjectID != "" && !p.GatewayExpired()) ||
		item.AccessToken == "" || item.AccessToken != tok.AccessToken ||
		item.AccessToken == result.Inspect.Key || item.AccessToken == result.Gateway.Key {
		return result, nil, invalid
	}
	user, err := validateAgentAccessToken(ctx, cfg, item.AccessToken)
	if err != nil {
		return result, nil, err
	}
	identity := config.Profile{ProjectType: user.ProjectType, ProjectMode: user.ProjectMode}
	if user.UserID == "" || user.UserIsGuest || user.ProjectID != item.ProjectID || identity.ResolveProjectType() != config.ProjectTypeEventGateway {
		return result, nil, invalid
	}
	result.Gateway = config.ProductLogin{Key: item.AccessToken, ProjectID: item.ProjectID}
	result.GatewayExpiresAt = ""
	return result, user, nil
}
