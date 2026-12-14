package cmd

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

const webhookNotificationsPath = hookdeck.APIPathPrefix + "/notifications/webhooks"

func echoNotifications(r *http.Request) interface{} {
	return map[string]interface{}{"enabled": true, "topics": []interface{}{"issue.opened"}, "source_id": "src_1"}
}

func TestNotificationWebhookEnableSendsAllThreeFields(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, echoNotifications,
		"notification", "webhook", "enable", "--source-id", "src_1", "--topics", "issue.opened,issue.updated")
	require.NoError(t, err)

	put := findRequest(t, requests, http.MethodPut, webhookNotificationsPath)
	assert.Equal(t, true, put.Body["enabled"])
	assert.Equal(t, []interface{}{"issue.opened", "issue.updated"}, put.Body["topics"])
	assert.Equal(t, "src_1", put.Body["source_id"])
}

// The API requires topics even to disable, and rejects null: an omitted --topics
// must go out as [].
func TestNotificationWebhookDisableSendsEmptyTopics(t *testing.T) {
	requests, err := runGatewayAgainstStub(t, echoNotifications,
		"notification", "webhook", "disable", "--source-id", "src_1")
	require.NoError(t, err)

	put := findRequest(t, requests, http.MethodPut, webhookNotificationsPath)
	assert.Equal(t, false, put.Body["enabled"])
	assert.Equal(t, []interface{}{}, put.Body["topics"], "topics must be [] not null")
	assert.Equal(t, "src_1", put.Body["source_id"])
}

func TestNotificationWebhookRequiresItsFlags(t *testing.T) {
	for name, args := range map[string][]string{
		"enable without topics":    {"notification", "webhook", "enable", "--source-id", "src_1"},
		"enable without source":    {"notification", "webhook", "enable", "--topics", "issue.opened"},
		"disable without source":   {"notification", "webhook", "disable"},
		"enable with empty source": {"notification", "webhook", "enable", "--topics", "issue.opened", "--source-id", ""},
	} {
		t.Run(name, func(t *testing.T) {
			requests, err := runGatewayAgainstStub(t, echoNotifications, args...)
			require.Error(t, err)
			assert.Empty(t, requests)
		})
	}
}

func TestNotificationWebhookJSONOutput(t *testing.T) {
	out := captureStdout(t, func() {
		_, err := runGatewayAgainstStub(t, echoNotifications,
			"notification", "webhook", "enable", "--source-id", "src_1", "--topics", "issue.opened", "--output", "json")
		require.NoError(t, err)
	})
	assert.JSONEq(t, `{"enabled":true,"topics":["issue.opened"],"source_id":"src_1"}`, out)
}
