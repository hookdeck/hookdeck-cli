package login

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	configpkg "github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// ErrNoUnclaimedAgent is returned by hookdeck claim when the active profile has no claim token.
var ErrNoUnclaimedAgent = errors.New(
	"no unclaimed agent registration is saved on this profile; " +
		"run 'hookdeck login --agent' to create an agent account or 'hookdeck login --agent --email <email>' to request access to an existing account",
)

// ErrAgentClaimSuperseded is returned when the active profile was logged out or replaced
// on disk while waiting for a claim to complete.
var ErrAgentClaimSuperseded = errors.New(
	"the active profile was logged out or changed while waiting for claim approval; refusing to overwrite credentials",
)

// AgentLoginResult describes the outcome of an agent sign-up or claim command.
// Secret values (access_token, claim_token, identity_assertion) are saved in the
// profile config file and intentionally omitted from stdout / JSON output.
type AgentLoginResult struct {
	Status            string `json:"status"`
	RegistrationID    string `json:"registration_id,omitempty"`
	RegistrationType  string `json:"registration_type,omitempty"`
	VerificationURI   string `json:"verification_uri,omitempty"`
	UserCode          string `json:"user_code,omitempty"`
	ExpiresIn         int    `json:"expires_in,omitempty"`
	Interval          int    `json:"interval,omitempty"`
	Scope             string `json:"scope,omitempty"`
	OrganizationName  string `json:"organization_name,omitempty"`
	ProjectID         string `json:"project_id,omitempty"`
	ProjectName       string `json:"project_name,omitempty"`
	UserName          string `json:"user_name,omitempty"`
	UserEmail         string `json:"user_email,omitempty"`
	ClaimTokenExpires string `json:"claim_token_expires,omitempty"`
}

// ClaimReadyFunc is invoked as soon as a verification URL and 6-digit code are ready,
// before polling begins, so human-mode callers can display them immediately.
type ClaimReadyFunc func(claim *hookdeck.AgentClaimBlock)

// AgentAnonymousLogin registers an anonymous agent account, exchanges its identity assertion
// for an access token, validates the key to populate project metadata, and persists the profile.
func AgentAnonymousLogin(ctx context.Context, cfg *configpkg.Config) (*AgentLoginResult, error) {
	if path := cfg.GetConfigFile(); path != "" {
		lock, err := lockProfileSignup(ctx, path)
		if err != nil {
			return nil, err
		}
		defer lock.Unlock()
	}
	if err := cfg.CheckLoginReplacement(); err != nil {
		return nil, err
	}
	client, err := newUnauthenticatedClient(cfg)
	if err != nil {
		return nil, err
	}

	reg, err := client.RegisterAnonymousAgent(ctx)
	if err != nil {
		return nil, err
	}

	tok, err := client.ExchangeAgentAssertion(ctx, reg.IdentityAssertion)
	if err != nil {
		return nil, err
	}

	validated, err := validateAgentAccessToken(ctx, cfg, tok.AccessToken)
	if err != nil {
		return nil, err
	}

	var products configpkg.ProductLogins
	if reg.UnifiedProfile {
		expiry, err := time.Parse(time.RFC3339, reg.ClaimTokenExpires)
		identity := configpkg.Profile{ProjectMode: validated.ProjectMode, ProjectType: validated.ProjectType}
		if err != nil || !expiry.After(time.Now()) || !validated.UserIsGuest || validated.UserID == "" ||
			validated.ProjectID == "" || identity.ResolveProjectType() != configpkg.ProjectTypeEventGateway ||
			reg.RegistrationID == "" || reg.ClaimToken == "" {
			return nil, errors.New("the agent registration did not return a valid unclaimed Gateway project")
		}
		products = configpkg.ProductLogins{
			Origin:           cfg.APIBaseURL,
			Gateway:          configpkg.ProductLogin{Key: tok.AccessToken, ProjectID: validated.ProjectID},
			GatewayExpiresAt: reg.ClaimTokenExpires,
		}
	}
	if err := cfg.CheckLoginReplacement(); err != nil {
		return nil, err
	}
	cfg.Profile.ApplyAgentCredentials(
		tok.AccessToken,
		reg.RegistrationID,
		reg.ClaimToken,
		reg.IdentityAssertion,
		validated,
	)
	cfg.Profile.Products = products
	if err := persistAgentProfile(cfg); err != nil {
		return nil, err
	}

	res := &AgentLoginResult{
		Status:            "authenticated",
		RegistrationID:    reg.RegistrationID,
		RegistrationType:  reg.RegistrationType,
		Scope:             tok.Scope,
		ClaimTokenExpires: reg.ClaimTokenExpires,
	}
	applyValidatedToResult(res, validated)
	return res, nil
}

// AgentEmailLogin starts the email (service_auth) path for an agent.
// It persists the registration ID and claim token right away so interrupted waits
// or --no-wait flows can resume with `hookdeck claim --poll`.
func AgentEmailLogin(
	ctx context.Context,
	cfg *configpkg.Config,
	email string,
	noWait bool,
	onClaimReady ClaimReadyFunc,
) (*AgentLoginResult, error) {
	if err := cfg.CheckLoginReplacement(); err != nil {
		return nil, err
	}
	client, err := newUnauthenticatedClient(cfg)
	if err != nil {
		return nil, err
	}

	reg, err := client.RegisterAgentWithEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if reg.Claim == nil {
		return nil, fmt.Errorf("agent registration response did not include a claim code")
	}

	// Preserve any existing APIKey/project on the profile until the new claim actually
	// succeeds so an abandoned or --no-wait email login never logs the user out.
	if err := cfg.CheckLoginReplacement(); err != nil {
		return nil, err
	}
	cfg.Profile.AgentRegistrationID = reg.RegistrationID
	cfg.Profile.AgentClaimToken = reg.ClaimToken
	if err := persistAgentProfile(cfg); err != nil {
		return nil, err
	}

	if onClaimReady != nil {
		onClaimReady(reg.Claim)
	}

	if noWait {
		return &AgentLoginResult{
			Status:            "pending_claim",
			RegistrationID:    reg.RegistrationID,
			RegistrationType:  reg.RegistrationType,
			VerificationURI:   reg.Claim.VerificationURI,
			UserCode:          reg.Claim.UserCode,
			ExpiresIn:         reg.Claim.ExpiresIn,
			Interval:          reg.Claim.Interval,
			ClaimTokenExpires: reg.ClaimTokenExpires,
		}, nil
	}

	sourcePath, err := cfg.TargetConfigPath()
	if err != nil {
		return nil, err
	}
	return finishAgentClaimPoll(ctx, cfg, client, reg.RegistrationID, reg.ClaimToken, sourcePath, reg.Claim.Interval, reg.Claim.ExpiresIn, false, false)
}

// AgentStartClaim starts a new 10-minute claim attempt for the active profile's saved claim token.
// When noWait is false, it polls until the person completes the claim and saves the new key.
func AgentStartClaim(
	ctx context.Context,
	cfg *configpkg.Config,
	noWait bool,
	onClaimReady ClaimReadyFunc,
) (*AgentLoginResult, error) {
	claimToken := cfg.Profile.AgentClaimToken
	if claimToken == "" {
		return nil, ErrNoUnclaimedAgent
	}

	client, err := newUnauthenticatedClient(cfg)
	if err != nil {
		return nil, err
	}

	sourcePath := cfg.GetConfigFile()
	started, err := client.StartAgentClaim(ctx, claimToken)
	if err != nil {
		var authErr *hookdeck.AgentAuthError
		if errors.As(err, &authErr) && authErr.IsAlreadyClaimed() {
			// If the registration was already claimed before claim_token_expires_at,
			// POST /agent/token returns the post-claim credentials immediately.
			if tok, pollErr := client.PollAgentClaimToken(ctx, claimToken); pollErr == nil {
				return saveClaimedAgentToken(ctx, cfg, cfg.Profile.AgentRegistrationID, claimToken, sourcePath, tok)
			} else if cfg.Profile.HasProductLogins() {
				if errors.As(pollErr, &authErr) && authErr.IsExpiredToken() {
					message := "Gateway was claimed, but the collection window expired. " + ProjectSignInHelp
					if cfg.Profile.Products.Inspect.Key != "" {
						message += " Your Inspect sandbox is unchanged."
					}
					return nil, errors.New(message)
				}
				return nil, pollErr
			}
		}
		return nil, profileError(&cfg.Profile, err)
	}
	before := cfg.Profile.Products
	if err := syncClaimGateway(ctx, cfg, started); err != nil {
		return nil, err
	}
	if cfg.IsLocalOnly() && before != cfg.Profile.Products {
		sourcePath, err = cfg.TargetConfigPath()
		if err != nil {
			return nil, err
		}
	}

	if onClaimReady != nil {
		onClaimReady(&started.ClaimAttempt)
	}

	regID := started.RegistrationID
	if regID == "" {
		regID = cfg.Profile.AgentRegistrationID
	}

	if noWait {
		return &AgentLoginResult{
			Status:          "pending_claim",
			RegistrationID:  regID,
			VerificationURI: started.ClaimAttempt.VerificationURI,
			UserCode:        started.ClaimAttempt.UserCode,
			ExpiresIn:       started.ClaimAttempt.ExpiresIn,
			Interval:        started.ClaimAttempt.Interval,
		}, nil
	}

	return finishAgentClaimPoll(ctx, cfg, client, regID, claimToken, sourcePath, started.ClaimAttempt.Interval, started.ClaimAttempt.ExpiresIn, false, false)
}

// AgentPollClaim checks whether a previously started claim attempt has completed.
// It tries one immediate poll first; if noWait is true and the claim is still pending,
// it returns Status "pending_claim" without blocking. Otherwise it continues polling until claimed.
func AgentPollClaim(
	ctx context.Context,
	cfg *configpkg.Config,
	noWait bool,
) (*AgentLoginResult, error) {
	claimToken := cfg.Profile.AgentClaimToken
	if claimToken == "" {
		return nil, ErrNoUnclaimedAgent
	}

	client, err := newUnauthenticatedClient(cfg)
	if err != nil {
		return nil, err
	}

	return finishAgentClaimPoll(ctx, cfg, client, cfg.Profile.AgentRegistrationID, claimToken, cfg.GetConfigFile(), 5, 600, true, noWait)
}

func finishAgentClaimPoll(
	ctx context.Context,
	cfg *configpkg.Config,
	client *hookdeck.Client,
	registrationID string,
	claimToken string,
	sourcePath string,
	intervalSeconds int,
	expiresInSeconds int,
	checkImmediately bool,
	singleCheckOnly bool,
) (*AgentLoginResult, error) {
	interval := time.Duration(intervalSeconds) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	timeout := time.Duration(expiresInSeconds+60) * time.Second
	if timeout <= 0 {
		timeout = 11 * time.Minute
	}
	initialDelay := interval

	// Only poll immediately when resuming an already-started claim (--poll); newly started
	// claims wait one full interval before the first poll so they don't burn a wasted t=0ms request.
	if checkImmediately {
		tok, err := client.PollAgentClaimToken(ctx, claimToken)
		if err == nil {
			return saveClaimedAgentToken(ctx, cfg, registrationID, claimToken, sourcePath, tok)
		}
		var authErr *hookdeck.AgentAuthError
		if !errors.As(err, &authErr) || (!authErr.IsAuthorizationPending() && !authErr.IsSlowDown() && !authErr.IsRateLimited()) {
			return nil, profileError(&cfg.Profile, err)
		}
		if singleCheckOnly {
			return &AgentLoginResult{
				Status:         "pending_claim",
				RegistrationID: registrationID,
				Interval:       intervalSeconds,
			}, nil
		}
		if authErr.IsSlowDown() {
			interval += 5 * time.Second
			if interval > 30*time.Second {
				interval = 30 * time.Second
			}
			initialDelay = interval
		}
		if authErr.IsRateLimited() && authErr.RetryAfter > initialDelay {
			initialDelay = authErr.RetryAfter
		}
	}

	tok, err := client.WaitForAgentClaimTokenAfter(ctx, claimToken, initialDelay, interval, timeout)
	if err != nil {
		return nil, profileError(&cfg.Profile, err)
	}
	return saveClaimedAgentToken(ctx, cfg, registrationID, claimToken, sourcePath, tok)
}

func saveClaimedAgentToken(
	ctx context.Context,
	cfg *configpkg.Config,
	registrationID string,
	expectedClaimToken string,
	sourcePath string,
	tok *hookdeck.AgentTokenResponse,
) (*AgentLoginResult, error) {
	var products configpkg.ProductLogins
	var validated *hookdeck.ValidateAPIKeyResponse
	var err error
	if cfg.Profile.HasProductLogins() {
		if registrationID != cfg.Profile.AgentRegistrationID {
			return nil, ErrAgentClaimSuperseded
		}
		products, validated, err = validateClaimedGateway(ctx, cfg, tok)
	} else {
		validated, err = validateAgentAccessToken(ctx, cfg, tok.AccessToken)
	}
	if err != nil {
		return nil, err
	}

	// Ensure the active profile was not logged out or replaced on disk while we were waiting.
	if sourcePath != "" && expectedClaimToken != "" {
		diskProfile, exists, err := cfg.ReadProfileFromPath(sourcePath)
		if err != nil {
			return nil, err
		}
		// Older CLI versions replace api_key without knowing about product keys.
		if !exists || diskProfile.AgentClaimToken != expectedClaimToken ||
			diskProfile.Products != cfg.Profile.Products || diskProfile.APIKey != cfg.Profile.APIKey {
			return nil, ErrAgentClaimSuperseded
		}
	}

	// Re-read the config file from disk before writing so concurrent edits to other
	// profiles during a long poll are preserved.
	if err := cfg.ReloadViperFromDisk(); err != nil {
		return nil, err
	}

	// Report the approved Gateway project while leaving an active Inspect
	// selection and its original login in place on disk.
	selected := cfg.Profile.ProjectId
	cfg.Profile.ApplyAgentCredentials(
		tok.AccessToken,
		registrationID,
		"",
		tok.IdentityAssertion,
		validated,
	)
	if products.Origin != "" {
		cfg.Profile.Products = products
		cfg.Profile.SelectProduct(selected)
	}
	if err := persistAgentProfile(cfg); err != nil {
		return nil, err
	}

	res := &AgentLoginResult{
		Status:         "claimed",
		RegistrationID: registrationID,
		Scope:          tok.Scope,
	}
	applyValidatedToResult(res, validated)
	return res, nil
}

func newUnauthenticatedClient(cfg *configpkg.Config) (*hookdeck.Client, error) {
	if err := cfg.Profile.CheckProductOrigin(); err != nil {
		return nil, err
	}
	parsedBaseURL, err := url.Parse(cfg.APIBaseURL)
	if err != nil {
		return nil, err
	}
	return &hookdeck.Client{
		BaseURL:           parsedBaseURL,
		TelemetryDisabled: cfg.TelemetryDisabled,
	}, nil
}

func validateAgentAccessToken(
	ctx context.Context,
	cfg *configpkg.Config,
	accessToken string,
) (*hookdeck.ValidateAPIKeyResponse, error) {
	parsedBaseURL, err := url.Parse(cfg.APIBaseURL)
	if err != nil {
		return nil, err
	}
	client := &hookdeck.Client{
		BaseURL:           parsedBaseURL,
		APIKey:            accessToken,
		TelemetryDisabled: cfg.TelemetryDisabled,
	}
	return client.ValidateAPIKeyContext(ctx)
}

func persistAgentProfile(cfg *configpkg.Config) error {
	if cfg.IsLocalOnly() {
		if _, err := cfg.SaveProfileToLocal(); err != nil {
			return err
		}
		cfg.RefreshCachedAPIClient()
		return nil
	}
	if err := cfg.Profile.SaveProfile(); err != nil {
		return err
	}
	if err := cfg.Profile.UseProfile(); err != nil {
		return err
	}
	cfg.RefreshCachedAPIClient()
	return nil
}

func applyValidatedToResult(res *AgentLoginResult, validated *hookdeck.ValidateAPIKeyResponse) {
	if validated == nil {
		return
	}
	res.OrganizationName = validated.OrganizationName
	res.ProjectID = validated.ProjectID
	res.ProjectName = validated.ProjectName
	res.UserName = validated.UserName
	res.UserEmail = validated.UserEmail
}
