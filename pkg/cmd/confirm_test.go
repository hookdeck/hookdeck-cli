package cmd

import (
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConfirmDestructiveActionWithoutTerminal covers the fix for destructive
// commands exiting 0 on a skipped confirmation. `source delete`, `destination
// delete`, `connection delete`, `transformation delete` and `issue dismiss` all
// called fmt.Scanln and discarded its error, so with no terminal the response
// stayed empty, they printed "cancelled" and returned nil — a CI job that deleted
// nothing exited 0 and looked like a success.
func TestConfirmDestructiveActionWithoutTerminal(t *testing.T) {
	original := stdinIsTerminal
	t.Cleanup(func() { stdinIsTerminal = original })

	stdinIsTerminal = func() bool { return false }

	proceed, err := confirmDestructiveAction("Are you sure?", "Deletion cancelled.", "force")

	require.Error(t, err, "a confirmation that cannot be asked must be an error, not a silent no-op")
	assert.False(t, proceed, "must never proceed with a destructive action it could not confirm")

	assert.Contains(t, err.Error(), "--force",
		"the error must name the flag that makes this work non-interactively")
	assert.Contains(t, err.Error(), "no terminal is attached",
		"the error must explain why the prompt was skipped")
}

// TestConfirmDestructiveActionNamesTheRightFlag guards the caller contract: the
// helper takes the flag name so the message stays correct if a command ever uses
// something other than --force.
func TestConfirmDestructiveActionNamesTheRightFlag(t *testing.T) {
	original := stdinIsTerminal
	t.Cleanup(func() { stdinIsTerminal = original })

	stdinIsTerminal = func() bool { return false }

	_, err := confirmDestructiveAction("Are you sure?", "Cancelled.", "yes")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--yes")
}

// The prompt must not reach stdout. `api-key create --output json` run in a
// terminal with its output piped prints the secret as JSON; a prompt on stdout
// would come first and break the JSON.
func TestConfirmDestructiveActionPromptsOnStderr(t *testing.T) {
	original := stdinIsTerminal
	t.Cleanup(func() { stdinIsTerminal = original })
	stdinIsTerminal = func() bool { return true }

	in, inW, err := os.Pipe()
	require.NoError(t, err)
	_, _ = inW.WriteString("y\n")
	require.NoError(t, inW.Close())
	oldIn := os.Stdin
	os.Stdin = in
	t.Cleanup(func() { os.Stdin = oldIn })

	errR, errW, err := os.Pipe()
	require.NoError(t, err)
	oldErr := os.Stderr
	os.Stderr = errW
	t.Cleanup(func() { os.Stderr = oldErr })

	var proceed bool
	out, runErr := captureStdoutErr(t, func() error {
		var e error
		proceed, e = confirmDestructiveAction("Create the key?", "Cancelled.", "force")
		return e
	})
	os.Stderr = oldErr
	require.NoError(t, errW.Close())
	stderr, _ := io.ReadAll(errR)

	require.NoError(t, runErr)
	assert.True(t, proceed)
	assert.Empty(t, out, "stdout carries only the command's result")
	assert.Contains(t, string(stderr), "Create the key? [y/N]")
}
