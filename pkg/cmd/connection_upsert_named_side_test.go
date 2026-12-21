package cmd

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// shopSource is an existing source that is not the source of any listed
// connection, of a type other than the WEBHOOK default.
func shopSource() hookdeck.Source {
	return hookdeck.Source{ID: "src_shop", Name: "shop-src", Type: "SHOPIFY"}
}

// newConnectionArgs are upsert flags for a connection that does not exist yet,
// naming the source with --source-name only.
func newConnectionArgs(sourceName string, extra ...string) []string {
	args := []string{"gateway", "connection", "upsert", "new-conn",
		"--source-name", sourceName,
		"--destination-name", "local", "--destination-type", "CLI", "--destination-cli-path", "/x"}
	return append(args, extra...)
}

func sentSource(t *testing.T, stub *stubConnectionAPI) map[string]interface{} {
	t.Helper()
	writes := stub.writes()
	require.Len(t, writes, 1)
	require.Equal(t, http.MethodPut, writes[0].Method)
	source, ok := writes[0].Body["source"].(map[string]interface{})
	require.True(t, ok, "the source must be sent inline, got %v", writes[0].Body)
	return source
}

func sentDestination(t *testing.T, stub *stubConnectionAPI) map[string]interface{} {
	t.Helper()
	writes := stub.writes()
	require.Len(t, writes, 1)
	dest, ok := writes[0].Body["destination"].(map[string]interface{})
	require.True(t, ok, "the destination must be sent inline, got %v", writes[0].Body)
	return dest
}

func countGets(stub *stubConnectionAPI, path string) int {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	n := 0
	for _, r := range stub.requests {
		if r.Method == http.MethodGet && r.Path == hookdeck.APIPathPrefix+path {
			n++
		}
	}
	return n
}

// TestConnectionUpsertNewConnectionKeepsNamedSourceType is the reported case:
// creating a connection with --source-name for an existing SHOPIFY source and
// no --source-type sent the source as WEBHOOK, and the API's upsert by name
// converted the stored source, dropping its verification.
func TestConnectionUpsertNewConnectionKeepsNamedSourceType(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		name := "apply"
		var extra []string
		if dryRun {
			name, extra = "dry-run", []string{"--dry-run"}
		}
		t.Run(name, func(t *testing.T) {
			stub, err := runConnectionCommandWithSides(t, nil,
				stubSides{sources: []hookdeck.Source{shopSource()}},
				newConnectionArgs("shop-src", extra...)...)
			require.NoError(t, err)
			if !dryRun {
				require.Equal(t, "SHOPIFY", sentSource(t, stub)["type"])
				return
			}
			require.Empty(t, stub.writes())
			require.Equal(t, 1, countGets(stub, "/sources"), "dry-run must look the source up too")
		})
	}
}

// TestConnectionUpsertNewConnectionNewSourceIsWebhook is the negative control:
// when no source has the name, a new WEBHOOK source is still created.
func TestConnectionUpsertNewConnectionNewSourceIsWebhook(t *testing.T) {
	stub, err := runConnectionCommandWithSides(t, nil,
		stubSides{sources: []hookdeck.Source{shopSource()}},
		newConnectionArgs("brand-new-src")...)
	require.NoError(t, err)
	require.Equal(t, "WEBHOOK", sentSource(t, stub)["type"])
}

// TestConnectionUpsertExistingConnectionKeepsNamedSourceType: on an existing
// connection, a --source-name for a different source took the current
// source's type (WEBHOOK here), converting the named SHOPIFY source.
func TestConnectionUpsertExistingConnectionKeepsNamedSourceType(t *testing.T) {
	stub, err := runConnectionCommandWithSides(t, storedWithSides(),
		stubSides{sources: []hookdeck.Source{shopSource()}},
		"gateway", "connection", "upsert", "my-conn", "--source-name", "shop-src")
	require.NoError(t, err)
	require.Equal(t, "SHOPIFY", sentSource(t, stub)["type"])
}

// TestConnectionUpsertOwnSourceNeedsNoLookup: the connection's own source
// already carries its type, so no source lookup is made.
func TestConnectionUpsertOwnSourceNeedsNoLookup(t *testing.T) {
	stub, err := runConnectionCommandWithSides(t, storedWithSides(),
		stubSides{failLookups: true},
		"gateway", "connection", "upsert", "my-conn", "--source-name", "my-src")
	require.NoError(t, err)
	require.Zero(t, countGets(stub, "/sources"))
	require.Equal(t, "WEBHOOK", sentSource(t, stub)["type"])
}

// TestConnectionUpsertExplicitSourceTypeNeedsNoLookup: --source-type is sent
// as given, without a lookup.
func TestConnectionUpsertExplicitSourceTypeNeedsNoLookup(t *testing.T) {
	stub, err := runConnectionCommandWithSides(t, nil,
		stubSides{failLookups: true},
		newConnectionArgs("shop-src", "--source-type", "STRIPE")...)
	require.NoError(t, err)
	require.Zero(t, countGets(stub, "/sources"))
	require.Equal(t, "STRIPE", sentSource(t, stub)["type"])
}

// TestConnectionUpsertFailedSourceLookupWritesNothing: falling back to WEBHOOK
// when the lookup fails is exactly what converts the stored source.
func TestConnectionUpsertFailedSourceLookupWritesNothing(t *testing.T) {
	stub, err := runConnectionCommandWithSides(t, nil,
		stubSides{failLookups: true},
		newConnectionArgs("shop-src")...)
	require.Error(t, err)
	require.Contains(t, err.Error(), "--source-type")
	require.Empty(t, stub.writes())
}

// TestConnectionUpsertNewConnectionKeepsNamedDestination: --destination-name
// for an existing destination without --destination-type failed with
// "unsupported destination type". It now takes the stored type, and a stored
// CLI path is not reset to the "/" default.
func TestConnectionUpsertNewConnectionKeepsNamedDestination(t *testing.T) {
	dest := hookdeck.Destination{ID: "des_cli", Name: "my-cli", Type: "CLI",
		Config: map[string]interface{}{"path": "/hooks"}}
	stub, err := runConnectionCommandWithSides(t, nil,
		stubSides{sources: []hookdeck.Source{shopSource()}, destinations: []hookdeck.Destination{dest}},
		"gateway", "connection", "upsert", "new-conn",
		"--source-name", "shop-src", "--destination-name", "my-cli")
	require.NoError(t, err)

	sent := sentDestination(t, stub)
	require.Equal(t, "CLI", sent["type"])
	if cfg, ok := sent["config"].(map[string]interface{}); ok {
		require.NotContains(t, cfg, "path", "the stored CLI path must not be reset")
	}
	require.Equal(t, "SHOPIFY", sentSource(t, stub)["type"])
}

// TestConnectionUpsertNamedDestinationKeepsOverrides: delivery-group flags on
// a destination named by --destination-name keep its stored overrides, as they
// do for the connection's own destination.
func TestConnectionUpsertNamedDestinationKeepsOverrides(t *testing.T) {
	dest := hookdeck.Destination{ID: "des_http", Name: "web", Type: "HTTP",
		Config: map[string]interface{}{
			"url": "https://api.example.com",
			"delivery_policy": map[string]interface{}{
				"groups": map[string]interface{}{
					"key": "body.customer_id", "rate": 10, "rate_period": "second",
					"overrides": map[string]interface{}{
						"cust_1": map[string]interface{}{"rate": 5, "rate_period": "minute"},
					},
				},
			},
		}}
	stub, err := runConnectionCommandWithSides(t, nil,
		stubSides{sources: []hookdeck.Source{shopSource()}, destinations: []hookdeck.Destination{dest}},
		"gateway", "connection", "upsert", "new-conn",
		"--source-name", "shop-src", "--destination-name", "web",
		"--destination-url", "https://api.example.com",
		"--destination-delivery-group-key", "body.customer_id",
		"--destination-delivery-group-rate", "30", "--destination-delivery-group-rate-period", "second")
	require.NoError(t, err)

	groups, ok := nestedMap(sentDestination(t, stub)["config"].(map[string]interface{}), "delivery_policy", "groups")
	require.True(t, ok)
	require.NotNil(t, groups["overrides"], "the stored overrides must survive")
}

// TestConnectionUpsertUnknownDestinationNeedsType: with no destination of that
// name there is no type to take, so the command says to pass one, before any
// write.
func TestConnectionUpsertUnknownDestinationNeedsType(t *testing.T) {
	stub, err := runConnectionCommandWithSides(t, nil,
		stubSides{sources: []hookdeck.Source{shopSource()}},
		"gateway", "connection", "upsert", "new-conn",
		"--source-name", "shop-src", "--destination-name", "nope")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--destination-type")
	require.Empty(t, stub.writes())
}

// TestConnectionUpsertExistingConnectionUnknownDestination covers an existing
// connection whose destination is my-api, upserted with --destination-name for
// a destination that does not exist and no --destination-type. Nothing may be
// written in either case.
func TestConnectionUpsertExistingConnectionUnknownDestination(t *testing.T) {
	// Naming the connection's own source makes this the same connection, and
	// the #466 guard refuses a different destination before any lookup. This
	// is unchanged by the destination lookup.
	t.Run("same source", func(t *testing.T) {
		stub, err := runConnectionCommandWithSides(t, storedWithSides(), stubSides{},
			"gateway", "connection", "upsert", "my-conn", "--destination-name", "brand-new-dest")
		require.Error(t, err)
		require.Contains(t, err.Error(), "cannot be changed")
		require.Empty(t, stub.writes())
	})

	// Naming a different source makes the API treat it as a different
	// connection with the same name, so the guard does not apply. The
	// destination type used to fall back to the listed connection's
	// destination type (HTTP here), which needed a URL nobody gave; now the
	// command asks for --destination-type.
	t.Run("different source", func(t *testing.T) {
		stub, err := runConnectionCommandWithSides(t, storedWithSides(),
			stubSides{sources: []hookdeck.Source{shopSource()}},
			"gateway", "connection", "upsert", "my-conn", "--source-name", "shop-src", "--destination-name", "brand-new-dest")
		require.Error(t, err)
		require.Contains(t, err.Error(), "--destination-type")
		require.Empty(t, stub.writes())
	})
}
