package cmd

import (
	"fmt"
	"io"
	"os"
)

// confirmDestructiveAction asks the user to confirm a destructive operation.
//
// It returns (true, nil) to proceed, (false, nil) when the user declined — the
// caller should return nil, this is a successful no-op — and (false, err) when
// confirmation is impossible because no terminal is attached.
//
// That last case is the point. These commands previously called fmt.Scanln and
// discarded its error, so without a terminal the response stayed empty, the
// command printed "Deletion cancelled." and returned nil. A CI job that deleted
// nothing therefore exited 0 and looked like a success. Every one of these
// commands already has a --force flag, so the non-interactive path exists; it
// just was not required.
//
// The prompt and the "cancelled" message go to stderr, so stdout carries only
// the command's result: `api-key create --output json | jq` must get JSON, not
// a question.
func confirmDestructiveAction(prompt, cancelledMessage, forceFlagName string) (bool, error) {
	return confirmDestructiveActionTo(os.Stderr, prompt, cancelledMessage, forceFlagName)
}

// confirmDestructiveActionTo is confirmDestructiveAction with the prompt and
// the "cancelled" message written to w.
//
// A command that prints machine-readable output on stdout (--output json) must
// ask on stderr: a prompt on stdout lands in front of the JSON and breaks the
// parse of whatever pipes it.
func confirmDestructiveActionTo(w io.Writer, prompt, cancelledMessage, forceFlagName string) (bool, error) {
	if !stdinIsTerminal() {
		return false, fmt.Errorf(
			"cannot confirm this action: no terminal is attached.\n"+
				"Re-run with --%s to confirm, or run it in an interactive terminal.",
			forceFlagName)
	}

	fmt.Fprintf(w, "%s [y/N]: ", prompt)

	var response string
	// Error intentionally ignored: a bare Enter yields "unexpected newline" and
	// an empty response, which is a decline — the correct reading of [y/N].
	fmt.Scanln(&response)

	if response != "y" && response != "Y" {
		fmt.Fprintln(w, cancelledMessage)
		return false, nil
	}

	return true, nil
}
