package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	prefixed "github.com/x-cray/logrus-prefixed-formatter"

	"github.com/hookdeck/hookdeck-cli/pkg/ansi"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// ColorOn represnets the on-state for colors
const ColorOn = "on"

// ColorOff represents the off-state for colors
const ColorOff = "off"

// ColorAuto represents the auto-state for colors
const ColorAuto = "auto"

// Config handles all overall configuration for the CLI

// configFileMode is owner read/write only. The config holds the CLI key.
const configFileMode = os.FileMode(0600)

type Config struct {
	Profile    Profile
	Color      string
	LogLevel   string
	DeviceName string

	// Helpers
	APIBaseURL        string
	OutpostAPIBaseURL string
	DashboardBaseURL  string
	ConsoleBaseURL    string
	InspectBaseURL    string
	WSBaseURL         string
	Insecure          bool

	// Config
	ConfigFileFlag string // flag -- should NOT use this directly
	configFile     string // resolved path of config file
	viper          *viper.Viper

	// HasStoredAPIKey reports whether the config file already held a key when
	// InitConfig ran, before any --cli-key/--api-key flag was folded in.
	// Commands use it to tell "this machine already has a login" apart from
	// "the key came from this invocation's flag", which the coalesced
	// Profile.APIKey can no longer distinguish.
	HasStoredAPIKey bool

	// An explicit key replaces a temporary guest session for this command,
	// but must honour an authenticated profile's selected project.
	HasStoredGuestLogin bool

	// Telemetry
	TelemetryDisabled bool

	// localOnly suppresses writes to the resolved (usually global) config file.
	// Set by commands run with --local, which persist credentials to
	// ./.hookdeck/config.toml via UseProjectLocal instead. Without it, the login
	// flows save the profile globally before --local is ever inspected, silently
	// repointing the active project for every other invocation on the machine.
	localOnly bool

	// Internal
	fs ConfigFS
}

// SetLocalOnly directs profile writes to the local config file only. Call it
// before any login flow that persists credentials; UseProjectLocal is
// unaffected and remains the way the local file is written.
func (c *Config) SetLocalOnly(localOnly bool) {
	c.localOnly = localOnly
}

// InitConfig reads in profiles file and ENV variables if set.
func (c *Config) InitConfig() {
	if c.fs == nil {
		c.fs = newConfigFS()
	}

	c.Profile.Config = c

	// Set log level.
	//
	// An empty value means unset, not invalid: constructConfig coalesces it to
	// "info", but that runs after this switch, and the CLI's --log-level default
	// only covers a Config built through the root command. Anything else — a
	// programmatically constructed Config, or a test — arrived here with "" and
	// was killed by the log.Fatalf below, taking the process with it. A genuinely
	// wrong value is still worth shouting about; an unset one is not.
	if c.LogLevel == "" {
		c.LogLevel = "info"
	}
	switch c.LogLevel {
	case "debug":
		log.SetLevel(log.DebugLevel)
	case "info":
		log.SetLevel(log.InfoLevel)
	case "warn":
		log.SetLevel(log.WarnLevel)
	case "error":
		log.SetLevel(log.ErrorLevel)
	default:
		log.Fatalf("Unrecognized log level value: %s. Expected one of debug, info, warn, error.", c.LogLevel)
	}

	logFormatter := &prefixed.TextFormatter{
		FullTimestamp:   true,
		TimestampFormat: time.RFC1123,
	}

	c.viper = viper.New()

	configPath, isGlobalConfig := c.getConfigPath(c.ConfigFileFlag)
	c.configFile = configPath
	c.viper.SetConfigType("toml")
	c.viper.SetConfigFile(c.configFile)

	// The config holds the CLI key, which can be account-wide, so every config
	// file this CLI creates or writes is owner-only -- not just the global one.
	// This used to be applied only when isGlobalConfig, so a --hookdeck-config
	// path was created 0644 and a later login wrote the key into a file other
	// local users could read (#445).
	c.viper.SetConfigPermissions(configFileMode)

	if isGlobalConfig {
		// Try to change permissions manually, because we used to create files
		// with default permissions (0644)
		err := os.Chmod(c.configFile, configFileMode)
		if err != nil && !os.IsNotExist(err) {
			log.Fatalf("%s", err)
		}
	}

	// Check if config file exists, create if not
	var exists bool
	var checkErr error
	exists, checkErr = c.fs.fileExists(c.configFile)
	if checkErr != nil {
		log.Fatalf("Error checking existence of config file %s: %v", c.configFile, checkErr)
	}

	if !exists {
		log.WithFields(log.Fields{"prefix": "config.Config.InitConfig", "path": c.configFile}).Debug("Configuration file not found. Creating a new one.")
		createErr := c.fs.makePath(c.configFile)
		if createErr != nil {
			log.Fatalf("Error creating directory for config file %s: %v", c.configFile, createErr)
		}

		// Created owner-only from the start, whatever the path: os.Create would
		// take its mode from the umask (0644 under the usual 022).
		file, createErr := os.OpenFile(c.configFile, os.O_RDWR|os.O_CREATE, configFileMode)
		if createErr != nil {
			log.Fatalf("Error creating new config file %s: %v", c.configFile, createErr)
		}
		file.Close() // Immediately close the newly created file

		// OpenFile's mode is still filtered by the umask, so set it explicitly.
		if permErr := os.Chmod(c.configFile, configFileMode); permErr != nil {
			log.Fatalf("Error setting permissions for new config file %s: %v", c.configFile, permErr)
		}
	}

	// Read config file
	log.WithFields(log.Fields{
		"prefix": "config.Config.InitConfig",
		"path":   c.viper.ConfigFileUsed(),
	}).Debug("Reading config file")
	if readErr := c.viper.ReadInConfig(); readErr != nil {
		log.Fatalf("Error reading config file %s: %v", c.viper.ConfigFileUsed(), readErr)
	} else {
		log.WithFields(log.Fields{"prefix": "config.Config.InitConfig", "path": c.viper.ConfigFileUsed()}).Debug("Successfully read config file")
	}

	// Construct the config struct
	c.constructConfig()

	if c.DeviceName == "" {
		deviceName, err := os.Hostname()
		if err != nil {
			deviceName = "unknown"
		}
		c.DeviceName = deviceName
	}

	switch c.Color {
	case ColorOn:
		ansi.ForceColors = true
		logFormatter.ForceColors = true
	case ColorOff:
		ansi.DisableColors = true
		logFormatter.DisableColors = true
	case ColorAuto:
		// Nothing to do
	default:
		log.Fatalf("Unrecognized color value: %s. Expected one of on, off, auto.", c.Color)
	}

	log.SetFormatter(logFormatter)
}

// UseProject selects the active project and persists it to the config file this
// Config was loaded from — the file getConfigPath resolved, so the write lands
// wherever the reads came from. That is the only correct target for every
// command except one explicitly given --local: callers must not re-derive a
// path of their own (see #424).
//
// projectType is the API project type; display labels and legacy mode values
// are still accepted for compatibility.
func (c *Config) UseProject(projectId string, projectType string) error {
	c.setProjectIdentity(projectId, projectType)
	return c.Profile.SaveProfile()
}

// UseProjectLocal selects the active project and writes it to
// ./.hookdeck/config.toml in the current working directory, creating the file
// and its directory if needed. Returns true if a new file was created, false if
// an existing file was updated.
//
// This ignores the resolved config path on purpose, so it is only correct for
// commands run with --local — which is why --local and --hookdeck-config are
// rejected together. Anything else must go through UseProject.
func (c *Config) UseProjectLocal(projectId string, projectType string) (bool, error) {
	// Get current working directory
	workingDir, err := os.Getwd()
	if err != nil {
		return false, fmt.Errorf("failed to get current directory: %w", err)
	}

	// Create .hookdeck directory
	hookdeckDir := filepath.Join(workingDir, ".hookdeck")
	if err := os.MkdirAll(hookdeckDir, 0755); err != nil {
		return false, fmt.Errorf("failed to create .hookdeck directory: %w", err)
	}

	// Define local config path
	localConfigPath := filepath.Join(hookdeckDir, "config.toml")

	// Check if local config file exists
	fileExists, err := c.fs.fileExists(localConfigPath)
	if err != nil {
		return false, fmt.Errorf("failed to check if local config exists: %w", err)
	}

	// Update in-memory state
	c.setProjectIdentity(projectId, projectType)

	// Write to local config file using shared helper
	if err := c.writeProjectConfig(localConfigPath, !fileExists); err != nil {
		return false, err
	}

	return !fileExists, nil
}

func (c *Config) setProjectIdentity(projectID, typeOrLegacyMode string) {
	if c.Profile.HasProductLogins() && c.Profile.SelectProduct(projectID) {
		c.RefreshCachedAPIClient()
		return
	}
	c.Profile.ProjectId = projectID
	projectType := NormalizeProjectType(typeOrLegacyMode)
	c.Profile.ProjectType = projectType
	if projectType != "" {
		c.Profile.ProjectMode = TypeToLegacyMode(projectType)
		return
	}
	// Unknown value: keep it as the legacy mode rather than discarding it, so a
	// future CLI that understands it can still read the config.
	c.Profile.ProjectMode = typeOrLegacyMode
}

// writeProjectConfig writes the current profile's project configuration to the specified config file
func (c *Config) writeProjectConfig(configPath string, isNewFile bool) error {
	// Create a new viper instance for the config
	v := viper.New()
	v.SetConfigType("toml")

	// If file exists, read it first to preserve any other settings, and tighten
	// permissions before writing secrets so an existing 0644 file is never exposed.
	if !isNewFile {
		v.SetConfigFile(configPath)
		_ = v.ReadInConfig() // Ignore error - we'll overwrite anyway
		if chmodErr := os.Chmod(configPath, os.FileMode(0600)); chmodErr != nil && !os.IsNotExist(chmodErr) {
			return fmt.Errorf("failed to set permissions for %s: %w", configPath, chmodErr)
		}
	}

	// Set all profile fields (and clear stale credential fields on the active profile).
	var err error
	v, err = c.setProfileFieldsInViper(v)
	if err != nil {
		return fmt.Errorf("failed to update profile fields for %s: %w", configPath, err)
	}
	v.SetConfigType("toml")

	// Write config file using WriteConfigAs which explicitly takes a path
	// This avoids the viper internal "configPath" issue
	v.SetConfigPermissions(os.FileMode(0600))
	writeErr := v.WriteConfigAs(configPath)
	if writeErr != nil {
		return fmt.Errorf("failed to write config to %s: %w", configPath, writeErr)
	}

	if chmodErr := os.Chmod(configPath, os.FileMode(0600)); chmodErr != nil {
		return fmt.Errorf("failed to set permissions for %s: %w", configPath, chmodErr)
	}

	return nil
}

// setProfileFieldsInViper sets the current profile's fields in the given viper instance
// and clears stale optional credential fields (such as guest_url or agent_*) so replacing
// an agent or guest login in a local config never leaves old tokens behind.
func (c *Config) setProfileFieldsInViper(v *viper.Viper) (*viper.Viper, error) {
	if c.Profile.APIKey != "" {
		v.Set(c.Profile.getConfigField("api_key"), c.Profile.APIKey)
	}
	v.Set("profile", c.Profile.Name)
	v.Set(c.Profile.getConfigField("project_id"), c.Profile.ProjectId)
	v.Set(c.Profile.getConfigField("project_mode"), c.Profile.ProjectMode)
	v.Set(c.Profile.getConfigField("project_type"), c.Profile.persistedProjectType())

	type optionalField struct {
		key   string
		value string
	}
	optionalFields := []optionalField{
		{"guest_url", c.Profile.GuestURL},
		{"agent_registration_id", c.Profile.AgentRegistrationID},
		{"agent_claim_token", c.Profile.AgentClaimToken},
		{"agent_identity_assertion", c.Profile.AgentIdentityAssertion},
	}
	for key, value := range c.Profile.productFields() {
		optionalFields = append(optionalFields, optionalField{key, *value})
	}
	for _, field := range optionalFields {
		fullKey := c.Profile.getConfigField(field.key)
		if field.value != "" {
			v.Set(fullKey, field.value)
		} else if v.IsSet(fullKey) {
			var err error
			v, err = removeKey(v, fullKey)
			if err != nil {
				return nil, err
			}
		}
	}
	return v, nil
}

// IsLocalOnly reports whether --local mode is active for this Config.
func (c *Config) IsLocalOnly() bool {
	return c != nil && c.localOnly
}

// TargetConfigPath returns the config file path that saves for this Config will write to:
// ./.hookdeck/config.toml when --local is active, otherwise the loaded viper config file.
func (c *Config) TargetConfigPath() (string, error) {
	if c.localOnly {
		workingDir, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("failed to get current directory: %w", err)
		}
		return filepath.Join(workingDir, ".hookdeck", "config.toml"), nil
	}
	if c.viper != nil {
		return c.viper.ConfigFileUsed(), nil
	}
	return c.configFile, nil
}

// SaveProfileToLocal persists the current profile (including pending agent claim state)
// to ./.hookdeck/config.toml without modifying in-memory project fields.
func (c *Config) SaveProfileToLocal() (bool, error) {
	localConfigPath, err := c.TargetConfigPath()
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(localConfigPath), 0755); err != nil {
		return false, fmt.Errorf("failed to create .hookdeck directory: %w", err)
	}
	fileExists, err := c.fs.fileExists(localConfigPath)
	if err != nil {
		return false, fmt.Errorf("failed to check if local config exists: %w", err)
	}
	if err := c.writeProjectConfig(localConfigPath, !fileExists); err != nil {
		return false, err
	}
	return !fileExists, nil
}

// ReloadViperFromDisk re-reads the config file from disk into c.viper so a long-running
// command (such as polling a claim) does not overwrite concurrent edits to other profiles
// when it commits its update.
func (c *Config) ReloadViperFromDisk() error {
	if c == nil || c.viper == nil || c.localOnly {
		return nil
	}
	configPath := c.viper.ConfigFileUsed()
	if configPath == "" {
		return nil
	}
	fresh := viper.New()
	fresh.SetConfigFile(configPath)
	fresh.SetConfigType("toml")
	if err := fresh.ReadInConfig(); err != nil && !os.IsNotExist(err) {
		return err
	}
	fresh.SetConfigPermissions(configFileMode)
	c.viper = fresh
	return nil
}

// ReadProfileFromTargetDisk loads the current values of the active profile from the
// target config file on disk without mutating c.Profile. Returns exists=false if the
// target file does not exist yet.
func (c *Config) ReadProfileFromTargetDisk() (Profile, bool, error) {
	targetPath, err := c.TargetConfigPath()
	if err != nil || targetPath == "" {
		return Profile{}, false, err
	}
	return c.ReadProfileFromPath(targetPath)
}

// ReadProfileFromPath loads the current values of the active profile from the
// given config file path on disk without mutating c.Profile.
func (c *Config) ReadProfileFromPath(path string) (Profile, bool, error) {
	if path == "" {
		return Profile{}, false, nil
	}
	exists, err := c.fs.fileExists(path)
	if err != nil || !exists {
		return Profile{}, false, err
	}
	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("toml")
	if err := v.ReadInConfig(); err != nil {
		return Profile{}, false, err
	}
	p := Profile{Name: c.Profile.Name}
	p.APIKey = stringCoalesce(v.GetString(p.getConfigField("api_key")), v.GetString("api_key"), "")
	p.AgentRegistrationID = stringCoalesce(v.GetString(p.getConfigField("agent_registration_id")), v.GetString("agent_registration_id"), "")
	p.AgentClaimToken = stringCoalesce(v.GetString(p.getConfigField("agent_claim_token")), v.GetString("agent_claim_token"), "")
	p.AgentIdentityAssertion = stringCoalesce(v.GetString(p.getConfigField("agent_identity_assertion")), v.GetString("agent_identity_assertion"), "")
	p.loadProductLogins(v)
	return p, true, nil
}

// GetConfigFile returns the path of the currently loaded config file
func (c *Config) GetConfigFile() string {
	return c.configFile
}

// FileExists checks if a file exists at the given path
func (c *Config) FileExists(path string) (bool, error) {
	return c.fs.fileExists(path)
}

func (c *Config) ListProfiles() []string {
	var profiles []string

	for field, value := range c.viper.AllSettings() {
		if isProfile(value) {
			profiles = append(profiles, field)
		}
	}

	return profiles
}

// RemoveAllProfiles removes all the profiles from the config file.
// TODO: consider adding log to clarify which config file is being used
func (c *Config) RemoveAllProfiles() error {
	runtimeViper := c.viper
	var err error

	for field, value := range runtimeViper.AllSettings() {
		if isProfile(value) {
			runtimeViper, err = removeKey(runtimeViper, field)
			if err != nil {
				return err
			}
		}
	}

	runtimeViper, err = removeKey(runtimeViper, "profile")
	if err != nil {
		return err
	}

	runtimeViper.SetConfigType("toml")
	runtimeViper.SetConfigFile(c.viper.ConfigFileUsed())
	c.viper = runtimeViper
	if err := c.writeConfig(); err != nil {
		return err
	}
	// Match single-profile logout: clear credential fields in memory so a long-lived
	// process does not keep using stale keys after the file was wiped.
	zeroProfileCredentialFields(&c.Profile)
	return nil
}

func (c *Config) writeConfig() error {
	if c.localOnly {
		log.WithFields(log.Fields{
			"prefix": "config.Config.writeConfig",
			"path":   c.viper.ConfigFileUsed(),
		}).Debug("Skipping config write: --local is set")

		return nil
	}

	configPath := c.viper.ConfigFileUsed()
	if err := c.fs.makePath(configPath); err != nil {
		return err
	}

	// Tighten permissions BEFORE writing secrets so an existing 0644 file
	// cannot expose credentials during the write or if a post-write chmod fails.
	if err := os.Chmod(configPath, configFileMode); err != nil && !os.IsNotExist(err) {
		return err
	}

	log.WithFields(log.Fields{
		"prefix": "config.Config.writeConfig",
		"path":   configPath,
	}).Debug("Writing config")

	if err := c.viper.WriteConfig(); err != nil {
		return err
	}

	// Ensure newly created files are owner-only regardless of umask (#445).
	return os.Chmod(configPath, configFileMode)
}

// Construct the config struct from flags > local config > global config
func (c *Config) constructConfig() {
	c.Color = stringCoalesce(c.Color, c.viper.GetString(("color")), "auto")
	c.LogLevel = stringCoalesce(c.LogLevel, c.viper.GetString(("log")), "info")
	c.APIBaseURL = stringCoalesce(c.APIBaseURL, c.viper.GetString(("api_base")), hookdeck.DefaultAPIBaseURL)
	c.OutpostAPIBaseURL = stringCoalesce(c.OutpostAPIBaseURL, c.viper.GetString(("outpost_api_base")), hookdeck.DefaultOutpostAPIBaseURL)
	c.DashboardBaseURL = stringCoalesce(c.DashboardBaseURL, c.viper.GetString(("dashboard_base")), hookdeck.DefaultDashboardBaseURL)
	c.ConsoleBaseURL = stringCoalesce(c.ConsoleBaseURL, c.viper.GetString(("console_base")), hookdeck.DefaultConsoleBaseURL)
	c.InspectBaseURL = stringCoalesce(c.InspectBaseURL, c.viper.GetString(("inspect_base")), hookdeck.DefaultInspectBaseURL)
	c.WSBaseURL = stringCoalesce(c.WSBaseURL, c.viper.GetString(("ws_base")), hookdeck.DefaultWebsocektURL)
	c.Profile.Name = stringCoalesce(c.Profile.Name, c.viper.GetString(("profile")), hookdeck.DefaultProfileName)
	// Needs to support both profile-based config
	// and top-level config for backward compat. For example:
	// ````
	// [default]
	//   api_key = "key"
	// ````
	// vs
	// ````
	// api_key = "key"
	// ```
	// Also support a few deprecated terminology
	// "workspace" > "team"
	// TODO: use "project" instead of "workspace"
	// TODO: use "cli_key" instead of "api_key"
	// Record whether a key was already on disk before the flag value wins the
	// coalesce below, so commands can distinguish an existing login from a
	// key supplied for this run only.
	c.HasStoredAPIKey = stringCoalesce(c.viper.GetString(c.Profile.getConfigField("api_key")), c.viper.GetString("api_key"), "") != ""

	explicitKey := c.Profile.APIKey != ""
	c.Profile.APIKey = stringCoalesce(c.Profile.APIKey, c.viper.GetString(c.Profile.getConfigField("api_key")), c.viper.GetString("api_key"), "")

	c.Profile.ProjectId = stringCoalesce(c.Profile.ProjectId, c.viper.GetString(c.Profile.getConfigField("project_id")), c.viper.GetString("project_id"), c.viper.GetString(c.Profile.getConfigField("workspace_id")), c.viper.GetString(c.Profile.getConfigField("team_id")), c.viper.GetString("workspace_id"), "")

	c.Profile.ProjectMode = stringCoalesce(c.Profile.ProjectMode, c.viper.GetString(c.Profile.getConfigField("project_mode")), c.viper.GetString("project_mode"), c.viper.GetString(c.Profile.getConfigField("workspace_mode")), c.viper.GetString(c.Profile.getConfigField("team_mode")), c.viper.GetString("workspace_mode"), "")

	// ProjectType: prefer project_type, then derive from the legacy mode.
	// Configs written before this release stored a display label here, and reads
	// go through NormalizeProjectType, so the stored value does not need to be
	// normalized on the way in - and must not be, or an unrecognized type is
	// discarded at load and written back empty.
	c.Profile.ProjectType = stringCoalesce(c.Profile.ProjectType, c.viper.GetString(c.Profile.getConfigField("project_type")), c.viper.GetString("project_type"), "")
	// Recognized values are held as the API type, because consumers compare
	// against it directly (pkg/listen tests ProjectType == ProjectTypeConsole).
	// An unrecognized one is left alone so it survives back to disk.
	if resolved := c.Profile.ResolveProjectType(); resolved != "" {
		c.Profile.ProjectType = resolved
	}

	c.Profile.GuestURL = stringCoalesce(c.Profile.GuestURL, c.viper.GetString(c.Profile.getConfigField("guest_url")), c.viper.GetString("guest_url"), "")
	c.Profile.AgentRegistrationID = stringCoalesce(c.Profile.AgentRegistrationID, c.viper.GetString(c.Profile.getConfigField("agent_registration_id")), c.viper.GetString("agent_registration_id"), "")
	c.Profile.AgentClaimToken = stringCoalesce(c.Profile.AgentClaimToken, c.viper.GetString(c.Profile.getConfigField("agent_claim_token")), c.viper.GetString("agent_claim_token"), "")
	c.Profile.AgentIdentityAssertion = stringCoalesce(c.Profile.AgentIdentityAssertion, c.viper.GetString(c.Profile.getConfigField("agent_identity_assertion")), c.viper.GetString("agent_identity_assertion"), "")

	c.Profile.loadProductLogins(c.viper)
	c.HasStoredGuestLogin = c.Profile.GuestURL != "" || (c.Profile.HasProductLogins() && c.Profile.AgentClaimToken != "")
	// An explicit key or a replacement login written by an older CLI must never
	// inherit a previous profile's other projects or claim token.
	matchesProduct := c.Profile.APIKey != "" && (c.Profile.APIKey == c.Profile.Products.Inspect.Key || c.Profile.APIKey == c.Profile.Products.Gateway.Key)
	if c.Profile.HasProductLogins() && (explicitKey || !matchesProduct) {
		c.Profile.Products = ProductLogins{}
		c.Profile.AgentClaimToken = ""
		c.Profile.AgentRegistrationID = ""
	}
	// Telemetry opt-out: check config file for telemetry_disabled = true
	if c.viper.IsSet("telemetry_disabled") {
		c.TelemetryDisabled = c.viper.GetBool("telemetry_disabled")
	}
}

// SetTelemetryDisabled persists the telemetry_disabled flag to the config file.
func (c *Config) SetTelemetryDisabled(disabled bool) error {
	c.TelemetryDisabled = disabled
	c.viper.Set("telemetry_disabled", disabled)
	return c.writeConfig()
}

// ClearActiveProfileCredentials removes stored credentials for the active profile without
// printing.
//
// Two paths:
//   - Persisted config (viper set): removes the active profile section from the config file
//     (same as RemoveProfile) and clears api_key / project_* / guest_url on the in-memory
//     Profile. This is what the real CLI and MCP server use after InitConfig.
//   - No viper (e.g. some tests): only clears those Profile fields in memory; nothing is
//     written to disk.
//
// The shared *hookdeck.Client is also cleared separately in the MCP handler so API calls
// stop using the old key immediately.
//
// Use ClearActiveProfileCredentialsInMemory instead when starting a sign-in that may not
// finish — see the note there.
func (c *Config) ClearActiveProfileCredentials() error {
	if c == nil || (c.Profile.APIKey == "" && c.Profile.AgentClaimToken == "" && c.Profile.AgentRegistrationID == "") {
		return nil
	}
	if c.viper == nil {
		zeroProfileCredentialFields(&c.Profile)
		return nil
	}
	if err := c.Profile.RemoveProfile(); err != nil {
		return err
	}
	zeroProfileCredentialFields(&c.Profile)
	return nil
}

// ClearActiveProfileCredentialsInMemory clears the active profile's credentials for this
// process only, leaving whatever is stored on disk alone.
//
// This is for starting a sign-in that might not finish. Removing the stored credentials
// first gains nothing: a completed sign-in calls ApplyPollAPIKeyResponse, which sets every
// field this would have cleared, so the stored profile is overwritten either way. It only
// costs something when the sign-in does not complete — an abandoned browser flow, a closed
// laptop, a failed poll — and then the user is signed out of every terminal and every
// future session, having gained nothing for it.
//
// Clearing in memory is still required, so the current process stops using the old
// credentials and the caller's sign-in flow proceeds as unauthenticated.
func (c *Config) ClearActiveProfileCredentialsInMemory() {
	if c == nil {
		return
	}
	zeroProfileCredentialFields(&c.Profile)
}

func zeroProfileCredentialFields(p *Profile) {
	p.APIKey = ""
	p.ProjectId = ""
	p.ProjectMode = ""
	p.ProjectType = ""
	p.GuestURL = ""
	p.AgentRegistrationID = ""
	p.AgentClaimToken = ""
	p.AgentIdentityAssertion = ""
	p.Products = ProductLogins{}
}

// SaveActiveProfileAfterLogin persists cfg.Profile credential fields and the active profile
// name when viper is configured. It is a no-op when c is nil or viper is nil (e.g. MCP unit
// tests with a minimal Config). The shared hookdeck client is updated separately by the caller.
func (c *Config) SaveActiveProfileAfterLogin() {
	if c == nil || c.viper == nil {
		return
	}
	c.Profile.Config = c
	if err := c.Profile.SaveProfile(); err != nil {
		log.WithError(err).Error("Login succeeded but failed to save profile")
	}
	if err := c.Profile.UseProfile(); err != nil {
		log.WithError(err).Error("Login succeeded but failed to activate profile")
	}
}

// getConfigPath returns the path for the config file. It is the single
// authority on where configuration lives: the file it returns is the file every
// command reads AND writes, so an explicit path is honoured end to end rather
// than only on the way in (#424). The one exception is --local, which pins the
// write to ./.hookdeck/config.toml via UseProjectLocal.
//
// Precedence — explicit beats implicit:
// - path (if path is provided, e.g. from --hookdeck-config flag)
// - HOOKDECK_CONFIG_FILE env var (for acceptance tests / parallel runs; avoids flag collision with subcommand JSON --config)
// - `${PWD}/.hookdeck/config.toml`, if it exists
// - `${HOME}/.config/hookdeck/config.toml`
//
// Returns the path string and a boolean indicating whether it's the global default path.
func (c *Config) getConfigPath(path string) (string, bool) {
	workspaceFolder, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}

	if path != "" {
		if filepath.IsAbs(path) {
			return path, false
		}
		return filepath.Join(workspaceFolder, path), false
	}
	if envPath := os.Getenv("HOOKDECK_CONFIG_FILE"); envPath != "" {
		return envPath, false
	}

	localConfigPath := filepath.Join(workspaceFolder, ".hookdeck/config.toml")
	localConfigExists, err := c.fs.fileExists(localConfigPath)
	if err != nil {
		log.Fatal(err)
	}
	if localConfigExists {
		return localConfigPath, false
	}

	globalConfigFolder := getSystemConfigFolder(os.Getenv("XDG_CONFIG_HOME"))
	return filepath.Join(globalConfigFolder, "config.toml"), true
}
