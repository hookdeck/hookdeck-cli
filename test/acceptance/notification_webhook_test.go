//go:build issue_trigger

package acceptance

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type webhookNotificationsJSON struct {
	Enabled  bool     `json:"enabled"`
	Topics   []string `json:"topics"`
	SourceID string   `json:"source_id"`
}

// Webhook notifications are one project-wide setting, and the API cannot read it
// back: PUT /notifications/webhooks is the only operation. So this test cannot
// record the project's original settings to restore them. What it can do is
// leave the project with notifications disabled, which is what a test project
// should have, and delete the source it created. The API accepts a disabled
// setting whose source no longer exists, so the stored source_id is left
// pointing at that deleted source.
//
// Source deletion is registered before the disable, so the cleanup order is
// disable first (t.Cleanup runs last-in, first-out) and the source goes after.
func TestNotificationWebhookEnableAndDisable(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)

	sourceID := createTestSource(t, cli)
	t.Cleanup(func() { deleteSource(t, cli, sourceID) })
	t.Cleanup(func() {
		stdout, stderr, err := cli.Run("gateway", "notification", "webhook", "disable", "--source-id", sourceID)
		if err != nil {
			t.Logf("Warning: failed to disable webhook notifications: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
		}
	})

	var got webhookNotificationsJSON
	require.NoError(t, cli.RunJSON(&got, "gateway", "notification", "webhook", "enable",
		"--source-id", sourceID, "--topics", "issue.opened,issue.updated"))
	assert.True(t, got.Enabled)
	assert.Equal(t, sourceID, got.SourceID)
	assert.Equal(t, []string{"issue.opened", "issue.updated"}, got.Topics)

	// Changing the topics is the same command with different flags.
	require.NoError(t, cli.RunJSON(&got, "gateway", "notification", "webhook", "enable",
		"--source-id", sourceID, "--topics", "issue.opened"))
	assert.Equal(t, []string{"issue.opened"}, got.Topics, "the new topics must replace the old")

	stdout := cli.RunExpectSuccess("gateway", "notification", "webhook", "enable", "--source-id", sourceID, "--topics", "issue.updated")
	assert.Contains(t, stdout, "enabled")
	assert.Contains(t, stdout, sourceID)

	require.NoError(t, cli.RunJSON(&got, "gateway", "notification", "webhook", "disable", "--source-id", sourceID))
	assert.False(t, got.Enabled)
	assert.Equal(t, sourceID, got.SourceID)
}

// Negative controls: the API's own refusals reach the user, so a topic or source
// that does not exist is an error and not a quiet success.
func TestNotificationWebhookRefusesBadInput(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping acceptance test in short mode")
	}
	cli := NewCLIRunner(t)

	// A topic the API does not know. A real source is needed so that the topic,
	// not the source, is what fails.
	sourceID := createTestSource(t, cli)
	t.Cleanup(func() { deleteSource(t, cli, sourceID) })
	stdout, stderr, err := cli.Run("gateway", "notification", "webhook", "enable", "--source-id", sourceID, "--topics", "bogus.topic")
	require.Error(t, err)
	assert.Contains(t, stdout+stderr, "topics[0] must be one of")

	// A source that does not exist.
	stdout, stderr, err = cli.Run("gateway", "notification", "webhook", "enable",
		"--source-id", fmt.Sprintf("src_missing%s", generateTimestamp()), "--topics", "issue.opened")
	require.Error(t, err)
	assert.Contains(t, stdout+stderr, "Not Found")
}
