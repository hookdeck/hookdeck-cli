//go:build connection_update

package acceptance

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConnectionUpdateDescription tests updating a connection's description by ID
func TestConnectionUpdateDescription(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)

	connID := createTestConnection(t, cli)
	require.NotEmpty(t, connID, "Connection ID should not be empty")

	t.Cleanup(func() {
		deleteConnection(t, cli, connID)
	})

	// Update description via gateway path
	newDesc := "Updated via connection update test"
	var updated Connection
	err := cli.RunJSON(&updated,
		"gateway", "connection", "update", connID,
		"--description", newDesc,
	)
	require.NoError(t, err, "Should update connection description")
	assert.Equal(t, connID, updated.ID, "Connection ID should match")
	assert.Equal(t, newDesc, updated.Description, "Description should be updated")

	// Verify via GET
	var fetched Connection
	err = cli.RunJSON(&fetched, "gateway", "connection", "get", connID)
	require.NoError(t, err, "Should get updated connection")
	assert.Equal(t, newDesc, fetched.Description, "Description should be persisted")

	t.Logf("Successfully updated connection description: %s", connID)
}

// TestConnectionUpdateRename tests renaming a connection by ID
// This is the key use case for update vs upsert -- upsert uses name as identifier
// so cannot rename, but update uses ID and can change the name
func TestConnectionUpdateRename(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	timestamp := generateTimestamp()

	connName := "test-rename-" + timestamp
	sourceName := "test-rename-src-" + timestamp
	destName := "test-rename-dst-" + timestamp

	// Create connection
	var conn Connection
	err := cli.RunJSON(&conn,
		"gateway", "connection", "create",
		"--name", connName,
		"--source-name", sourceName,
		"--source-type", "WEBHOOK",
		"--destination-name", destName,
		"--destination-type", "CLI",
		"--destination-cli-path", "/webhooks",
	)
	require.NoError(t, err, "Should create connection")
	require.NotEmpty(t, conn.ID, "Connection should have an ID")

	t.Cleanup(func() {
		cli.Run("gateway", "connection", "delete", conn.ID, "--force")
	})

	// Rename via update
	newName := "test-renamed-" + timestamp
	var updated Connection
	err = cli.RunJSON(&updated,
		"gateway", "connection", "update", conn.ID,
		"--name", newName,
	)
	require.NoError(t, err, "Should rename connection")
	assert.Equal(t, conn.ID, updated.ID, "Connection ID should be unchanged")
	assert.Equal(t, newName, updated.Name, "Name should be updated")

	// Verify via GET
	var fetched Connection
	err = cli.RunJSON(&fetched, "gateway", "connection", "get", conn.ID)
	require.NoError(t, err, "Should get renamed connection")
	assert.Equal(t, newName, fetched.Name, "Name should be persisted")

	// Verify source and destination are preserved
	assert.Equal(t, sourceName, fetched.Source.Name, "Source should be preserved after rename")
	assert.Equal(t, destName, fetched.Destination.Name, "Destination should be preserved after rename")

	t.Logf("Successfully renamed connection: %s -> %s", connName, newName)
}

// TestConnectionUpdateRules tests updating rules via the update command
func TestConnectionUpdateRules(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)

	connID := createTestConnection(t, cli)
	require.NotEmpty(t, connID, "Connection ID should not be empty")

	t.Cleanup(func() {
		deleteConnection(t, cli, connID)
	})

	// Add a retry rule via update
	var updated Connection
	err := cli.RunJSON(&updated,
		"gateway", "connection", "update", connID,
		"--rule-retry-strategy", "linear",
		"--rule-retry-count", "3",
		"--rule-retry-interval", "5000",
	)
	require.NoError(t, err, "Should update connection rules")
	assert.Equal(t, connID, updated.ID, "Connection ID should match")
	require.NotEmpty(t, updated.Rules, "Connection should have rules")

	// Verify via GET
	var fetched Connection
	err = cli.RunJSON(&fetched, "gateway", "connection", "get", connID)
	require.NoError(t, err, "Should get updated connection")
	require.NotEmpty(t, fetched.Rules, "Rules should be persisted")

	// Find the retry rule
	foundRetry := false
	for _, rule := range fetched.Rules {
		if rule["type"] == "retry" {
			foundRetry = true
			assert.Equal(t, "linear", rule["strategy"], "Retry strategy should be linear")
			assert.Equal(t, float64(3), rule["count"], "Retry count should be 3")
			assert.Equal(t, float64(5000), rule["interval"], "Retry interval should be 5000")
			break
		}
	}
	assert.True(t, foundRetry, "Should have a retry rule")

	t.Logf("Successfully updated connection rules: %s", connID)
}

// TestConnectionUpdateDeduplicateWindowIsMilliseconds pins the unit of
// --rule-deduplicate-window against the real API. Its help once said seconds:
// 30 was rejected with a 422 whose message names no unit, and 30000 stored a
// 30-second window. Both halves are asserted, so a change to either the API's
// minimum or the CLI's hint shows up here.
func TestConnectionUpdateDeduplicateWindowIsMilliseconds(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	connID := createTestConnection(t, cli)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })

	stdout, stderr, err := cli.Run("gateway", "connection", "update", connID, "--rule-deduplicate-window", "30")
	require.Error(t, err, "a 30 ms window is below the API minimum and should be rejected")
	assert.Contains(t, stdout+stderr, "--rule-deduplicate-window is in milliseconds")
	assert.Contains(t, stdout+stderr, "pass --rule-deduplicate-window 30000")

	cli.RunExpectSuccess("gateway", "connection", "update", connID, "--rule-deduplicate-window", "30000")

	var fetched Connection
	require.NoError(t, cli.RunJSON(&fetched, "gateway", "connection", "get", connID))
	var window interface{}
	for _, rule := range fetched.Rules {
		if rule["type"] == "deduplicate" {
			window = rule["window"]
		}
	}
	assert.Equal(t, float64(30000), window, "the window should be stored exactly as given, in milliseconds")
}

// TestConnectionUpdateRuleOrderFollowsFlags verifies that update stores filter and
// transform rules in flag order, and that saving again does not change that order.
func TestConnectionUpdateRuleOrderFollowsFlags(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	trnName := "test-trn-update-order-" + generateTimestamp()

	// Registered first so it runs after the connection is deleted
	t.Cleanup(func() {
		deleteTransformation(t, cli, trnName)
	})

	connID := createTestConnection(t, cli)
	require.NotEmpty(t, connID, "Connection ID should not be empty")

	t.Cleanup(func() {
		deleteConnection(t, cli, connID)
	})

	update := func(flags ...string) {
		t.Helper()
		var updated Connection
		args := append([]string{"gateway", "connection", "update", connID}, flags...)
		require.NoError(t, cli.RunJSON(&updated, args...), "Should update connection rules")
	}
	transformFlags := []string{"--rule-transform-name", trnName, "--rule-transform-code", ruleOrderTransformCode}
	filterFlags := []string{"--rule-filter-body", `{"type":"payment"}`}

	// Start with transform before filter
	update(append(append([]string{}, transformFlags...), filterFlags...)...)
	assert.Equal(t, []string{"transform", "filter"}, getConnectionRuleTypes(t, cli, connID),
		"Rules should follow flag order")

	// Reorder to filter before transform, then save the same rules again
	for i := 0; i < 2; i++ {
		update(append(append([]string{}, filterFlags...), transformFlags...)...)
		assert.Equal(t, []string{"filter", "transform"}, getConnectionRuleTypes(t, cli, connID),
			"Rules should follow flag order after save %d", i+1)
	}
}

// TestConnectionUpdateNotFound tests error handling when updating a non-existent connection
func TestConnectionUpdateNotFound(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)

	_, _, err := cli.Run("gateway", "connection", "update", "web_nonexistent123",
		"--description", "This should fail",
	)
	require.Error(t, err, "Should fail when connection ID doesn't exist")

	t.Logf("Successfully verified error for non-existent connection update")
}

// TestConnectionUpdateNoChanges tests that update with no flags shows current state
func TestConnectionUpdateNoChanges(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)

	connID := createTestConnection(t, cli)
	require.NotEmpty(t, connID, "Connection ID should not be empty")

	t.Cleanup(func() {
		deleteConnection(t, cli, connID)
	})

	// Update with no flags -- should show current state
	stdout := cli.RunExpectSuccess("gateway", "connection", "update", connID)
	assert.Contains(t, stdout, "No changes specified", "Should indicate no changes")
	assert.Contains(t, stdout, connID, "Should show connection ID")

	t.Logf("Successfully verified no-op update: %s", connID)
}

// TestConnectionUpdateViaRootAlias tests that update works via the root connection alias too
func TestConnectionUpdateViaRootAlias(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)

	connID := createTestConnection(t, cli)
	require.NotEmpty(t, connID, "Connection ID should not be empty")

	t.Cleanup(func() {
		deleteConnection(t, cli, connID)
	})

	// Update via root alias (hookdeck connection update)
	newDesc := "Updated via root alias"
	var updated Connection
	err := cli.RunJSON(&updated,
		"connection", "update", connID,
		"--description", newDesc,
	)
	require.NoError(t, err, "Should update via root connection alias")
	assert.Equal(t, newDesc, updated.Description, "Description should be updated via alias")

	t.Logf("Successfully updated connection via root alias: %s", connID)
}

// TestConnectionUpdateOutputJSON verifies update with --output json returns valid JSON
func TestConnectionUpdateOutputJSON(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)

	connID := createTestConnection(t, cli)
	require.NotEmpty(t, connID, "Connection ID should not be empty")

	t.Cleanup(func() {
		deleteConnection(t, cli, connID)
	})

	var updated Connection
	err := cli.RunJSON(&updated,
		"gateway", "connection", "update", connID,
		"--description", "JSON output test",
		"--output", "json",
	)
	require.NoError(t, err, "Should update with JSON output")
	assert.Equal(t, connID, updated.ID, "Response should contain connection ID")
	assert.Equal(t, "JSON output test", updated.Description, "Description should be in response")

	t.Logf("Connection update --output json verified: %s", connID)
}

// TestConnectionUpdateFilterRule verifies update with a filter rule
func TestConnectionUpdateFilterRule(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)

	connID := createTestConnection(t, cli)
	require.NotEmpty(t, connID, "Connection ID should not be empty")

	t.Cleanup(func() {
		deleteConnection(t, cli, connID)
	})

	filterBody := `{"type":"payment"}`
	var updated Connection
	err := cli.RunJSON(&updated,
		"gateway", "connection", "update", connID,
		"--rule-filter-body", filterBody,
	)
	require.NoError(t, err, "Should update with filter rule")
	require.NotEmpty(t, updated.Rules, "Connection should have rules")

	foundFilter := false
	for _, rule := range updated.Rules {
		if rule["type"] == "filter" {
			foundFilter = true
			assertFilterRuleFieldMatches(t, rule["body"], filterBody, "body")
			break
		}
	}
	assert.True(t, foundFilter, "Should have a filter rule")

	t.Logf("Connection update with filter rule verified: %s", connID)
}

// TestConnectionUpdateDelayRule verifies update with a delay rule
func TestConnectionUpdateDelayRule(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)

	connID := createTestConnection(t, cli)
	require.NotEmpty(t, connID, "Connection ID should not be empty")

	t.Cleanup(func() {
		deleteConnection(t, cli, connID)
	})

	var updated Connection
	err := cli.RunJSON(&updated,
		"gateway", "connection", "update", connID,
		"--rule-delay", "2000",
	)
	require.NoError(t, err, "Should update with delay rule")
	require.NotEmpty(t, updated.Rules, "Connection should have rules")

	foundDelay := false
	for _, rule := range updated.Rules {
		if rule["type"] == "delay" {
			foundDelay = true
			assert.Equal(t, float64(2000), rule["delay"], "Delay should be 2000")
			break
		}
	}
	assert.True(t, foundDelay, "Should have a delay rule")

	t.Logf("Connection update with delay rule verified: %s", connID)
}

// TestConnectionUpdateRetryResponseStatusCodes verifies that
// --rule-retry-response-status-codes is sent as an array to the API.
// Regression test for https://github.com/hookdeck/hookdeck-cli/issues/209 Bug 3.
func TestConnectionUpdateRetryResponseStatusCodes(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)

	connID := createTestConnection(t, cli)
	require.NotEmpty(t, connID, "Connection ID should not be empty")

	t.Cleanup(func() {
		deleteConnection(t, cli, connID)
	})

	// Update with retry rule including response status codes
	var updated Connection
	err := cli.RunJSON(&updated,
		"gateway", "connection", "update", connID,
		"--rule-retry-strategy", "linear",
		"--rule-retry-count", "3",
		"--rule-retry-interval", "5000",
		"--rule-retry-response-status-codes", "500,502,503",
	)
	require.NoError(t, err, "Should update connection with retry response status codes")
	require.NotEmpty(t, updated.Rules, "Connection should have rules")

	// Find the retry rule and verify status codes are an array
	foundRetry := false
	for _, rule := range updated.Rules {
		if rule["type"] == "retry" {
			foundRetry = true

			statusCodes, ok := rule["response_status_codes"]
			require.True(t, ok, "response_status_codes should be present")
			assertResponseStatusCodesMatch(t, statusCodes, "500", "502", "503")
			break
		}
	}
	assert.True(t, foundRetry, "Should have a retry rule")

	t.Logf("Successfully verified retry status codes are sent as array via update: %s", connID)
}

// TestConnectionUpdateWithRulesJSON verifies update with --rules JSON string
func TestConnectionUpdateWithRulesJSON(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)

	connID := createTestConnection(t, cli)
	require.NotEmpty(t, connID, "Connection ID should not be empty")

	t.Cleanup(func() {
		deleteConnection(t, cli, connID)
	})

	rulesJSON := `[{"type":"retry","strategy":"exponential","count":2,"interval":10000}]`
	var updated Connection
	err := cli.RunJSON(&updated,
		"gateway", "connection", "update", connID,
		"--rules", rulesJSON,
	)
	require.NoError(t, err, "Should update with --rules JSON")
	require.Len(t, updated.Rules, 1, "Should have one rule")
	assert.Equal(t, "retry", updated.Rules[0]["type"], "Rule type should be retry")
	assert.Equal(t, "exponential", updated.Rules[0]["strategy"], "Strategy should be exponential")

	t.Logf("Connection update with --rules JSON verified: %s", connID)
}

// TestConnectionUpdateTransformRuleNameOrID checks that `connection update`
// resolves --rule-transform-name as an ID or an exact name, attaching the
// existing transformation by transformation_id instead of creating a new one.
func TestConnectionUpdateTransformRuleNameOrID(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	trnID := createTestTransformation(t, cli)
	t.Cleanup(func() { deleteTransformation(t, cli, trnID) })

	var trn Transformation
	require.NoError(t, cli.RunJSON(&trn, "gateway", "transformation", "get", trnID))
	require.NotEmpty(t, trn.Name, "transformation name")

	assertAttached := func(t *testing.T, connID string) {
		t.Helper()
		var fetched Connection
		require.NoError(t, cli.RunJSON(&fetched, "gateway", "connection", "get", connID))
		require.Len(t, fetched.Rules, 1, "Connection should have one rule")
		assert.Equal(t, "transform", fetched.Rules[0]["type"])
		assert.Equal(t, trnID, fetched.Rules[0]["transformation_id"],
			"Rule should reference the existing transformation, not a new one")
	}

	for _, tc := range []struct{ name, value string }{{"by ID", trnID}, {"by name", trn.Name}} {
		t.Run("attaches existing "+tc.name, func(t *testing.T) {
			connID := createTestConnection(t, cli)
			t.Cleanup(func() { deleteConnection(t, cli, connID) })

			var updated Connection
			require.NoError(t, cli.RunJSON(&updated,
				"gateway", "connection", "update", connID,
				"--rule-transform-name", tc.value,
			), "Should update connection to reference an existing transformation")
			assertAttached(t, connID)
		})
	}

	t.Run("code with an ID updates that transformation", func(t *testing.T) {
		connID := createTestConnection(t, cli)
		t.Cleanup(func() { deleteConnection(t, cli, connID) })

		newCode := `addHandler("transform", (request, context) => { request.headers["x-updated"] = "1"; return request; });`
		var updated Connection
		require.NoError(t, cli.RunJSON(&updated,
			"gateway", "connection", "update", connID,
			"--rule-transform-name", trnID,
			"--rule-transform-code", newCode,
		), "Should update connection with an existing transformation ID and new code")
		assertAttached(t, connID)

		var after Transformation
		require.NoError(t, cli.RunJSON(&after, "gateway", "transformation", "get", trnID))
		assert.Equal(t, newCode, after.Code, "The referenced transformation's code should be replaced")
		assert.Equal(t, trn.Name, after.Name, "The ID must not be sent as a new name")
	})

	for _, value := range []string{"trs_doesnotexist0", "test-trn-missing-" + generateTimestamp()} {
		t.Run("rejects unknown "+value, func(t *testing.T) {
			connID := createTestConnection(t, cli)
			t.Cleanup(func() { deleteConnection(t, cli, connID) })

			stdout, stderr, err := cli.Run("gateway", "connection", "update", connID, "--rule-transform-name", value)
			require.Error(t, err, "Unknown transformation without code should fail\nstdout: %s", stdout)
			assert.Contains(t, stderr+stdout, "transformation '"+value+"' not found")
		})
	}
}
