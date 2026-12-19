package login

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `hookdeck login` with a saved organization API key and no terminal: the key is
// valid, so the answer must not call it "scoped to a single project", and it
// stays saved. The key is checked with GET /cli-auth/api-key, since
// GET /cli-auth/validate refuses anything but a CLI key.
func TestLogin_savedOrgLevelKeyNoTerminal(t *testing.T) {
	oldStdinIsTerminal := stdinIsTerminal
	stdinIsTerminal = func() bool { return false }
	t.Cleanup(func() { stdinIsTerminal = oldStdinIsTerminal })

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.True(t, strings.HasSuffix(r.URL.Path, "/cli-auth/api-key"), r.URL.Path)
		_, _ = w.Write([]byte(`{"org_level":true,"organization_name":"Acme","team_id":null}`))
	}))
	defer ts.Close()
	cfg, path := ciTestConfigWith(t, ts.URL, `profile = "default"

[default]
api_key = "`+orgAPIKey+`"
api_key_type = "organization"
`)
	before := readTOML(t, path)

	err := Login(cfg, strings.NewReader(""))
	require.ErrorIs(t, err, ErrOrgLevelKeyNoTerminal)
	assert.Equal(t, orgAPIKey, cfg.Profile.APIKey)
	assert.True(t, cfg.Profile.IsOrgAPIKey())
	assert.Equal(t, before, readTOML(t, path))
}
