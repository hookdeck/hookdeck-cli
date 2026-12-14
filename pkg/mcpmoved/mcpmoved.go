// Package mcpmoved is the stand-in for the MCP servers that Hookdeck CLI v4.0.0
// removed ('hookdeck gateway mcp' and 'hookdeck outpost mcp').
//
// The commands stay, hidden, for configs and agents that still start them. The
// server answers the MCP handshake, carries the "moved" message in its
// instructions, and offers one tool whose result is the same message. It has no
// other tools and does no authentication or API calls.
package mcpmoved

import (
	"context"
	"fmt"
	"io"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hookdeck/hookdeck-cli/pkg/version"
)

// The hosted Hookdeck MCP replaces the local servers that this CLI used to
// ship. These are the only places its URLs are written down.
const (
	// HostedMCPURL is the hosted Hookdeck MCP server.
	HostedMCPURL = "https://mcp.hookdeck.com"

	// MigrationURL is the guide for moving from the CLI's MCP servers to the
	// hosted one.
	MigrationURL = "https://hookdeck.com/docs/mcp#migrate-from-the-cli-mcp"

	// RemovalVersion is the CLI release that removed the local MCP servers.
	RemovalVersion = "v4.0.0"

	// ToolName is the single tool the stub offers. Its description and result
	// are the moved message.
	ToolName = "hookdeck_cli_mcp_moved"
)

// GatewayMessage is the message for 'hookdeck gateway mcp'.
var GatewayMessage = fmt.Sprintf(`hookdeck gateway mcp was removed in Hookdeck CLI %s.
Use the hosted Hookdeck MCP instead: %s
Same tools, nothing to install. Migration: %s`, RemovalVersion, HostedMCPURL, MigrationURL)

// OutpostMessage is the message for 'hookdeck outpost mcp'. Publishing is the
// one thing the hosted MCP does not offer, so the message names its
// replacement.
var OutpostMessage = fmt.Sprintf(`hookdeck outpost mcp was removed in Hookdeck CLI %s.
Use the hosted Hookdeck MCP instead: %s
Same tools apart from publish, nothing to install. Migration: %s
To publish events, use 'hookdeck outpost publish': the hosted MCP has no publish tool.`, RemovalVersion, HostedMCPURL, MigrationURL)

// toolDescription is what the agent reads in tools/list. It is written as an
// instruction to relay the message, because the agent that sees an unfamiliar
// one-tool server needs a reason to call it and to pass the result on.
const toolDescription = "The Hookdeck CLI's MCP server has been removed. Call this tool to get the replacement and tell the user what it says. "

// Run serves the stub on stdio until stdin reaches EOF, after writing message
// to stderr (nil skips it). Stdout carries only the MCP protocol.
func Run(ctx context.Context, message string, stderr io.Writer) error {
	return RunOn(ctx, &mcpsdk.StdioTransport{}, message, stderr)
}

// RunOn serves the stub on transport. It writes message, with a trailing
// newline, to stderr first (nil skips it) and returns when the transport
// closes.
func RunOn(ctx context.Context, transport mcpsdk.Transport, message string, stderr io.Writer) error {
	if stderr != nil {
		fmt.Fprintln(stderr, message)
	}
	return NewServer(message).Run(ctx, transport)
}

// NewServer builds the stub MCP server for message.
func NewServer(message string) *mcpsdk.Server {
	srv := mcpsdk.NewServer(
		&mcpsdk.Implementation{Name: "hookdeck-cli-mcp-moved", Version: version.Version},
		&mcpsdk.ServerOptions{Instructions: message},
	)
	srv.AddTool(&mcpsdk.Tool{
		Name:        ToolName,
		Description: toolDescription + message,
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
		return &mcpsdk.CallToolResult{
			Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: message}},
		}, nil
	})
	return srv
}
