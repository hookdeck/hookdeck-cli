package cmd

import (
	"regexp"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var longHelpFlagPattern = regexp.MustCompile(`--([a-z][a-z0-9-]*)`)

// TestSourceAuthHelpNamesRegisteredFlags checks that every flag the Long help of a command
// using LongSourceAuthType names is a flag that command registers. The connection commands
// prefix their source flags with "source-", so help copied from the source commands once
// told users to pass --webhook-secret, which fails with "unknown flag".
func TestSourceAuthHelpNamesRegisteredFlags(t *testing.T) {
	commands := map[string]*cobra.Command{
		"source create":     newSourceCreateCmd().cmd,
		"source update":     newSourceUpdateCmd().cmd,
		"source upsert":     newSourceUpsertCmd().cmd,
		"connection create": newConnectionCreateCmd().cmd,
		"connection upsert": newConnectionUpsertCmd().cmd,
	}

	for name, c := range commands {
		t.Run(name, func(t *testing.T) {
			matches := longHelpFlagPattern.FindAllStringSubmatch(c.Long, -1)
			require.NotEmpty(t, matches, "Long help should name the auth flags")
			for _, m := range matches {
				// Walk Flags() and PersistentFlags() only: LocalFlags() and InheritedFlags()
				// mutate the shared command tree (see AGENTS.md).
				registered := c.Flags().Lookup(m[1]) != nil || c.PersistentFlags().Lookup(m[1]) != nil
				assert.True(t, registered, "Long help names --%s, which %q does not register", m[1], name)
			}
		})
	}
}

// TestLongSourceAuthTypePrefix pins the flag names each prefix produces.
func TestLongSourceAuthTypePrefix(t *testing.T) {
	source := LongSourceAuthType("")
	for _, f := range []string{"--webhook-secret", "--hmac-secret", "--hmac-algo", "--api-key", "--config"} {
		assert.Contains(t, source, f)
	}
	assert.NotContains(t, source, "--source-")

	connection := LongSourceAuthType("source-")
	for _, f := range []string{"--source-webhook-secret", "--source-hmac-secret", "--source-hmac-algo", "--source-api-key", "--source-config"} {
		assert.Contains(t, connection, f)
	}
	for _, m := range longHelpFlagPattern.FindAllString(connection, -1) {
		assert.Regexp(t, `^--source-`, m, "connection help must only name --source-* flags")
	}
}
