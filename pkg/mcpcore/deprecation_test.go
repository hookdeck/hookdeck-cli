package mcpcore

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

const testJSONBody = `{"data":{"ok":true},"meta":{}}`

// newNoticeServer builds a server with one tool that returns a JSON envelope,
// the shape every resource tool returns.
func newNoticeServer(notice string, stderr io.Writer) *Server {
	return NewServer(Options{
		Name:              "test",
		ToolPrefix:        "t",
		Client:            &hookdeck.Client{},
		DeprecationNotice: notice,
		Stderr:            stderr,
		ToolDefs: func(*Server) []ToolDef {
			return []ToolDef{{
				Tool: &mcpsdk.Tool{
					Name:        "t_echo",
					Description: "echo",
					InputSchema: map[string]any{"type": "object"},
				},
				Handler: func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
					return TextResult(testJSONBody), nil
				},
			}}
		},
	})
}

func connectNoticeServer(t *testing.T, srv *Server) *mcpsdk.ClientSession {
	t.Helper()
	serverTransport, clientTransport := mcpsdk.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Run(ctx, serverTransport) }()
	c := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "c", Version: "0"}, nil)
	session, err := c.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func callEcho(t *testing.T, s *mcpsdk.ClientSession) *mcpsdk.CallToolResult {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: "t_echo", Arguments: map[string]any{}})
	require.NoError(t, err)
	return res
}

func textItems(t *testing.T, res *mcpsdk.CallToolResult) []string {
	t.Helper()
	var out []string
	for _, c := range res.Content {
		tc, ok := c.(*mcpsdk.TextContent)
		require.True(t, ok, "unexpected content type %T", c)
		out = append(out, tc.Text)
	}
	return out
}

func TestDeprecationNoticeWrittenToStderrAtStart(t *testing.T) {
	var stderr bytes.Buffer
	srv := newNoticeServer(GatewayDeprecationNotice, &stderr)
	connectNoticeServer(t, srv)

	require.Equal(t, GatewayDeprecationNotice+"\n", stderr.String())
}

// The stdio transport carries JSON-RPC on stdout, so a notice printed there
// would corrupt the stream. This runs the real stdio transport against pipes
// and requires every stdout line to be a JSON-RPC message.
func TestDeprecationNoticeStdoutStaysProtocolOnly(t *testing.T) {
	inR, inW, err := os.Pipe()
	require.NoError(t, err)
	outR, outW, err := os.Pipe()
	require.NoError(t, err)
	errR, errW, err := os.Pipe()
	require.NoError(t, err)

	origIn, origOut, origErr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = inR, outW, errW
	t.Cleanup(func() { os.Stdin, os.Stdout, os.Stderr = origIn, origOut, origErr })

	// No Stderr override: this exercises the default (os.Stderr).
	srv := newNoticeServer(GatewayDeprecationNotice, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.RunStdio(ctx) }()

	_, err = io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":"t","version":"1"},"capabilities":{}}}`+"\n")
	require.NoError(t, err)

	// Wait for the initialize response, then close stdin so the server exits.
	line, err := bufio.NewReader(outR).ReadString('\n')
	require.NoError(t, err)
	inW.Close()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
	outW.Close()
	errW.Close()
	os.Stdin, os.Stdout, os.Stderr = origIn, origOut, origErr

	rest, _ := io.ReadAll(outR)
	for _, l := range strings.Split(strings.TrimSpace(line+string(rest)), "\n") {
		var msg map[string]any
		require.NoError(t, json.Unmarshal([]byte(l), &msg), "stdout line is not JSON: %q", l)
		assert.Equal(t, "2.0", msg["jsonrpc"])
	}
	// The notice is legitimately inside the initialize result as instructions, so
	// "no notice on stdout" means: nothing but JSON-RPC lines, checked above.

	stderr, _ := io.ReadAll(errR)
	assert.Contains(t, string(stderr), GatewayDeprecationNotice)
}

func TestDeprecationNoticeInInstructions(t *testing.T) {
	srv := newNoticeServer(OutpostDeprecationNotice, io.Discard)
	session := connectNoticeServer(t, srv)

	assert.Equal(t, OutpostDeprecationNotice, session.InitializeResult().Instructions)
}

func TestFirstToolResultCarriesNoticeSecondDoesNot(t *testing.T) {
	srv := newNoticeServer(GatewayDeprecationNotice, io.Discard)
	session := connectNoticeServer(t, srv)

	first := textItems(t, callEcho(t, session))
	require.Len(t, first, 2)
	// The JSON envelope is untouched and still parses; the notice is its own item.
	assert.Equal(t, testJSONBody, first[0])
	assert.True(t, json.Valid([]byte(first[0])))
	assert.Equal(t, GatewayDeprecationNotice, first[1])

	second := textItems(t, callEcho(t, session))
	assert.Equal(t, []string{testJSONBody}, second)
}

func TestNoNoticeWhenServerNotDeprecated(t *testing.T) {
	var stderr bytes.Buffer
	srv := newNoticeServer("", &stderr)
	session := connectNoticeServer(t, srv)

	assert.Empty(t, stderr.String())
	assert.Empty(t, session.InitializeResult().Instructions)
	assert.Equal(t, []string{testJSONBody}, textItems(t, callEcho(t, session)))
}

func TestHelpResultWithNoticeIsNotDuplicatedByFirstResult(t *testing.T) {
	srv := newNoticeServer(GatewayDeprecationNotice, io.Discard)
	help := srv.AppendNoticeToHelp(TextResult("help text"))
	assert.Contains(t, textItems(t, help)[0], GatewayDeprecationNotice)

	// A help result that already carries the notice counts as the notice shown.
	res := srv.notice.apply(help)
	assert.Len(t, res.Content, 1)
	assert.Len(t, srv.notice.apply(TextResult("x")).Content, 1)
}

func TestNoticeContent(t *testing.T) {
	for name, n := range map[string]string{"gateway": GatewayDeprecationNotice, "outpost": OutpostDeprecationNotice} {
		assert.Contains(t, n, "hookdeck "+name+" mcp is deprecated and will be removed in Hookdeck CLI v4.0.0.", name)
		assert.Contains(t, n, "https://mcp.hookdeck.com", name)
		assert.Contains(t, n, "https://hookdeck.com/docs/mcp#migrate-from-the-cli-mcp", name)
	}
	assert.Contains(t, OutpostDeprecationNotice, "hookdeck outpost publish")
	assert.NotContains(t, GatewayDeprecationNotice, "outpost publish")
}
