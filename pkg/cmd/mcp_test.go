package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/mcpmoved"
)

// The v4.0.0 `mcp` commands are hidden stubs: they must still resolve (so old
// configs reach the message), stay out of help, and need no credentials.
func TestMovedMCPStubsAreHiddenAndRegistered(t *testing.T) {
	for group, msg := range map[string]string{
		"gateway": mcpmoved.GatewayMessage,
		"outpost": mcpmoved.OutpostMessage,
	} {
		t.Run(group, func(t *testing.T) {
			c, _, err := RootCmd().Find([]string{group, "mcp"})
			require.NoError(t, err)
			assert.Equal(t, "mcp", c.Name())
			assert.True(t, c.Hidden, "the stub must not appear in help or REFERENCE.md")
			assert.Equal(t, msg, c.Long)

			parent, _, err := RootCmd().Find([]string{group})
			require.NoError(t, err)
			assert.NotContains(t, parent.UsageString(), "  mcp ")
		})
	}
}

// Old configs pass these flags; rejecting them would stop the stub before it
// could say anything. The session itself is covered in pkg/mcpmoved.
func TestMovedMCPStubToleratesOldFlagsAndNeedsNoCredentials(t *testing.T) {
	old := Config
	t.Cleanup(func() { Config = old })
	Config = config.Config{} // no API key, no project

	for _, group := range []string{"gateway", "outpost"} {
		t.Run(group, func(t *testing.T) {
			c, _, err := RootCmd().Find([]string{group, "mcp"})
			require.NoError(t, err)
			require.NoError(t, c.ParseFlags([]string{"--allow-write", "--read-only", "--publish-api-key", "k"}))
			require.NoError(t, c.PersistentPreRunE(c, nil), "no credentials or project may be required")
		})
	}
}
