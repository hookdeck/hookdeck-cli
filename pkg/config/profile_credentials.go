package config

import "github.com/hookdeck/hookdeck-cli/pkg/hookdeck"

// resolveType prefers team_type and falls back to the pre-2026-09-01 team_mode.
// Without the fallback a response missing team_type blanks the profile, which
// fails every gateway command.
func resolveType(projectType, legacyMode string) string {
	if t := NormalizeProjectType(projectType); t != "" {
		return t
	}
	return ModeToType(legacyMode)
}

// storeProjectIdentity records what the API said, not only what this CLI could
// resolve. Deriving both fields from a resolved type blanked them for an
// unrecognized type, leaving "current project type is ." on every gateway
// command. Recognized values are normalized; unrecognized ones kept verbatim.
func storeProjectIdentity(p *Profile, rawType, rawMode string) {
	resolved := resolveType(rawType, rawMode)

	// Recognized values are held normalized, for the same reason as on load;
	// an unrecognized one is kept verbatim so it survives to disk.
	p.ProjectType = resolved
	if p.ProjectType == "" {
		p.ProjectType = rawType
	}

	p.ProjectMode = rawMode
	if p.ProjectMode == "" {
		p.ProjectMode = TypeToLegacyMode(resolved)
	}
}

// ApplyValidateAPIKeyResponse updates project fields from GET /cli-auth/validate.
// When clearGuestURL is true, GuestURL is cleared (e.g. hookdeck login re-verify).
// When false, GuestURL is left unchanged (e.g. gateway PreRun resolving type only).
//
// An organization API key has no project of its own, so a validate that named
// no project answers with the organization alone. That says nothing about
// the project selected in config, so it is kept rather than cleared.
func (p *Profile) ApplyValidateAPIKeyResponse(resp *hookdeck.ValidateAPIKeyResponse, clearGuestURL bool) {
	if resp == nil {
		return
	}
	switch {
	case resp.OrgLevel && resp.ProjectID == "":
	case p.stored != nil && resp.ProjectID != p.ProjectId:
		// --project is in force and the key answered with another project: its
		// own, as `login --cli-key` and `listen --cli-key` validate a new key.
		// That project is the one to save; the override still applies to this
		// command. Writing it to ProjectId instead would drop the override and
		// leave the old project in the snapshot SaveProfile writes.
		var identity Profile
		storeProjectIdentity(&identity, resp.ProjectType, resp.ProjectMode)
		p.stored = &storedProject{id: resp.ProjectID, mode: identity.ProjectMode, projectType: identity.ProjectType}
	default:
		p.ProjectId = resp.ProjectID
		storeProjectIdentity(p, resp.ProjectType, resp.ProjectMode)
	}
	if clearGuestURL {
		p.GuestURL = ""
	}
}

// ApplyPollAPIKeyResponse applies credentials from a completed CLI auth poll (browser or interactive login).
// guestURL is the guest upgrade URL when applicable; use "" for a normal account login.
func (p *Profile) ApplyPollAPIKeyResponse(resp *hookdeck.PollAPIKeyResponse, guestURL string) {
	if resp == nil {
		return
	}
	p.APIKey = resp.APIKey
	p.APIKeyType = ""
	p.ProjectId = resp.ProjectID
	storeProjectIdentity(p, resp.ProjectType, resp.ProjectMode)
	p.GuestURL = guestURL
	// New credentials choose their own project, which is the one to save.
	p.clearProjectOverride()
}

// SelectProject makes projectID the profile's project, to be saved with it. For
// callers outside this package that choose a project on purpose, such as
// `hookdeck ci --project`.
func (p *Profile) SelectProject(projectID, projectType string) {
	p.clearProjectOverride()
	p.ProjectId = projectID
	storeProjectIdentity(p, projectType, "")
}

// ApplyCIClient applies credentials from hookdeck ci with a project API key: the
// CLI key it was exchanged for, bound to the project the mint names.
func (p *Profile) ApplyCIClient(ci hookdeck.CIClient) {
	p.APIKey = ci.APIKey
	p.APIKeyType = ""
	p.ProjectId = ci.ProjectID
	storeProjectIdentity(p, ci.ProjectType, ci.ProjectMode)
	p.GuestURL = ""
	p.clearProjectOverride()
}

// ApplyOrgAPIKey applies credentials from hookdeck ci with an organization API
// key, which the CLI keeps and sends as it is. The key has no project of its
// own, so the profile is left with none selected: a project from an earlier
// login would belong to another key, and might not be in this key's
// organization at all. `hookdeck ci --project` selects one afterwards.
func (p *Profile) ApplyOrgAPIKey(apiKey string) {
	p.APIKey = apiKey
	p.APIKeyType = APIKeyTypeOrganization
	p.ProjectId = ""
	p.ProjectMode = ""
	p.ProjectType = ""
	p.GuestURL = ""
	p.clearProjectOverride()
}
