package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArgvWantsJSON(t *testing.T) {
	assert.True(t, argvWantsJSON([]string{"hookdeck", "gateway", "connection", "get", "x", "--output", "json"}))
	assert.True(t, argvWantsJSON([]string{"hookdeck", "--output=json", "gateway"}))
	assert.False(t, argvWantsJSON([]string{"hookdeck", "gateway", "--output", "table"}))
	assert.False(t, argvWantsJSON([]string{"hookdeck", "gateway", "--output"}))
}

func TestPrintCLIErrorJSON(t *testing.T) {
	var buf bytes.Buffer
	printCLIError(&buf, "not found: \"web_x\"", true)
	var got map[string]map[string]string
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	assert.Equal(t, "not found: \"web_x\"", got["error"]["message"])
}

func TestPrintCLIErrorPlain(t *testing.T) {
	var buf bytes.Buffer
	printCLIError(&buf, "boom", false)
	assert.Equal(t, "boom\n", buf.String())
}

// TestExecuteErrorJSON runs Execute in a child process (it calls os.Exit) and
// checks that, with --output json, stdout is one parseable error object.
func TestExecuteErrorJSON(t *testing.T) {
	if os.Getenv("HOOKDECK_TEST_EXECUTE") == "1" {
		os.Args = append([]string{"hookdeck"}, strings.Fields(os.Getenv("HOOKDECK_TEST_ARGS"))...)
		Execute()
		return
	}
	cases := map[string]string{
		"unknown command": "nosuchcmd --output json",
		"no credentials":  "gateway connection get web_x --output=json",
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestExecuteErrorJSON$")
			cmd.Env = append(os.Environ(), "HOOKDECK_TEST_EXECUTE=1", "HOOKDECK_TEST_ARGS="+args,
				"HOME="+t.TempDir(), "XDG_CONFIG_HOME="+t.TempDir(), "HOOKDECK_API_KEY=")
			var stdout bytes.Buffer
			cmd.Stdout = &stdout
			err := cmd.Run()
			require.Error(t, err)
			var got map[string]map[string]string
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &got), stdout.String())
			assert.NotEmpty(t, got["error"]["message"])
		})
	}
}
