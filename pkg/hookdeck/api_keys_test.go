package hookdeck

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testKeySecret = "hd_live_SECRET_must_not_be_logged"

type recordedRequest struct {
	method, path, team string
	body               map[string]interface{}
}

func apiKeyServer(t *testing.T, got *[]recordedRequest) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rec := recordedRequest{method: r.Method, path: r.URL.Path, team: r.Header.Get("X-Hookdeck-Team-ID")}
		if len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, &rec.body))
		}
		*got = append(*got, rec)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/api-keys"):
			_, _ = w.Write([]byte(`[{"id":"apk_1","label":"ci","team_id":null,"scopes":["*"],"key_fingerprint":"abc"},{"id":"apk_2","label":"app","team_id":"tm_1","key":"` + testKeySecret + `","scopes":["gateway.events.read"]}]`))
		case r.Method == http.MethodDelete:
			_, _ = w.Write([]byte(`{"id":"apk_1"}`))
		default:
			_, _ = w.Write([]byte(`{"id":"apk_1","label":"ci","team_id":null,"key":"` + testKeySecret + `","scopes":["*"],"grants":{"tm_1":{"scopes":["*"]}}}`))
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

// Every API key route is an organization route: a project header would scope
// the request to one project, which these routes refuse.
func TestAPIKeyRequests_shapes(t *testing.T) {
	var got []recordedRequest
	ts := apiKeyServer(t, &got)
	base, _ := url.Parse(ts.URL)
	client := &Client{BaseURL: base, APIKey: "hk_test_key_123456789", ProjectID: "tm_selected"}
	ctx := context.Background()

	keys, err := client.ListAPIKeys(ctx)
	require.NoError(t, err)
	require.Len(t, keys, 2)
	assert.Equal(t, "organization", keys[0].Type())
	assert.Equal(t, "project", keys[1].Type())

	created, err := client.CreateAPIKey(ctx, APIKeyCreateRequest{Label: "ci", Type: "organization", Scopes: []string{"*"}, Grants: map[string]bool{"tm_1": true}})
	require.NoError(t, err)
	assert.Equal(t, testKeySecret, created.Key, "create returns the secret")
	assert.Equal(t, []string{"*"}, created.Grants["tm_1"].Scopes)

	empty := map[string]bool{}
	_, err = client.UpdateAPIKey(ctx, "apk_1", APIKeyUpdateRequest{Grants: &empty})
	require.NoError(t, err)
	_, err = client.RollAPIKey(ctx, "apk_1", APIKeyRollRequest{DelaySec: 0})
	require.NoError(t, err)
	require.NoError(t, client.DeleteAPIKey(ctx, "apk_1"))

	require.Len(t, got, 5)
	for _, r := range got {
		assert.Empty(t, r.team, "%s %s must not name a project", r.method, r.path)
	}
	assert.Equal(t, APIPathPrefix+"/organizations/current/api-keys", got[0].path)
	assert.Equal(t, map[string]interface{}{"label": "ci", "type": "organization", "scopes": []interface{}{"*"}, "grants": map[string]interface{}{"tm_1": true}}, got[1].body)
	assert.NotContains(t, got[1].body, "team_id", "an organization key must not send team_id; the API refuses it")
	assert.Equal(t, "PUT", got[2].method)
	assert.Equal(t, map[string]interface{}{"grants": map[string]interface{}{}}, got[2].body, "{} removes the project limit, so it must be sent, not omitted")
	assert.Equal(t, APIPathPrefix+"/organizations/current/api-keys/apk_1/roll", got[3].path)
	assert.Equal(t, map[string]interface{}{"delay_sec": float64(0)}, got[3].body, "delay_sec 0 must be sent: the API requires it")
	assert.Equal(t, "DELETE", got[4].method)
}

// --log-level debug logs every request and response. The secret that create
// and roll return, and that the list returns for project keys, must not reach
// that log: it is often pasted into issues.
func TestAPIKeyResponses_secretNotInDebugLog(t *testing.T) {
	var got []recordedRequest
	ts := apiKeyServer(t, &got)
	base, _ := url.Parse(ts.URL)

	var logs bytes.Buffer
	oldOut, oldLevel := log.StandardLogger().Out, log.GetLevel()
	log.SetOutput(&logs)
	log.SetLevel(log.DebugLevel)
	t.Cleanup(func() {
		log.SetOutput(oldOut)
		log.SetLevel(oldLevel)
	})

	client := &Client{BaseURL: base, APIKey: "hk_test_key_123456789", Verbose: true}
	ctx := context.Background()
	created, err := client.CreateAPIKey(ctx, APIKeyCreateRequest{Label: "ci", Type: "organization"})
	require.NoError(t, err)
	rolled, err := client.RollAPIKey(ctx, "apk_1", APIKeyRollRequest{DelaySec: 3600})
	require.NoError(t, err)
	listed, err := client.ListAPIKeys(ctx)
	require.NoError(t, err)

	// The caller still gets the secret; only the log is redacted.
	assert.Equal(t, testKeySecret, created.Key)
	assert.Equal(t, testKeySecret, rolled.Key)
	assert.Equal(t, testKeySecret, listed[1].Key)

	out := logs.String()
	require.Contains(t, out, "Received response", "debug logging must be on, or this test proves nothing")
	assert.NotContains(t, out, testKeySecret)
	assert.Contains(t, out, "[redacted]")
}
