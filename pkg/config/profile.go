package config

import (
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

// APIKeyTypeOrganization is Profile.APIKeyType for an organization API key.
const APIKeyTypeOrganization = "organization"

// IsOrgAPIKey reports whether the profile's key is an organization API key, sent
// to the API as it is rather than as a CLI key.
func (p *Profile) IsOrgAPIKey() bool {
	return p.APIKeyType == APIKeyTypeOrganization
}

type Profile struct {
	Name      string // profile name
	APIKey    string
	ProjectId string
	// ProjectMode is the pre-2026-09-01 vocabulary, kept only so older CLIs
	// reading the same config still resolve a project. Use ProjectType.
	ProjectMode string
	ProjectType string // display type: Gateway, Outpost, Console
	GuestURL    string // URL to create permanent account for guest users
	// APIKeyType says what kind of key APIKey is, saved as api_key_type. Empty
	// means a CLI key, from hookdeck login or hookdeck ci with a project API key.
	// APIKeyTypeOrganization means an organization API key that `hookdeck ci`
	// kept to send as it is: the API key itself can't say which it is.
	APIKeyType string

	Config *Config

	// stored is the project read from config while the root --project flag
	// overrides it for this invocation (see OverrideProject); nil otherwise.
	stored *storedProject
}

// storedProject is the project identity as config holds it.
type storedProject struct {
	id, mode, projectType string
}

// OverrideProject selects a project for this invocation only. Every request
// uses it, but saving the profile writes the project that was in config, so the
// override never outlives the command. That is the contract of the root
// --project flag: one command in another project, without a `project use`.
//
// projectType may be empty when it is unknown; commands that need it ask the
// API, as they do for a config with no type.
func (p *Profile) OverrideProject(projectID, projectType string) {
	if p.stored == nil {
		p.stored = &storedProject{id: p.ProjectId, mode: p.ProjectMode, projectType: p.ProjectType}
	}
	p.ProjectId = projectID
	p.ProjectType = NormalizeProjectType(projectType)
	if p.ProjectType == "" {
		p.ProjectType = projectType
	}
	p.ProjectMode = TypeToLegacyMode(p.ProjectType)
}

// ProjectOverridden reports whether --project replaced the stored project.
func (p *Profile) ProjectOverridden() bool {
	return p.stored != nil
}

// clearProjectOverride makes the in-memory project the one to save. Called when
// a command chooses a project on purpose (project use, a new login), which
// supersedes a --project given to the same invocation.
func (p *Profile) clearProjectOverride() {
	p.stored = nil
}

// persistedProject returns the project identity to write to config: the stored
// one while --project overrides it, the current one otherwise.
func (p *Profile) persistedProject() (id, mode, projectType string) {
	if p.stored != nil {
		stored := Profile{ProjectMode: p.stored.mode, ProjectType: p.stored.projectType}
		return p.stored.id, p.stored.mode, stored.persistedProjectType()
	}
	return p.ProjectId, p.ProjectMode, p.persistedProjectType()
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
	projectID, projectMode, projectType := p.persistedProject()
	p.Config.viper.Set(p.getConfigField("api_key"), p.APIKey)
	p.Config.viper.Set(p.getConfigField("project_id"), projectID)
	p.Config.viper.Set(p.getConfigField("project_mode"), projectMode)
	p.Config.viper.Set(p.getConfigField("project_type"), projectType)
	p.Config.viper.Set(p.getConfigField("guest_url"), p.GuestURL)
	var err error
	if p.Config.viper, err = setOrRemove(p.Config.viper, p.getConfigField("api_key_type"), p.APIKeyType); err != nil {
		return err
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
	if p.APIKey == "" {
		return validators.ErrAPIKeyNotConfigured
	}
	return nil
}
