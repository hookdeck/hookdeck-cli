package cmd

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// The API's own 422 for a window under its minimum, as returned for
// PUT /connections/{id} with "window": 30.
const dedupeWindowTooSmall = `{"message":"Error code window must be greater than or equal to 1000 is not defined, your custom type is missing the correct messages definition"}`

// TestDeduplicateWindowHelpSaysMilliseconds: the help said seconds while the
// API takes milliseconds, so following it produced a 422. Every command that
// has the flag is checked, walking Flags() rather than LocalFlags() (see
// AGENTS.md: LocalFlags mutates the shared command tree).
func TestDeduplicateWindowHelpSaysMilliseconds(t *testing.T) {
	commands := map[string]func() string{
		"connection create": func() string { return newConnectionCreateCmd().cmd.Flags().Lookup("rule-deduplicate-window").Usage },
		"connection update": func() string { return newConnectionUpdateCmd().cmd.Flags().Lookup("rule-deduplicate-window").Usage },
		"connection upsert": func() string { return newConnectionUpsertCmd().cmd.Flags().Lookup("rule-deduplicate-window").Usage },
	}
	for name, usage := range commands {
		t.Run(name, func(t *testing.T) {
			u := usage()
			assert.Contains(t, u, "milliseconds")
			assert.Contains(t, u, "1000")
			assert.NotContains(t, u, "in seconds")
		})
	}
}

// TestRuleTimeFlagsSayMilliseconds pins the other two rule time flags, which
// the spec also defines in milliseconds (RetryRule.interval, DelayRule.delay).
func TestRuleTimeFlagsSayMilliseconds(t *testing.T) {
	flags := newConnectionCreateCmd().cmd.Flags()
	for _, name := range []string{"rule-retry-interval", "rule-delay"} {
		assert.Contains(t, flags.Lookup(name).Usage, "milliseconds", name)
	}
}

// respondRejectingWrites answers reads with a stored connection and every
// write with the given status and body.
func respondRejectingWrites(status int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"id":"web_1","name":"my-conn","source":{"id":"src_1","name":"s"},"destination":{"id":"des_1","name":"d"},"rules":[]}`))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

// TestDeduplicateWindowHintAtEachCallSite: create, upsert and update reach the
// API through different code, so each is checked on its own.
func TestDeduplicateWindowHintAtEachCallSite(t *testing.T) {
	sites := map[string][]string{
		"create": {"gateway", "connection", "create", "--name", "my-conn", "--source-id", "src_1", "--destination-id", "des_1"},
		"upsert": {"gateway", "connection", "upsert", "my-conn", "--source-id", "src_1", "--destination-id", "des_1"},
		"update": {"gateway", "connection", "update", "web_1"},
	}
	for name, args := range sites {
		t.Run(name, func(t *testing.T) {
			_, err := runGatewayAgainst(t, respondRejectingWrites(http.StatusUnprocessableEntity, dedupeWindowTooSmall),
				append(args, "--rule-deduplicate-window", "30")...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "greater than or equal to 1000", "the API's message is kept")
			assert.Contains(t, err.Error(), "--rule-deduplicate-window is in milliseconds")
			assert.Contains(t, err.Error(), "pass --rule-deduplicate-window 30000")
		})
	}
}

// TestDeduplicateWindowHintOnlyForSecondsSizedValues: a value already in
// milliseconds that the API rejects for another reason gets no unit hint.
func TestDeduplicateWindowHintOnlyForSecondsSizedValues(t *testing.T) {
	_, err := runGatewayAgainst(t, respondRejectingWrites(http.StatusUnprocessableEntity, `{"message":"window must be less than or equal to 3600000"}`),
		"gateway", "connection", "update", "web_1", "--rule-deduplicate-window", "99999999")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "is in milliseconds")
}

func TestDeduplicateWindowHintIgnoresNonValidationErrors(t *testing.T) {
	f := &connectionRuleFlags{RuleDeduplicateWindow: 30}

	plain := errors.New("network down")
	assert.Equal(t, plain, deduplicateWindowHint(plain, f))

	serverErr := &hookdeck.APIError{StatusCode: http.StatusInternalServerError, Message: "boom"}
	assert.Equal(t, error(serverErr), deduplicateWindowHint(serverErr, f))

	// The hint wraps rather than replaces, so callers can still inspect the
	// status code.
	wrapped := deduplicateWindowHint(&hookdeck.APIError{StatusCode: http.StatusUnprocessableEntity, Message: "x"}, f)
	var apiErr *hookdeck.APIError
	require.True(t, errors.As(wrapped, &apiErr))
	assert.Equal(t, http.StatusUnprocessableEntity, apiErr.StatusCode)
}
