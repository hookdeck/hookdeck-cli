package mcp

import (
	"context"
	"io"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/mcpcore"
)

func deprecatedGatewaySession(t *testing.T) *mcpsdk.ClientSession {
	t.Helper()
	srv := NewServer(ServerOptions{
		Client: newTestClient("http://127.0.0.1:1", "test-key"),
		Config: &config.Config{},
		Stderr: io.Discard,
	})
	serverTransport, clientTransport := mcpsdk.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Run(ctx, serverTransport) }()
	c := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test-client", Version: "0.0.1"}, nil)
	session, err := c.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func gatewayItemTexts(t *testing.T, res *mcpsdk.CallToolResult) []string {
	t.Helper()
	var out []string
	for _, c := range res.Content {
		tc, ok := c.(*mcpsdk.TextContent)
		require.True(t, ok)
		out = append(out, tc.Text)
	}
	return out
}

func TestGatewayDeprecation_InstructionsCarryNotice(t *testing.T) {
	session := deprecatedGatewaySession(t)
	assert.Equal(t, mcpcore.GatewayDeprecationNotice, session.InitializeResult().Instructions)
}

func TestGatewayDeprecation_HelpToolsCarryNotice(t *testing.T) {
	session := deprecatedGatewaySession(t)

	overview := callTool(t, session, "gateway_help", map[string]any{})
	assert.Contains(t, textContent(t, overview), mcpcore.GatewayDeprecationNotice)

	topic := callTool(t, session, "gateway_help", map[string]any{"topic": "gateway_events_read"})
	require.False(t, topic.IsError)
	assert.Contains(t, textContent(t, topic), mcpcore.GatewayDeprecationNotice)
}

func TestGatewayDeprecation_FirstToolResultOnly(t *testing.T) {
	session := deprecatedGatewaySession(t)
	args := map[string]any{"action": "no_such_action"}

	first := gatewayItemTexts(t, callTool(t, session, "gateway_events_read", args))
	require.GreaterOrEqual(t, len(first), 2)
	assert.Equal(t, mcpcore.GatewayDeprecationNotice, first[len(first)-1])

	second := gatewayItemTexts(t, callTool(t, session, "gateway_events_read", args))
	assert.NotContains(t, second, mcpcore.GatewayDeprecationNotice)
	assert.Len(t, second, len(first)-1)
}
