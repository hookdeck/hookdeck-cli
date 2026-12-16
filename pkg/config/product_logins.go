package config

import (
	"errors"
	"time"

	"github.com/spf13/viper"
)

// ProductLogin is restricted to a single project. Keep APIKey on the profile as
// well for older CLI versions, which only know how to read the selected key.
type ProductLogin struct {
	ProjectID string
	Key       string
}

// ProductLogins belongs to one CLI registration, before and after approval.
// A Gateway claim replaces only Gateway. An existing Inspect login stays independent.
type ProductLogins struct {
	Origin           string
	Inspect          ProductLogin
	Gateway          ProductLogin
	GatewayExpiresAt string
}

// HasProductLogins distinguishes a unified profile from an ordinary login,
// an older guest, or an auth.md registration with only an identity assertion.
func (p *Profile) HasProductLogins() bool {
	return p.Products.Origin != "" && p.AgentRegistrationID != ""
}

// A guest sandbox can be accessible only through its saved key. A pending
// claim also needs the original proof until the new login has been collected.
func (p *Profile) HasAccessToPreserve() bool {
	return p.Products.Inspect.Key != "" || p.AgentClaimToken != ""
}

var ErrLoginWouldReplaceAccess = errors.New("this profile holds an Inspect login or a pending claim. Use an unused profile name, for example 'hookdeck login --profile recovery', to keep that access")

// CheckLoginReplacement reads the actual write target. An explicit key can
// hide stored credentials in memory, and --local can select a different file.
func (c *Config) CheckLoginReplacement() error {
	if !c.IsLocalOnly() && c.Profile.HasAccessToPreserve() {
		return ErrLoginWouldReplaceAccess
	}
	stored, _, err := c.ReadProfileFromTargetDisk()
	if err != nil {
		return err
	}
	if stored.HasAccessToPreserve() {
		return ErrLoginWouldReplaceAccess
	}
	return nil
}

// CheckProductOrigin prevents forwarding stored profile secrets to a different API.
func (p *Profile) CheckProductOrigin() error {
	if p.HasProductLogins() && (p.Config == nil || p.Products.Origin != p.Config.APIBaseURL) {
		return errors.New("this profile belongs to another API. Use its original --api-base or select another profile")
	}
	return nil
}

// Never clear the original proof automatically. A different copy of this
// profile might have added Inspect since it was last saved.
var ErrGatewayExpired = errors.New("the unclaimed Gateway project expired. Run 'hookdeck logout' to clear this profile before starting again, or use a different profile")

// GatewayExpired only applies to unclaimed Gateway access. Inspect has no deadline.
func (p *Profile) GatewayExpired() bool {
	if p.Products.GatewayExpiresAt == "" {
		return false
	}
	expiry, err := time.Parse(time.RFC3339, p.Products.GatewayExpiresAt)
	return err != nil || !time.Now().Before(expiry)
}

// SelectProduct changes the project and key together. It never changes the
// stored selection unless the caller explicitly saves the profile.
func (p *Profile) SelectProduct(projectID string) bool {
	if projectID == "" {
		return false
	}
	switch projectID {
	case p.Products.Inspect.ProjectID:
		p.APIKey = p.Products.Inspect.Key
		p.ProjectType = ProjectTypeConsole
	case p.Products.Gateway.ProjectID:
		p.APIKey = p.Products.Gateway.Key
		p.ProjectType = ProjectTypeEventGateway
	default:
		return false
	}
	p.ProjectId = projectID
	p.ProjectMode = TypeToLegacyMode(p.ProjectType)
	return true
}

func (p *Profile) productFields() map[string]*string {
	return map[string]*string{
		"product_api_base":   &p.Products.Origin,
		"inspect_project_id": &p.Products.Inspect.ProjectID,
		"inspect_cli_key":    &p.Products.Inspect.Key,
		"gateway_project_id": &p.Products.Gateway.ProjectID,
		"gateway_cli_key":    &p.Products.Gateway.Key,
		"gateway_expires_at": &p.Products.GatewayExpiresAt,
	}
}

func (p *Profile) loadProductLogins(v *viper.Viper) {
	for key, field := range p.productFields() {
		*field = v.GetString(p.getConfigField(key))
	}
}
