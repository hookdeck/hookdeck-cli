package config

import (
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type Profile struct {
	Name      string // profile name
	APIKey    string
	ProjectId string
	// ProjectMode is the pre-2026-09-01 vocabulary, kept only so older CLIs
	// reading the same config still resolve a project. Use ProjectType.
	ProjectMode string
	ProjectType string // display type: Gateway, Outpost, Console
	GuestURL    string // URL to create permanent account for guest users

	AgentRegistrationID    string // auth.md registration ID for an agent login
	AgentClaimToken        string // auth.md claim token while the agent registration is unclaimed
	AgentIdentityAssertion string // auth.md identity_assertion JWT for token exchange

	Products ProductLogins

	Config *Config
}

// getConfigField returns the configuration field for the specific profile
func (p *Profile) getConfigField(field string) string {
	return p.Name + "." + field
}

// ResolveProjectType returns the API project type for this profile: the stored
// type if there is one, otherwise derived from the legacy mode. Values written
// by older CLIs held a display label, so everything goes through
// NormalizeProjectType rather than being trusted as-is.
func (p *Profile) ResolveProjectType() string {
	if t := NormalizeProjectType(p.ProjectType); t != "" {
		return t
	}
	return ModeToType(p.ProjectMode)
}

// persistedProjectType is the value written to the project_type config key.
//
// The label, not the API type: the file is shared with older CLIs that only
// understand the label, and both versions rewrite it. Reads normalize, so
// nothing is lost.
func (p *Profile) persistedProjectType() string {
	if label := TypeLabel(p.ResolveProjectType()); label != "" {
		return label
	}
	// Unrecognized: keep the raw value. It must survive a load-and-save, or this
	// CLI erases a setting a newer one relies on.
	return p.ProjectType
}

func (p *Profile) SaveProfile() error {
	p.Config.viper.Set(p.getConfigField("api_key"), p.APIKey)
	p.Config.viper.Set(p.getConfigField("project_id"), p.ProjectId)
	p.Config.viper.Set(p.getConfigField("project_mode"), p.ProjectMode)
	p.Config.viper.Set(p.getConfigField("project_type"), p.persistedProjectType())
	p.Config.viper.Set(p.getConfigField("guest_url"), p.GuestURL)
	p.Config.viper.Set(p.getConfigField("agent_registration_id"), p.AgentRegistrationID)
	p.Config.viper.Set(p.getConfigField("agent_claim_token"), p.AgentClaimToken)
	p.Config.viper.Set(p.getConfigField("agent_identity_assertion"), p.AgentIdentityAssertion)

	for key, value := range p.productFields() {
		field := p.getConfigField(key)
		if *value != "" || p.Config.viper.IsSet(field) {
			p.Config.viper.Set(field, *value)
		}
	}

	if err := p.removeLegacyConfigKeys(); err != nil {
		return err
	}

	return p.Config.writeConfig()
}

func (p *Profile) removeLegacyConfigKeys() error {
	legacyKeys := []string{"workspace_id", "workspace_mode", "team_id", "team_mode"}
	configFile := p.Config.viper.ConfigFileUsed()
	var err error
	for _, key := range legacyKeys {
		p.Config.viper, err = removeKey(p.Config.viper, p.getConfigField(key))
		if err != nil {
			return err
		}
		p.Config.viper, err = removeKey(p.Config.viper, key)
		if err != nil {
			return err
		}
	}
	if configFile != "" {
		p.Config.viper.SetConfigFile(configFile)
	}
	return nil
}

func (p *Profile) RemoveProfile() error {
	var err error
	runtimeViper := p.Config.viper

	runtimeViper, err = removeKey(runtimeViper, "profile")
	if err != nil {
		return err
	}
	runtimeViper, err = removeKey(runtimeViper, p.Name)
	if err != nil {
		return err
	}

	runtimeViper.SetConfigType("toml")
	runtimeViper.SetConfigFile(p.Config.viper.ConfigFileUsed())
	p.Config.viper = runtimeViper
	return p.Config.writeConfig()
}

func (p *Profile) UseProfile() error {
	p.Config.viper.Set("profile", p.Name)
	return p.Config.writeConfig()
}

func (p *Profile) ValidateAPIKey() error {
	if err := p.CheckProductOrigin(); err != nil {
		return err
	}
	if p.APIKey == "" {
		return validators.ErrAPIKeyNotConfigured
	}
	return nil
}
