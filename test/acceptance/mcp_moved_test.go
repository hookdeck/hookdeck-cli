//go:build mcp

package acceptance

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Hookdeck CLI v4.0.0 removed the MCP servers. `gateway mcp` and `outpost mcp`
// remain as hidden stubs that tell the client where the MCP moved. They need no
// credentials, so these tests run with an empty config.
func TestMovedMCPStubs(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping acceptance test in short mode")
	}
	projectRoot, err := filepath.Abs("../..")
	require.NoError(t, err)

	cases := []struct {
		name        string
		command     []string
		wantPublish bool
	}{
		{"gateway", []string{"gateway", "mcp"}, false},
		{"outpost", []string{"outpost", "mcp", "--allow-write"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdin := strings.Join(append(append([]string{}, mcpHandshake...),
				`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
				`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"hookdeck_cli_mcp_moved","arguments":{}}}`,
			), "\n") + "\n"

			stdout, stderr, _ := RunMCPSubprocess(t, projectRoot, "", tc.command, nil, stdin, 60*time.Second)

			assert.Contains(t, stderr, "was removed in Hookdeck CLI v4.0.0")
			assert.Contains(t, stderr, "https://mcp.hookdeck.com")
			assert.Equal(t, tc.wantPublish, strings.Contains(stderr, "hookdeck outpost publish"))

			init := findJSONRPCResponseByID(t, stdout, 1)["result"].(map[string]any)
			assert.Contains(t, init["instructions"], "https://hookdeck.com/docs/mcp#migrate-from-the-cli-mcp")

			tools := findJSONRPCResponseByID(t, stdout, 2)["result"].(map[string]any)["tools"].([]any)
			require.Len(t, tools, 1)

			call := findJSONRPCResponseByID(t, stdout, 3)["result"].(map[string]any)
			text := call["content"].([]any)[0].(map[string]any)["text"].(string)
			assert.Contains(t, text, "https://mcp.hookdeck.com")
		})
	}
}
