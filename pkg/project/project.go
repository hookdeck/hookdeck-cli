package project

import (
	"errors"
	"net/http"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// ListProjects includes the caller's own Inspect project. A unified profile has
// no account-wide credential, so each key must authorise its own project.
func ListProjects(cfg *config.Config) ([]hookdeck.Project, error) {
	if err := cfg.Profile.CheckProductOrigin(); err != nil {
		return nil, err
	}
	client := cfg.GetAPIClient()
	if !cfg.Profile.HasProductLogins() {
		if err := EnsureUserAssociatedCredentials(cfg); err != nil {
			return nil, err
		}
		return client.ListProjectsIncludingInspect()
	}

	logins := cfg.Profile.Products
	keys := []config.ProductLogin{logins.Inspect}
	if !cfg.Profile.GatewayExpired() {
		keys = append(keys, logins.Gateway)
	}
	var projects []hookdeck.Project
	var denied error
	for _, login := range keys {
		if login.ProjectID == "" || login.Key == "" {
			continue
		}
		scoped := &hookdeck.Client{BaseURL: client.BaseURL, APIKey: login.Key, TelemetryDisabled: client.TelemetryDisabled}
		items, err := scoped.ListProjectsIncludingInspect()
		if err != nil {
			var apiErr *hookdeck.APIError
			if hookdeck.IsUnauthorizedError(err) || (errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden) {
				// Revoking one product must not hide the other.
				denied = err
				continue
			}
			return nil, err
		}
		for _, item := range items {
			if item.Id == login.ProjectID {
				projects = append(projects, item)
				break
			}
		}
	}
	if len(projects) == 0 && denied != nil {
		return nil, denied
	}
	if len(projects) == 0 && cfg.Profile.GatewayExpired() && logins.Inspect.Key == "" {
		return nil, config.ErrGatewayExpired
	}
	return projects, nil
}
