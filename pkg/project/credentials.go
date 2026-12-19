package project

import (
	"errors"
	"fmt"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// ErrProjectScopedCredentials is returned when the stored CLI key is valid but
// limited to a single project (for example after hookdeck ci).
var ErrProjectScopedCredentials = errors.New(
	"this credential is scoped to a single project and cannot list all projects; " +
		"keys from hookdeck ci are project-scoped; " +
		"run hookdeck login in an interactive terminal, or hookdeck login --cli-key with a product CLI key for account-wide access",
)

// ErrCIScopedCredentials is an alias for ErrProjectScopedCredentials.
var ErrCIScopedCredentials = ErrProjectScopedCredentials

// ValidateCredentials calls GET /cli-auth/validate without sending X-Hookdeck-Team-ID.
func ValidateCredentials(config *config.Config) (*hookdeck.ValidateAPIKeyResponse, error) {
	return config.GetAPIClient().ValidateAPIKey()
}

// CanSwitchProjects reports whether a validated key can work in more than one
// project: a key with a user (hookdeck login, hookdeck login --cli-key), or an
// organization API key saved by `hookdeck ci`, which names its
// project on each request. A `hookdeck ci` key minted for one project can't.
func CanSwitchProjects(response *hookdeck.ValidateAPIKeyResponse) bool {
	return response != nil && (response.UserID != "" || response.OrgLevel)
}

// EnsureUserAssociatedCredentials rejects project-scoped keys before cross-project calls.
// Despite the name, an organization API key passes too: it has no user,
// but it can list and switch the projects of its organization.
func EnsureUserAssociatedCredentials(config *config.Config) error {
	response, err := ValidateCredentials(config)
	if err != nil {
		return err
	}
	if !CanSwitchProjects(response) {
		return ErrProjectScopedCredentials
	}
	return nil
}

// EnsureUserAssociatedClient rejects project-scoped keys for an in-memory API client.
func EnsureUserAssociatedClient(client *hookdeck.Client) error {
	if client == nil || client.APIKey == "" {
		return fmt.Errorf("not authenticated")
	}
	response, err := client.ValidateAPIKey()
	if err != nil {
		return err
	}
	if !CanSwitchProjects(response) {
		return ErrProjectScopedCredentials
	}
	return nil
}

// CredentialsLackUserAssociation reports whether validate succeeded for a project-scoped key:
// one with no user that isn't an organization API key either (see CanSwitchProjects).
func CredentialsLackUserAssociation(client *hookdeck.Client) (bool, error) {
	if client == nil || client.APIKey == "" {
		return false, nil
	}
	response, err := client.ValidateAPIKey()
	if err != nil {
		return false, err
	}
	return !CanSwitchProjects(response), nil
}
