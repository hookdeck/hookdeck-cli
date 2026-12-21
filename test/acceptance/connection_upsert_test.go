//go:build connection_upsert

package acceptance

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConnectionUpsertPartialUpdates tests that upsert works with partial config updates
// This addresses the bug where updating only destination config (e.g., --destination-url)
// without providing source/destination name/type fails with 422 error
func TestConnectionUpsertPartialUpdates(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	t.Run("UpsertDestinationURLOnly", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-upsert-url-" + timestamp
		sourceName := "test-upsert-src-" + timestamp
		destName := "test-upsert-dst-" + timestamp
		initialURL := "https://api.example.com/initial"
		updatedURL := "https://api.example.com/updated"

		// Create initial connection
		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "create",
			"--name", connName,
			"--source-type", "WEBHOOK",
			"--source-name", sourceName,
			"--destination-type", "HTTP",
			"--destination-name", destName,
			"--destination-url", initialURL,
		)
		require.NoError(t, err, "Should create connection")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID in creation response")

		// Cleanup
		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		// Verify initial URL
		dest, ok := createResp["destination"].(map[string]interface{})
		require.True(t, ok, "Expected destination object")
		destConfig, ok := dest["config"].(map[string]interface{})
		require.True(t, ok, "Expected destination config")
		assert.Equal(t, initialURL, destConfig["url"], "Initial URL should match")

		t.Logf("Created connection %s with initial URL: %s", connID, initialURL)

		// Update ONLY the destination URL (this is the bug scenario)
		var upsertResp map[string]interface{}
		err = cli.RunJSON(&upsertResp,
			"gateway", "connection", "upsert", connName,
			"--destination-url", updatedURL,
		)
		require.NoError(t, err, "Should upsert connection with only destination-url flag")

		// Verify the URL was updated
		updatedDest, ok := upsertResp["destination"].(map[string]interface{})
		require.True(t, ok, "Expected destination object in upsert response")
		updatedDestConfig, ok := updatedDest["config"].(map[string]interface{})
		require.True(t, ok, "Expected destination config in upsert response")
		assert.Equal(t, updatedURL, updatedDestConfig["url"], "URL should be updated")

		// Verify source was preserved
		updatedSource, ok := upsertResp["source"].(map[string]interface{})
		require.True(t, ok, "Expected source object in upsert response")
		assert.Equal(t, sourceName, updatedSource["name"], "Source should be preserved")

		t.Logf("Successfully updated connection %s URL to: %s", connID, updatedURL)
	})

	t.Run("UpsertDestinationHTTPMethod", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-upsert-method-" + timestamp
		sourceName := "test-upsert-src-" + timestamp
		destName := "test-upsert-dst-" + timestamp

		// Create initial connection (default HTTP method is POST)
		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "create",
			"--name", connName,
			"--source-type", "WEBHOOK",
			"--source-name", sourceName,
			"--destination-type", "HTTP",
			"--destination-name", destName,
			"--destination-url", "https://api.example.com/webhook",
		)
		require.NoError(t, err, "Should create connection")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID")

		// Cleanup
		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		// Update ONLY the HTTP method
		var upsertResp map[string]interface{}
		err = cli.RunJSON(&upsertResp,
			"gateway", "connection", "upsert", connName,
			"--destination-http-method", "PUT",
		)
		require.NoError(t, err, "Should upsert connection with only http-method flag")

		// Verify the method was updated
		updatedDest, ok := upsertResp["destination"].(map[string]interface{})
		require.True(t, ok, "Expected destination object")
		updatedDestConfig, ok := updatedDest["config"].(map[string]interface{})
		require.True(t, ok, "Expected destination config")
		assert.Equal(t, "PUT", updatedDestConfig["http_method"], "HTTP method should be updated")

		t.Logf("Successfully updated connection %s HTTP method to PUT", connID)
	})

	t.Run("UpsertDestinationAuthMethod", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-upsert-auth-" + timestamp
		sourceName := "test-upsert-src-" + timestamp
		destName := "test-upsert-dst-" + timestamp

		// Create initial connection without auth
		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "create",
			"--name", connName,
			"--source-type", "WEBHOOK",
			"--source-name", sourceName,
			"--destination-type", "HTTP",
			"--destination-name", destName,
			"--destination-url", "https://api.example.com/webhook",
		)
		require.NoError(t, err, "Should create connection")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID")

		// Cleanup
		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		// Update ONLY the auth method
		var upsertResp map[string]interface{}
		err = cli.RunJSON(&upsertResp,
			"gateway", "connection", "upsert", connName,
			"--destination-auth-method", "bearer",
			"--destination-bearer-token", "test_token_123",
		)
		require.NoError(t, err, "Should upsert connection with only auth-method flags")

		// Verify auth was updated
		updatedDest, ok := upsertResp["destination"].(map[string]interface{})
		require.True(t, ok, "Expected destination object")
		updatedDestConfig, ok := updatedDest["config"].(map[string]interface{})
		require.True(t, ok, "Expected destination config")

		assert.Equal(t, "BEARER_TOKEN", updatedDestConfig["auth_type"], "Auth type should be BEARER_TOKEN")

		t.Logf("Successfully updated connection %s auth method to bearer", connID)
	})

	t.Run("UpsertSourceConfigFields", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-upsert-src-config-" + timestamp
		sourceName := "test-upsert-src-" + timestamp
		destName := "test-upsert-dst-" + timestamp

		// Create initial connection
		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "create",
			"--name", connName,
			"--source-type", "WEBHOOK",
			"--source-name", sourceName,
			"--destination-type", "CLI",
			"--destination-name", destName,
			"--destination-cli-path", "/webhooks",
		)
		require.NoError(t, err, "Should create connection")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID")

		// Cleanup
		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		// Update ONLY source config fields
		var upsertResp map[string]interface{}
		err = cli.RunJSON(&upsertResp,
			"gateway", "connection", "upsert", connName,
			"--source-allowed-http-methods", "POST,PUT",
			"--source-custom-response-content-type", "json",
			"--source-custom-response-body", `{"status":"ok"}`,
		)
		require.NoError(t, err, "Should upsert connection with only source config flags")

		// Verify source config was updated
		updatedSource, ok := upsertResp["source"].(map[string]interface{})
		require.True(t, ok, "Expected source object")
		updatedSourceConfig, ok := updatedSource["config"].(map[string]interface{})
		require.True(t, ok, "Expected source config")

		if allowedMethods, ok := updatedSourceConfig["allowed_http_methods"].([]interface{}); ok {
			assert.Len(t, allowedMethods, 2, "Should have 2 allowed HTTP methods")
		}

		t.Logf("Successfully updated connection %s source config", connID)
	})

	// Regression test for https://github.com/hookdeck/hookdeck-cli/issues/209 Bug 1:
	// Upserting with only rule flags on a connection with destination auth should NOT
	// send auth_type without credentials.
	t.Run("UpsertRulesOnlyPreservesDestinationAuth", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-upsert-rules-auth-" + timestamp
		sourceName := "test-upsert-src-ra-" + timestamp
		destName := "test-upsert-dst-ra-" + timestamp

		// Create a connection WITH destination authentication (bearer token)
		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "create",
			"--name", connName,
			"--source-type", "WEBHOOK",
			"--source-name", sourceName,
			"--destination-type", "HTTP",
			"--destination-name", destName,
			"--destination-url", "https://api.example.com/webhook",
			"--destination-auth-method", "bearer",
			"--destination-bearer-token", "test_secret_token_123",
		)
		require.NoError(t, err, "Should create connection with bearer auth")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID")

		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		// Verify auth was set
		dest, ok := createResp["destination"].(map[string]interface{})
		require.True(t, ok, "Expected destination object")
		destConfig, ok := dest["config"].(map[string]interface{})
		require.True(t, ok, "Expected destination config")
		assert.Equal(t, "BEARER_TOKEN", destConfig["auth_type"], "Auth type should be BEARER_TOKEN after creation")

		// Upsert with ONLY rule flags (no source/destination flags)
		var upsertResp map[string]interface{}
		err = cli.RunJSON(&upsertResp,
			"gateway", "connection", "upsert", connName,
			"--rule-retry-strategy", "linear",
			"--rule-retry-count", "3",
			"--rule-retry-interval", "5000",
		)
		require.NoError(t, err, "Should upsert with only rule flags without auth_type error")

		// Verify rules were applied
		rules, ok := upsertResp["rules"].([]interface{})
		require.True(t, ok, "Expected rules array")

		foundRetry := false
		for _, r := range rules {
			rule, ok := r.(map[string]interface{})
			if ok && rule["type"] == "retry" {
				foundRetry = true
				assert.Equal(t, "linear", rule["strategy"])
				break
			}
		}
		assert.True(t, foundRetry, "Should have a retry rule")

		// Verify auth was preserved
		upsertDest, ok := upsertResp["destination"].(map[string]interface{})
		require.True(t, ok, "Expected destination in upsert response")
		upsertDestConfig, ok := upsertDest["config"].(map[string]interface{})
		require.True(t, ok, "Expected destination config in upsert response")
		assert.Equal(t, "BEARER_TOKEN", upsertDestConfig["auth_type"], "Auth type should still be BEARER_TOKEN")

		t.Logf("Successfully upserted connection %s with only rule flags, auth preserved", connID)
	})

	// Regression test for https://github.com/hookdeck/hookdeck-cli/issues/209 Bug 2:
	// Upserting with --source-name alone (without --source-type) should work for
	// existing connections (the existing type is preserved).
	t.Run("UpsertSourceNameWithoutTypeOnExistingConnection", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-upsert-srconly-" + timestamp
		sourceName := "test-upsert-src-so-" + timestamp
		destName := "test-upsert-dst-so-" + timestamp
		newSourceName := "test-upsert-newsrc-" + timestamp

		// Create a connection first
		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "create",
			"--name", connName,
			"--source-type", "WEBHOOK",
			"--source-name", sourceName,
			"--destination-type", "HTTP",
			"--destination-name", destName,
			"--destination-url", "https://api.example.com/webhook",
		)
		require.NoError(t, err, "Should create connection")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID")

		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		// Upsert with --source-name only (no --source-type)
		// Previously this failed with "both --source-name and --source-type are required"
		var upsertResp map[string]interface{}
		err = cli.RunJSON(&upsertResp,
			"gateway", "connection", "upsert", connName,
			"--source-name", newSourceName,
		)
		require.NoError(t, err, "Should upsert with --source-name only on existing connection")

		// Verify the source was updated
		upsertSource, ok := upsertResp["source"].(map[string]interface{})
		require.True(t, ok, "Expected source in upsert response")
		assert.Equal(t, newSourceName, upsertSource["name"], "Source name should be updated")

		t.Logf("Successfully upserted connection %s with source-name only", connID)
	})

	// An inline source (name + type + auth) with no destination flags used to
	// skip the connection lookup, so the PUT carried no destination and the API
	// answered 422 "value must contain at least one of [destination_id, destination]".
	t.Run("UpsertInlineSourceWithoutDestinationFlagsKeepsDestination", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-upsert-srcinline-" + timestamp
		sourceName := "test-upsert-src-si-" + timestamp
		destName := "test-upsert-dst-si-" + timestamp
		destURL := "https://api.example.com/webhook"

		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "create",
			"--name", connName,
			"--source-type", "WEBHOOK",
			"--source-name", sourceName,
			"--destination-type", "HTTP",
			"--destination-name", destName,
			"--destination-url", destURL,
		)
		require.NoError(t, err, "Should create connection")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID")

		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		createDest, ok := createResp["destination"].(map[string]interface{})
		require.True(t, ok, "Expected destination in create response")
		destID, ok := createDest["id"].(string)
		require.True(t, ok && destID != "", "Expected destination ID")

		var upsertResp map[string]interface{}
		err = cli.RunJSON(&upsertResp,
			"gateway", "connection", "upsert", connName,
			"--source-name", sourceName,
			"--source-type", "WEBHOOK",
			"--source-hmac-secret", "s3cret",
		)
		require.NoError(t, err, "Should upsert an inline source without destination flags")

		upsertDest, ok := upsertResp["destination"].(map[string]interface{})
		require.True(t, ok, "Expected destination in upsert response")
		assert.Equal(t, destID, upsertDest["id"], "Destination should be the stored one")
		upsertDestConfig, ok := upsertDest["config"].(map[string]interface{})
		require.True(t, ok, "Expected destination config in upsert response")
		assert.Equal(t, destURL, upsertDestConfig["url"], "Destination URL should be unchanged")

		upsertSource, ok := upsertResp["source"].(map[string]interface{})
		require.True(t, ok, "Expected source in upsert response")
		assert.Equal(t, sourceName, upsertSource["name"], "Source name should be unchanged")
	})

	// Regression test for https://github.com/hookdeck/hookdeck-cli/issues/192:
	// --rule-filter-headers should store JSON as a parsed object with exact values preserved.
	t.Run("FilterHeadersJSONExactValues", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-filter-headers-" + timestamp
		sourceName := "test-filter-src-" + timestamp
		destName := "test-filter-dst-" + timestamp

		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "upsert", connName,
			"--source-name", sourceName,
			"--source-type", "WEBHOOK",
			"--destination-name", destName,
			"--destination-type", "HTTP",
			"--destination-url", "https://example.com/webhook",
			"--rule-filter-headers", `{"x-shopify-topic":{"$startsWith":"order/"},"content-type":"application/json"}`,
		)
		require.NoError(t, err, "Should create connection with --rule-filter-headers JSON")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID in response")

		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		source, ok := createResp["source"].(map[string]interface{})
		require.True(t, ok, "Expected source object in response")
		assert.Equal(t, sourceName, source["name"], "Source name should match")

		dest, ok := createResp["destination"].(map[string]interface{})
		require.True(t, ok, "Expected destination object in response")
		assert.Equal(t, destName, dest["name"], "Destination name should match")

		rules, ok := createResp["rules"].([]interface{})
		require.True(t, ok, "Expected rules array in response")

		foundFilter := false
		for _, r := range rules {
			rule, ok := r.(map[string]interface{})
			if !ok || rule["type"] != "filter" {
				continue
			}
			foundFilter = true

			headersMap, isMap := rule["headers"].(map[string]interface{})
			require.True(t, isMap,
				"headers should be a JSON object, got %T: %v", rule["headers"], rule["headers"])

			// Verify exact nested values
			topicVal, ok := headersMap["x-shopify-topic"].(map[string]interface{})
			require.True(t, ok, "x-shopify-topic should be a nested object, got %T", headersMap["x-shopify-topic"])
			assert.Equal(t, "order/", topicVal["$startsWith"],
				"$startsWith value should be exactly 'order/'")

			assert.Equal(t, "application/json", headersMap["content-type"],
				"content-type value should be exactly 'application/json'")
			break
		}
		assert.True(t, foundFilter, "Should have a filter rule")
	})

	// --rule-filter-body should store JSON as a parsed object with exact values preserved.
	t.Run("FilterBodyJSONExactValues", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-filter-body-" + timestamp
		sourceName := "test-filter-body-src-" + timestamp
		destName := "test-filter-body-dst-" + timestamp

		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "upsert", connName,
			"--source-name", sourceName,
			"--source-type", "WEBHOOK",
			"--destination-name", destName,
			"--destination-type", "HTTP",
			"--destination-url", "https://example.com/webhook",
			"--rule-filter-body", `{"event_type":"payment","amount":{"$gte":100}}`,
		)
		require.NoError(t, err, "Should create connection with --rule-filter-body JSON")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID in response")

		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		rules, ok := createResp["rules"].([]interface{})
		require.True(t, ok, "Expected rules array in response")

		foundFilter := false
		for _, r := range rules {
			rule, ok := r.(map[string]interface{})
			if !ok || rule["type"] != "filter" {
				continue
			}
			foundFilter = true

			bodyMap, isMap := rule["body"].(map[string]interface{})
			require.True(t, isMap, "body should be a JSON object, got %T: %v", rule["body"], rule["body"])

			assert.Equal(t, "payment", bodyMap["event_type"],
				"event_type should be exactly 'payment'")

			amountMap, ok := bodyMap["amount"].(map[string]interface{})
			require.True(t, ok, "amount should be a nested object, got %T", bodyMap["amount"])
			assert.Equal(t, float64(100), amountMap["$gte"],
				"$gte value should be exactly 100")
			break
		}
		assert.True(t, foundFilter, "Should have a filter rule")
	})

	// --rule-filter-query should store JSON as a parsed object with exact values preserved.
	t.Run("FilterQueryJSONExactValues", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-filter-query-" + timestamp
		sourceName := "test-filter-query-src-" + timestamp
		destName := "test-filter-query-dst-" + timestamp

		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "upsert", connName,
			"--source-name", sourceName,
			"--source-type", "WEBHOOK",
			"--destination-name", destName,
			"--destination-type", "HTTP",
			"--destination-url", "https://example.com/webhook",
			"--rule-filter-query", `{"status":"active","page":{"$gte":1}}`,
		)
		require.NoError(t, err, "Should create connection with --rule-filter-query JSON")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID in response")

		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		rules, ok := createResp["rules"].([]interface{})
		require.True(t, ok, "Expected rules array in response")

		foundFilter := false
		for _, r := range rules {
			rule, ok := r.(map[string]interface{})
			if !ok || rule["type"] != "filter" {
				continue
			}
			foundFilter = true

			queryMap, isMap := rule["query"].(map[string]interface{})
			require.True(t, isMap, "query should be a JSON object, got %T: %v", rule["query"], rule["query"])

			assert.Equal(t, "active", queryMap["status"],
				"status should be exactly 'active'")

			pageMap, ok := queryMap["page"].(map[string]interface{})
			require.True(t, ok, "page should be a nested object, got %T", queryMap["page"])
			assert.Equal(t, float64(1), pageMap["$gte"],
				"$gte value should be exactly 1")
			break
		}
		assert.True(t, foundFilter, "Should have a filter rule")
	})

	// --rule-filter-path should store JSON as a parsed object with exact values preserved.
	t.Run("FilterPathJSONExactValues", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-filter-path-" + timestamp
		sourceName := "test-filter-path-src-" + timestamp
		destName := "test-filter-path-dst-" + timestamp

		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "upsert", connName,
			"--source-name", sourceName,
			"--source-type", "WEBHOOK",
			"--destination-name", destName,
			"--destination-type", "HTTP",
			"--destination-url", "https://example.com/webhook",
			"--rule-filter-path", `{"$contains":"/webhooks/"}`,
		)
		require.NoError(t, err, "Should create connection with --rule-filter-path JSON")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID in response")

		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		rules, ok := createResp["rules"].([]interface{})
		require.True(t, ok, "Expected rules array in response")

		foundFilter := false
		for _, r := range rules {
			rule, ok := r.(map[string]interface{})
			if !ok || rule["type"] != "filter" {
				continue
			}
			foundFilter = true

			pathMap, isMap := rule["path"].(map[string]interface{})
			require.True(t, isMap, "path should be a JSON object, got %T: %v", rule["path"], rule["path"])

			assert.Equal(t, "/webhooks/", pathMap["$contains"],
				"$contains value should be exactly '/webhooks/'")
			break
		}
		assert.True(t, foundFilter, "Should have a filter rule")
	})

	// All four filter flags combined should produce a single filter rule with exact values.
	t.Run("AllFilterFlagsCombinedExactValues", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-filter-all-" + timestamp
		sourceName := "test-filter-all-src-" + timestamp
		destName := "test-filter-all-dst-" + timestamp

		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "upsert", connName,
			"--source-name", sourceName,
			"--source-type", "WEBHOOK",
			"--destination-name", destName,
			"--destination-type", "HTTP",
			"--destination-url", "https://example.com/webhook",
			"--rule-filter-headers", `{"content-type":"application/json"}`,
			"--rule-filter-body", `{"action":"created"}`,
			"--rule-filter-query", `{"verbose":"true"}`,
			"--rule-filter-path", `{"$startsWith":"/api/v1"}`,
		)
		require.NoError(t, err, "Should create connection with all four filter flags")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID in response")

		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		rules, ok := createResp["rules"].([]interface{})
		require.True(t, ok, "Expected rules array in response")

		foundFilter := false
		for _, r := range rules {
			rule, ok := r.(map[string]interface{})
			if !ok || rule["type"] != "filter" {
				continue
			}
			foundFilter = true

			// Verify headers
			headersMap, ok := rule["headers"].(map[string]interface{})
			require.True(t, ok, "headers should be a JSON object, got %T", rule["headers"])
			assert.Equal(t, "application/json", headersMap["content-type"])

			// Verify body
			bodyMap, ok := rule["body"].(map[string]interface{})
			require.True(t, ok, "body should be a JSON object, got %T", rule["body"])
			assert.Equal(t, "created", bodyMap["action"])

			// Verify query
			queryMap, ok := rule["query"].(map[string]interface{})
			require.True(t, ok, "query should be a JSON object, got %T", rule["query"])
			assert.Equal(t, "true", queryMap["verbose"])

			// Verify path
			pathMap, ok := rule["path"].(map[string]interface{})
			require.True(t, ok, "path should be a JSON object, got %T", rule["path"])
			assert.Equal(t, "/api/v1", pathMap["$startsWith"])
			break
		}
		assert.True(t, foundFilter, "Should have a filter rule")
	})

	// Verify retry status codes are returned as integer array with exact values.
	t.Run("RetryStatusCodesExactValues", func(t *testing.T) {
		if testing.Short() {
			t.Skip("Skipping acceptance test in short mode")
		}

		cli := NewCLIRunner(t)
		timestamp := generateTimestamp()

		connName := "test-retry-codes-" + timestamp
		sourceName := "test-retry-codes-src-" + timestamp
		destName := "test-retry-codes-dst-" + timestamp

		var createResp map[string]interface{}
		err := cli.RunJSON(&createResp,
			"gateway", "connection", "upsert", connName,
			"--source-name", sourceName,
			"--source-type", "WEBHOOK",
			"--destination-name", destName,
			"--destination-type", "HTTP",
			"--destination-url", "https://example.com/webhook",
			"--rule-retry-strategy", "linear",
			"--rule-retry-count", "5",
			"--rule-retry-interval", "10000",
			"--rule-retry-response-status-codes", "500,502,503,504",
		)
		require.NoError(t, err, "Should create connection with retry status codes")

		connID, ok := createResp["id"].(string)
		require.True(t, ok && connID != "", "Expected connection ID in response")

		t.Cleanup(func() {
			deleteConnection(t, cli, connID)
		})

		rules, ok := createResp["rules"].([]interface{})
		require.True(t, ok, "Expected rules array in response")

		foundRetry := false
		for _, r := range rules {
			rule, ok := r.(map[string]interface{})
			if !ok || rule["type"] != "retry" {
				continue
			}
			foundRetry = true

			assert.Equal(t, "linear", rule["strategy"], "strategy should be 'linear'")
			assert.Equal(t, float64(5), rule["count"], "count should be 5")
			assert.Equal(t, float64(10000), rule["interval"], "interval should be 10000")

			statusCodes, ok := rule["response_status_codes"]
			require.True(t, ok, "response_status_codes should be present")
			assertResponseStatusCodesMatch(t, statusCodes, "500", "502", "503", "504")
			break
		}
		assert.True(t, foundRetry, "Should have a retry rule")
	})
}

// TestConnectionUpsertRuleOrderFollowsFlags verifies that upsert stores filter and
// transform rules in flag order on create, and keeps that order when upserted again.
func TestConnectionUpsertRuleOrderFollowsFlags(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	timestamp := generateTimestamp()
	connName := "test-upsert-order-" + timestamp
	trnName := "test-trn-upsert-order-" + timestamp

	// Registered first so it runs after the connection is deleted
	t.Cleanup(func() {
		deleteTransformation(t, cli, trnName)
	})

	args := []string{
		"gateway", "connection", "upsert", connName,
		"--source-name", "test-upsert-order-src-" + timestamp,
		"--source-type", "WEBHOOK",
		"--destination-name", "test-upsert-order-dst-" + timestamp,
		"--destination-type", "CLI",
		"--destination-cli-path", "/webhooks",
		"--rule-filter-body", `{"type":"payment"}`,
		"--rule-transform-name", trnName,
		"--rule-transform-code", ruleOrderTransformCode,
	}

	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, args...), "Should upsert (create) connection")
	require.NotEmpty(t, conn.ID, "Connection should have an ID")

	t.Cleanup(func() {
		deleteConnection(t, cli, conn.ID)
	})

	assert.Equal(t, []string{"filter", "transform"}, getConnectionRuleTypes(t, cli, conn.ID),
		"Rules should follow flag order on create")

	// Upsert again with the same flags: the order must not change on a second save
	var again Connection
	require.NoError(t, cli.RunJSON(&again, args...), "Should upsert (update) connection")
	assert.Equal(t, conn.ID, again.ID, "Second upsert should update the same connection")
	assert.Equal(t, []string{"filter", "transform"}, getConnectionRuleTypes(t, cli, conn.ID),
		"Rules should follow flag order after a second upsert")
}

// TestConnectionUpsertRejectsEmptySourceWebhookSecret is the connection-side
// regression test for #335. This is the exact command shape that failed in the
// hookdeck/evals benchmark: the provider secret lived in a workspace .env that
// application code read but never exported, so the flag received "".
//
// The CLI accepted it, the agent reported the integration ready, and the source
// rejected every webhook the provider sent.
func TestConnectionUpsertRejectsEmptySourceWebhookSecret(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	timestamp := generateTimestamp()

	t.Run("connection upsert with empty --source-webhook-secret", func(t *testing.T) {
		connName := "test-empty-src-secret-" + timestamp

		stdout, stderr, err := cli.Run(
			"gateway", "connection", "upsert", connName,
			"--source-name", "test-el-"+timestamp,
			"--source-type", "ELEVENLABS",
			"--source-webhook-secret", "",
			"--destination-name", "test-dst-"+timestamp,
			"--destination-type", "CLI",
			"--destination-cli-path", "/webhooks",
		)

		require.Error(t, err,
			"an empty --source-webhook-secret must fail, not create a source that verifies nothing")
		combined := stdout + stderr
		assert.Contains(t, combined, "--source-webhook-secret")
		assert.Contains(t, combined, "set in this shell",
			"the error should name the likely cause: a variable not set in this shell")

		// Nothing may have been created.
		listOutput := cli.RunExpectSuccess("gateway", "connection", "list", "--name", connName)
		assert.NotContains(t, listOutput, connName,
			"no connection should exist after a rejected empty secret")
	})

	t.Run("connection create with empty --source-webhook-secret", func(t *testing.T) {
		connName := "test-empty-create-" + timestamp

		stdout, stderr, err := cli.Run(
			"gateway", "connection", "create",
			"--name", connName,
			"--source-name", "test-el-c-"+timestamp,
			"--source-type", "ELEVENLABS",
			"--source-webhook-secret", "",
			"--destination-name", "test-dst-c-"+timestamp,
			"--destination-type", "CLI",
			"--destination-cli-path", "/webhooks",
		)

		require.Error(t, err, "an empty --source-webhook-secret must fail on create too")
		assert.Contains(t, stdout+stderr, "--source-webhook-secret")
	})
}

// TestConnectionUpsertTransformRuleNameOrID checks that `connection upsert`
// resolves --rule-transform-name as an ID or an exact name, attaching the
// existing transformation by transformation_id instead of creating a new one.
func TestConnectionUpsertTransformRuleNameOrID(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	trnID := createTestTransformation(t, cli)
	t.Cleanup(func() { deleteTransformation(t, cli, trnID) })

	var trn Transformation
	require.NoError(t, cli.RunJSON(&trn, "gateway", "transformation", "get", trnID))
	require.NotEmpty(t, trn.Name, "transformation name")

	existingConnection := func(t *testing.T) Connection {
		t.Helper()
		connID := createTestConnection(t, cli)
		t.Cleanup(func() { deleteConnection(t, cli, connID) })
		var conn Connection
		require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
		require.NotEmpty(t, conn.Name, "connection name")
		return conn
	}

	for _, tc := range []struct{ name, value string }{{"by ID", trnID}, {"by name", trn.Name}} {
		t.Run("attaches existing "+tc.name, func(t *testing.T) {
			conn := existingConnection(t)

			var upserted Connection
			require.NoError(t, cli.RunJSON(&upserted,
				"gateway", "connection", "upsert", conn.Name,
				"--rule-transform-name", tc.value,
			), "Should upsert connection to reference an existing transformation")

			var fetched Connection
			require.NoError(t, cli.RunJSON(&fetched, "gateway", "connection", "get", conn.ID))
			require.Len(t, fetched.Rules, 1, "Connection should have one rule")
			assert.Equal(t, "transform", fetched.Rules[0]["type"])
			assert.Equal(t, trnID, fetched.Rules[0]["transformation_id"],
				"Rule should reference the existing transformation, not a new one")
		})
	}

	for _, value := range []string{"trs_doesnotexist0", "test-trn-missing-" + generateTimestamp()} {
		t.Run("rejects unknown "+value, func(t *testing.T) {
			conn := existingConnection(t)

			stdout, stderr, err := cli.Run("gateway", "connection", "upsert", conn.Name, "--rule-transform-name", value)
			require.Error(t, err, "Unknown transformation without code should fail\nstdout: %s", stdout)
			assert.Contains(t, stderr+stdout, "transformation '"+value+"' not found")
		})
	}
}

// TestConnectionUpsertNewConnectionKeepsNamedSourceType: creating a connection
// with --source-name for an existing STRIPE source and no --source-type sent
// the source inline as WEBHOOK, and the API's upsert by name converted the
// stored source and dropped its verification. Read the source back to prove
// its type and webhook secret survive.
func TestConnectionUpsertNewConnectionKeepsNamedSourceType(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}

	cli := NewCLIRunner(t)
	timestamp := generateTimestamp()
	sourceName := "test-upsert-keep-srctype-" + timestamp
	connName := "test-upsert-keep-srctype-conn-" + timestamp
	destName := "test-upsert-keep-srctype-dst-" + timestamp
	webhookSecret := "whsec_acceptance_keep_named_source"

	var src Source
	err := cli.RunJSON(&src, "gateway", "source", "upsert", sourceName,
		"--type", "STRIPE", "--webhook-secret", webhookSecret)
	require.NoError(t, err)
	require.NotEmpty(t, src.ID)
	t.Cleanup(func() { deleteSource(t, cli, src.ID) })
	require.Equal(t, "STRIPE", src.Type)

	var conn map[string]interface{}
	err = cli.RunJSON(&conn, "gateway", "connection", "upsert", connName,
		"--source-name", sourceName,
		"--destination-name", destName, "--destination-type", "CLI", "--destination-cli-path", "/x")
	require.NoError(t, err)
	connID, _ := conn["id"].(string)
	require.NotEmpty(t, connID)
	t.Cleanup(func() { deleteConnection(t, cli, connID) })
	if dest, ok := conn["destination"].(map[string]interface{}); ok {
		if destID, ok := dest["id"].(string); ok {
			t.Cleanup(func() { deleteDestination(t, cli, destID) })
		}
	}

	connSource, ok := conn["source"].(map[string]interface{})
	require.True(t, ok, "expected source in upsert response")
	assert.Equal(t, src.ID, connSource["id"], "the connection must use the existing source")
	assert.Equal(t, "STRIPE", connSource["type"], "the existing source must keep its type")

	stdout, _, err := cli.Run("gateway", "source", "get", src.ID, "--output", "json", "--include-auth")
	require.NoError(t, err)
	var got map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	assert.Equal(t, "STRIPE", got["type"])
	assert.Contains(t, stdout, webhookSecret, "the existing source must keep its verification")
}
