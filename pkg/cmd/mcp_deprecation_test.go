package cmd

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
)

// Both MCP commands stay visible in v3.3.0 (deprecated, not hidden), say so in
// Short, and open Long with the replacement.
func TestMCPCommandsHelpIsMarkedDeprecated(t *testing.T) {
	cases := map[string]*cobra.Command{
		"gateway mcp": newMCPCmd().cmd,
		"outpost mcp": newOutpostMCPCmd().cmd,
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			assert.True(t, strings.HasSuffix(c.Short, "(deprecated)"), c.Short)
			firstTwo := strings.Join(strings.SplitN(c.Long, "\n", 3)[:2], "\n")
			assert.Contains(t, firstTwo, "https://mcp.hookdeck.com")
			assert.Contains(t, firstTwo, "https://hookdeck.com/docs/mcp#migrate-from-the-cli-mcp")
			// Cobra's Deprecated field would hide the command from help.
			assert.Empty(t, c.Deprecated)
			assert.False(t, c.Hidden)
			assert.NotContains(t, c.Long, "v4.0.0 on", "no removal date may be given")
		})
	}
	assert.Contains(t, newOutpostMCPCmd().cmd.Long, "hookdeck outpost publish")
}
