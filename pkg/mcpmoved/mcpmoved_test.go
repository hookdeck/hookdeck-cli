package mcpmoved

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var messages = map[string]string{
	"gateway": GatewayMessage,
	"outpost": OutpostMessage,
}

func TestMessagesNameTheReplacement(t *testing.T) {
	for name, m := range messages {
		t.Run(name, func(t *testing.T) {
			assert.Contains(t, m, "was removed in Hookdeck CLI v4.0.0")
			assert.NotContains(t, m, "deprecated")
			assert.Contains(t, m, "https://mcp.hookdeck.com")
			assert.Contains(t, m, "https://hookdeck.com/docs/mcp#migrate-from-the-cli-mcp")
		})
	}
	assert.Contains(t, OutpostMessage, "hookdeck outpost publish")
	assert.NotContains(t, GatewayMessage, "hookdeck outpost publish")
}

// TestStdioSession speaks raw newline-delimited JSON-RPC over pipes, the way an
// MCP client config that runs `hookdeck gateway mcp` does, and checks the
// server exits cleanly when stdin closes.
func TestStdioSession(t *testing.T) {
	for name, msg := range messages {
		t.Run(name, func(t *testing.T) {
			inR, inW := io.Pipe()
			outR, outW := io.Pipe()
			var stderr bytes.Buffer

			done := make(chan error, 1)
			go func() {
				done <- RunOn(context.Background(), &mcpsdk.IOTransport{Reader: inR, Writer: outW}, msg, &stderr)
				outW.Close()
			}()

			out := bufio.NewReader(outR)
			send := func(line string) {
				_, err := io.WriteString(inW, line+"\n")
				require.NoError(t, err)
			}
			recv := func() map[string]any {
				line, err := out.ReadBytes('\n')
				require.NoError(t, err)
				var m map[string]any
				require.NoError(t, json.Unmarshal(line, &m), string(line))
				return m
			}

			send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":"test","version":"1"},"capabilities":{}}}`)
			init := recv()["result"].(map[string]any)
			assert.Equal(t, msg, init["instructions"])
			assert.Contains(t, init["capabilities"], "tools")

			send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)

			send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
			tools := recv()["result"].(map[string]any)["tools"].([]any)
			require.Len(t, tools, 1)
			tool := tools[0].(map[string]any)
			assert.Equal(t, ToolName, tool["name"])
			assert.Contains(t, tool["description"], msg)

			send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"` + ToolName + `","arguments":{}}}`)
			res := recv()["result"].(map[string]any)
			content := res["content"].([]any)
			require.Len(t, content, 1)
			assert.Equal(t, msg, content[0].(map[string]any)["text"])
			assert.NotEqual(t, true, res["isError"])

			// An agent calling a tool from the removed server gets a JSON-RPC
			// error, not a hang.
			send(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"gateway_events_read","arguments":{"action":"list"}}}`)
			assert.NotNil(t, recv()["error"])

			// EOF on stdin ends the session cleanly.
			require.NoError(t, inW.Close())
			select {
			case err := <-done:
				assert.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Fatal("server did not exit on stdin EOF")
			}

			assert.Equal(t, msg+"\n", stderr.String(), "message goes to stderr on start; stdout is protocol only")
		})
	}
}

func TestClientSeesInstructionsAndTool(t *testing.T) {
	ctx := context.Background()
	serverT, clientT := mcpsdk.NewInMemoryTransports()
	go func() { _ = RunOn(ctx, serverT, OutpostMessage, nil) }()

	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "c", Version: "1"}, nil)
	cs, err := client.Connect(ctx, clientT, nil)
	require.NoError(t, err)
	defer cs.Close()

	assert.Equal(t, OutpostMessage, cs.InitializeResult().Instructions)

	list, err := cs.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, list.Tools, 1)

	res, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: ToolName})
	require.NoError(t, err)
	require.Len(t, res.Content, 1)
	assert.True(t, strings.HasPrefix(res.Content[0].(*mcpsdk.TextContent).Text, "hookdeck outpost mcp was removed"))
}
