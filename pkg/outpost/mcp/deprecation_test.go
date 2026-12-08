package mcp

import (
	"io"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/mcpcore"
)

func deprecatedSession(t *testing.T) *mcpsdk.ClientSession {
	t.Helper()
	return connect(t, ServerOptions{
		Client: newTestClient(t, "http://127.0.0.1:1"),
		Stderr: io.Discard,
	})
}

func itemTexts(t *testing.T, res *mcpsdk.CallToolResult) []string {
	t.Helper()
	var out []string
	for _, c := range res.Content {
		tc, ok := c.(*mcpsdk.TextContent)
		require.True(t, ok)
		out = append(out, tc.Text)
	}
	return out
}

func TestOutpostDeprecation_InstructionsCarryNotice(t *testing.T) {
	session := deprecatedSession(t)
	assert.Equal(t, mcpcore.OutpostDeprecationNotice, session.InitializeResult().Instructions)
}

func TestOutpostDeprecation_HelpToolsCarryNotice(t *testing.T) {
	session := deprecatedSession(t)

	overview := callTool(t, session, "outpost_help", map[string]any{})
	assert.Contains(t, resultText(t, overview), mcpcore.OutpostDeprecationNotice)
	assert.Contains(t, resultText(t, overview), "hookdeck outpost publish")

	topic := callTool(t, session, "outpost_help", map[string]any{"topic": "outpost_events_read"})
	require.False(t, topic.IsError)
	assert.Contains(t, resultText(t, topic), mcpcore.OutpostDeprecationNotice)
}

func TestOutpostDeprecation_FirstToolResultOnly(t *testing.T) {
	session := deprecatedSession(t)
	args := map[string]any{"action": "no_such_action"}

	first := itemTexts(t, callTool(t, session, "outpost_events_read", args))
	require.GreaterOrEqual(t, len(first), 2)
	assert.Equal(t, mcpcore.OutpostDeprecationNotice, first[len(first)-1])

	second := itemTexts(t, callTool(t, session, "outpost_events_read", args))
	assert.NotContains(t, second, mcpcore.OutpostDeprecationNotice)
	assert.Len(t, second, len(first)-1)
}
