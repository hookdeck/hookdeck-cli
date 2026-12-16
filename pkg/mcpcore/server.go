package mcpcore

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/version"
)

// ToolDef pairs a tool definition (with its JSON Schema) with the handler that
// serves it.
type ToolDef struct {
	Tool    *mcpsdk.Tool
	Handler mcpsdk.ToolHandler
}

// Options configure a product-specific MCP server built on this package.
type Options struct {
	// Name is the MCP server identity reported at initialize
	// (e.g. "hookdeck-gateway", "hookdeck-outpost").
	Name string

	// ToolPrefix namespaces every tool this server exposes (e.g. "hookdeck",
	// "outpost") so several Hookdeck MCP servers can be configured in one client
	// without colliding.
	ToolPrefix string

	// PlatformPrefix namespaces tools that belong to the Hookdeck platform
	// rather than to a single product (login, projects). Defaults to
	// DefaultPlatformPrefix, which is what every server should use.
	PlatformPrefix string

	// Client is the API client shared by every tool handler. Handlers mutate it
	// in place (e.g. ProjectID on a project switch), so each server must be given
	// the client for its own API.
	Client *hookdeck.Client

	// AccountClient answers the account-level requests that are not part of a
	// product API: listing projects and validating credentials. A product served
	// from its own host cannot answer those, so it must supply the account API
	// client here. Defaults to Client.
	AccountClient *hookdeck.Client

	// Config is the CLI configuration, used by the login tool to persist
	// credentials.
	Config *config.Config

	// WriteEnabled reports whether write actions are available in this session.
	WriteEnabled bool

	// ProjectFilter, when set, is the project type (see pkg/config) the projects
	// tool lists and allows switching to. Empty means no filtering.
	ProjectFilter string

	// DeprecationNotice, when set, marks the server as deprecated. It is written
	// to Stderr when the server starts, returned as the MCP initialize
	// instructions, and appended to the first tool result of the session. Help
	// tools add it themselves (see AppendNoticeToHelp).
	DeprecationNotice string

	// Stderr receives the deprecation notice at start. Defaults to os.Stderr.
	// Never stdout: the stdio transport carries the MCP protocol there.
	Stderr io.Writer

	// ToolDefs supplies the tools to register. It receives the constructed
	// server so definitions can reach the client, write mode and tool names.
	ToolDefs func(*Server) []ToolDef
}

// Server wraps the MCP SDK server and the Hookdeck API client.
type Server struct {
	opts          Options
	client        *hookdeck.Client
	accountClient *hookdeck.Client
	cfg           *config.Config
	mcpServer     *mcpsdk.Server
	notice        *noticeOnce

	// A background browser login can finish during any tool call. Publish the
	// new profile and both clients together, between calls, never midway through one.
	loginCommitMu sync.RWMutex

	// sessionCtx is the context passed to RunStdio. It is cancelled when the
	// MCP transport closes (stdin EOF). Background goroutines (e.g. login
	// polling) should select on this — NOT on the per-request ctx passed to
	// tool handlers, which is cancelled when the handler returns.
	sessionCtx context.Context
}

// NewServer creates an MCP server from the given options and registers the
// tools returned by Options.ToolDefs.
//
// The client is shared across all tool handlers; changing its ProjectID (e.g.
// via the projects tool's use action) affects subsequent calls within the same
// session.
func NewServer(opts Options) *Server {
	s := &Server{opts: opts, client: opts.Client, accountClient: opts.AccountClient, cfg: opts.Config}
	s.notice = &noticeOnce{notice: opts.DeprecationNotice}
	if s.accountClient == nil {
		s.accountClient = opts.Client
	}

	s.mcpServer = mcpsdk.NewServer(
		&mcpsdk.Implementation{
			Name:    opts.Name,
			Version: version.Version,
		},
		// The tools capability is inferred from AddTool calls. Instructions are
		// returned on initialize and carry the deprecation notice, if any.
		&mcpsdk.ServerOptions{Instructions: opts.DeprecationNotice},
	)

	if opts.ToolDefs != nil {
		for _, td := range opts.ToolDefs(s) {
			s.mcpServer.AddTool(td.Tool, s.wrapWithTelemetry(td.Tool.Name, td.Handler))
		}
	}

	return s
}

// Client returns the API client shared by this server's tool handlers.
func (s *Server) Client() *hookdeck.Client { return s.client }

// AccountClient returns the client used for account-level requests: listing
// projects and validating credentials.
func (s *Server) AccountClient() *hookdeck.Client { return s.accountClient }

// projectClients returns every client whose project and credentials must stay
// in step. The account client is only listed separately when it is a different
// client from the product one.
func (s *Server) projectClients() []*hookdeck.Client {
	if s.accountClient == nil || s.accountClient == s.client {
		return []*hookdeck.Client{s.client}
	}
	return []*hookdeck.Client{s.client, s.accountClient}
}

// Config returns the CLI configuration this server was built with.
func (s *Server) Config() *config.Config { return s.cfg }

// WriteEnabled reports whether write actions are available in this session.
func (s *Server) WriteEnabled() bool { return s.opts.WriteEnabled }

// ProjectFilter returns the project type this server serves, or "" when it
// serves any project type.
func (s *Server) ProjectFilter() string { return s.opts.ProjectFilter }

// ToolName returns the fully qualified name for a resource, e.g. "outpost_events".
func (s *Server) ToolName(resource string) string {
	if s.opts.ToolPrefix == "" {
		return resource
	}
	return s.opts.ToolPrefix + "_" + resource
}

// ToolPrefix returns the tool-name prefix including the separator, e.g. "outpost_".
func (s *Server) ToolPrefix() string {
	if s.opts.ToolPrefix == "" {
		return ""
	}
	return s.opts.ToolPrefix + "_"
}

// LoginToolName returns the name of this server's login tool.
func (s *Server) LoginToolName() string { return s.platformToolName("login") }

// HelpToolName returns the name of this server's help tool. Help is a product
// tool — it documents that product's tools — so it takes the product prefix.
func (s *Server) HelpToolName() string { return s.ToolName("help") }

// DefaultPlatformPrefix is the prefix for platform-level tools. You log in to
// Hookdeck and switch Hookdeck projects, whichever product's server you are in.
const DefaultPlatformPrefix = "hookdeck"

// ProjectsReadToolName and ProjectsUseToolName name the two halves the projects
// tool was split into.
//
// There is deliberately no single ProjectsToolName. It used to return
// "hookdeck_projects", which stopped existing when the tool was split, and
// because it was a helper rather than a literal the stale name propagated
// silently into help text, tool descriptions and error hints — all of which
// then told agents to call a tool that answers "unknown tool". Forcing the
// caller to say which half it means is what stops that recurring.
func (s *Server) ProjectsReadToolName() string {
	return s.platformToolName("projects") + "_" + GroupRead
}

// ProjectsUseToolName names the tool that switches the active project.
func (s *Server) ProjectsUseToolName() string {
	return s.platformToolName("projects") + "_use"
}

// platformToolName names a tool that belongs to the Hookdeck platform rather
// than to one product.
//
// Logging in and switching projects are Hookdeck operations, not Gateway or
// Outpost ones, so they keep the platform prefix in every server. Product tools
// (ToolName) take the product's own prefix. Both servers therefore expose the
// same hookdeck_login and hookdeck_projects_* tools, which is correct: it is the same
// operation, and a client that has both configured sees one consistent name for
// it.
func (s *Server) platformToolName(resource string) string {
	prefix := s.opts.PlatformPrefix
	if prefix == "" {
		prefix = DefaultPlatformPrefix
	}
	return prefix + "_" + resource
}

// PlatformSpecs are the specs both servers expose under the hookdeck_ prefix.
//
// They live here rather than in either product because they are the same
// operation whichever product's server you are in — you log in to Hookdeck, you
// switch a Hookdeck project. A client with both servers configured should see
// one name for each.
//
// summary is the product's own wording for the projects tool, which differs
// because the surrounding advice does (which tools to call next, and why the
// active project matters to them).
func (s *Server) PlatformSpecs(projectsSummary string) []ToolSpec {
	return []ToolSpec{
		s.ProjectsSpec(projectsSummary),
	}
}

// RequireAuth guards a handler on an unauthenticated session, naming this
// server's login tool.
func (s *Server) RequireAuth() *mcpsdk.CallToolResult {
	return RequireAuth(s.client, s.LoginToolName())
}

// mcpClientInfo extracts the MCP client name/version string from the
// session's initialize params. Returns "" if unavailable.
func mcpClientInfo(req *mcpsdk.CallToolRequest) string {
	if req.Session == nil {
		return ""
	}
	params := req.Session.InitializeParams()
	if params == nil || params.ClientInfo == nil {
		return ""
	}
	ci := params.ClientInfo
	if ci.Version != "" {
		return fmt.Sprintf("%s/%s", ci.Name, ci.Version)
	}
	return ci.Name
}

// wrapWithTelemetry returns a handler that sets per-invocation telemetry on the
// shared client before delegating to the original handler.
func (s *Server) wrapWithTelemetry(toolName string, handler mcpsdk.ToolHandler) mcpsdk.ToolHandler {
	return func(ctx context.Context, req *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
		s.loginCommitMu.RLock()
		defer s.loginCommitMu.RUnlock()

		// Extract the action from the request arguments for command_path.
		action := extractAction(req)
		commandPath := toolName
		if action != "" {
			commandPath = toolName + "/" + action
		}

		deviceName, _ := os.Hostname()

		telemetry := &hookdeck.CLITelemetry{
			Source:       "mcp",
			Environment:  hookdeck.DetectEnvironment(),
			CommandPath:  commandPath,
			InvocationID: hookdeck.NewInvocationID(),
			DeviceName:   deviceName,
			MCPClient:    mcpClientInfo(req),
		}
		// One invocation can reach both APIs (a projects call lists through the
		// account API and then scopes the product one), so both carry the same
		// telemetry rather than only the first.
		for _, c := range s.projectClients() {
			c.Telemetry = telemetry
		}
		defer func() {
			for _, c := range s.projectClients() {
				c.Telemetry = nil
			}
		}()

		FillProjectDisplayNameIfNeeded(ctx, s.accountClient, s.client)

		res, err := handler(ctx, req)
		if err != nil {
			return res, err
		}
		return s.notice.apply(res), nil
	}
}

// extractAction parses the "action" field from the tool call arguments.
func extractAction(req *mcpsdk.CallToolRequest) string {
	if req.Params.Arguments == nil {
		return ""
	}
	var args map[string]interface{}
	if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
		return ""
	}
	if action, ok := args["action"].(string); ok {
		return action
	}
	return ""
}

// RunStdio starts the MCP server on stdin/stdout and blocks until the
// connection is closed (i.e. stdin reaches EOF).
func (s *Server) RunStdio(ctx context.Context) error {
	return s.Run(ctx, &mcpsdk.StdioTransport{})
}

// Run starts the MCP server on the given transport. It stores ctx as the
// session-level context so background goroutines (e.g. login polling) can
// detect when the session ends.
func (s *Server) Run(ctx context.Context, transport mcpsdk.Transport) error {
	s.sessionCtx = ctx
	stderr := s.opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	WriteDeprecationNotice(stderr, s.opts.DeprecationNotice)
	return s.mcpServer.Run(ctx, transport)
}
