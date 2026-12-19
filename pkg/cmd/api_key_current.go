package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
)

// isCurrentAPIKey reports whether id is the organization API key the CLI is
// signed in with.
//
// Only an organization key is saved as it is, so only that one can be rolled or
// deleted from under the CLI. The check asks the API which key the saved secret
// is (GET /cli-auth/api-key) and compares IDs. If it can't tell, the answer is
// no: the warning is a courtesy, and a failed check must not block the roll or
// the delete the user asked for.
func isCurrentAPIKey(ctx context.Context, id string) bool {
	if !Config.Profile.IsOrgAPIKey() {
		return false
	}
	described, err := Config.GetAPIClient().InspectAPIKey(ctx)
	return err == nil && described.APIKeyID != "" && described.APIKeyID == id
}

// currentKeyNote ends each confirmation text for the key the CLI uses.
const currentKeyNote = "\nThis is the key the CLI is signed in with, so its saved copy stops working too."

// reportCurrentKeyLost tells the user how to sign the CLI in again once the key
// it was using has been rolled or deleted. It writes to w, which is stderr so
// that --output json stays parseable. The new secret isn't repeated here: it is
// in the command's own output, printed once.
func reportCurrentKeyLost(w io.Writer, rolled bool, when string) {
	if rolled {
		fmt.Fprintf(w, "\nThe key the CLI is signed in with was rolled, so the saved copy stops working %s. "+
			"To keep using the CLI, save the new key: hookdeck ci --api-key <the new secret>\n", when)
		return
	}
	fmt.Fprint(w, "\nThe key the CLI was signed in with is deleted, so the CLI is signed out. "+
		"Sign in again with hookdeck login, or save another key: hookdeck ci --api-key <api key>\n")
}

var currentKeyWriter io.Writer = os.Stderr
