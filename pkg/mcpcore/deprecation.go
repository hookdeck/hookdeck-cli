package mcpcore

import (
	"fmt"
	"io"
	"strings"
	"sync/atomic"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The hosted Hookdeck MCP replaces the local servers in this CLI. These are
// the only places its URLs are written down, so every surface that mentions
// the deprecation (stderr, instructions, help tools, first result, command help
// and the README) is built from them.
const (
	// HostedMCPURL is the hosted Hookdeck MCP server.
	HostedMCPURL = "https://mcp.hookdeck.com"

	// MigrationURL is the guide for moving from the CLI's MCP servers to the
	// hosted one.
	MigrationURL = "https://hookdeck.com/docs/mcp#migrate-from-the-cli-mcp"

	// RemovalVersion is the CLI release that removes the local MCP servers. No
	// date is given anywhere: v4.0.0 has none yet.
	RemovalVersion = "v4.0.0"
)

// GatewayDeprecationNotice is the notice for 'hookdeck gateway mcp'.
var GatewayDeprecationNotice = fmt.Sprintf(`hookdeck gateway mcp is deprecated and will be removed in Hookdeck CLI %s.
Use the hosted Hookdeck MCP instead: %s
Same tools, nothing to install. Migration: %s`, RemovalVersion, HostedMCPURL, MigrationURL)

// OutpostDeprecationNotice is the notice for 'hookdeck outpost mcp'. Publishing
// is the one thing the hosted MCP does not offer, so the notice names its
// replacement.
var OutpostDeprecationNotice = fmt.Sprintf(`hookdeck outpost mcp is deprecated and will be removed in Hookdeck CLI %s.
Use the hosted Hookdeck MCP instead: %s
Same tools apart from publish, nothing to install. Migration: %s
To publish events, use 'hookdeck outpost publish': the hosted MCP has no publish tool.`, RemovalVersion, HostedMCPURL, MigrationURL)

// WriteDeprecationNotice writes the notice, with a trailing newline, to w.
// Callers pass stderr: stdout carries the MCP protocol on the stdio transport.
func WriteDeprecationNotice(w io.Writer, notice string) {
	if notice == "" || w == nil {
		return
	}
	fmt.Fprintln(w, notice)
}

// noticeOnce appends the notice to the first tool result of a session only.
type noticeOnce struct {
	notice string
	shown  atomic.Bool
}

// apply returns res with the notice appended as its own text content item the
// first time it is called, and unchanged afterwards.
//
// The notice is a separate item rather than text added to an existing one
// because tool results carry JSON in their first text item (the data/meta
// envelope): appending prose to that string would make it unparseable for
// every client that reads it as JSON. Clients that read only the first item
// are unaffected; clients that read all items show the model the notice.
//
// A result that already contains the notice (the help tools) is left as it is,
// but still counts as the notice having been shown.
func (n *noticeOnce) apply(res *mcpsdk.CallToolResult) *mcpsdk.CallToolResult {
	if n == nil || n.notice == "" || res == nil {
		return res
	}
	if n.shown.Swap(true) {
		return res
	}
	for _, c := range res.Content {
		if tc, ok := c.(*mcpsdk.TextContent); ok && strings.Contains(tc.Text, n.notice) {
			return res
		}
	}
	res.Content = append(res.Content, &mcpsdk.TextContent{Text: n.notice})
	return res
}

// AppendNoticeToHelp adds the server's deprecation notice to the text of a help
// tool result, so the overview and every topic carry it. Help output is plain
// text, not the JSON envelope, so extending the text is safe here. Error
// results are left alone: they are not help text.
func (s *Server) AppendNoticeToHelp(res *mcpsdk.CallToolResult) *mcpsdk.CallToolResult {
	n := s.opts.DeprecationNotice
	if n == "" || res == nil || res.IsError {
		return res
	}
	for _, c := range res.Content {
		if tc, ok := c.(*mcpsdk.TextContent); ok {
			tc.Text += "\n\n" + n
			return res
		}
	}
	res.Content = append(res.Content, &mcpsdk.TextContent{Text: n})
	return res
}
