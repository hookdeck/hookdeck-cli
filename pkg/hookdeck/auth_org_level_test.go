package hookdeck

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// orgAPIKeyServer answers GET /cli-auth/api-key as the API does for an
// organization API key: the organization alone without X-Hookdeck-Team-ID, the project
// with it, and 401 for a project the key can't reach. GET /cli-auth/validate,
// which accepts CLI keys only, answers 401, so a request sent there fails.
func orgAPIKeyServer(t *testing.T, reachable string, teamHeaders *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != APIPathPrefix+"/cli-auth/api-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"status":401,"message":"Unauthorized"}`))
			return
		}
		team := r.Header.Get("X-Hookdeck-Team-ID")
		*teamHeaders = append(*teamHeaders, team)
		body := map[string]any{
			"organization_id":   "org_1",
			"organization_name": "Acme",
			"user_name":         "ci-runner",
			"team_id":           nil,
			"team_name_no_org":  nil,
			"client_id":         nil,
			"api_key_id":        "apk_1",
			"org_level":         true,
			"mcp_events":        false,
		}
		switch team {
		case "":
		case reachable:
			body["team_id"] = reachable
			body["team_name_no_org"] = "Staging"
			body["team_type"] = "outpost"
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"status":401,"message":"Unauthorized"}`))
			return
		}
		require.NoError(t, json.NewEncoder(w).Encode(body))
	}))
}

func orgKeyClient(t *testing.T, ts *httptest.Server, projectID string) *Client {
	t.Helper()
	base, err := url.Parse(ts.URL)
	require.NoError(t, err)
	return &Client{BaseURL: base, APIKey: "hk_test_org_api_key", OrgAPIKey: true, ProjectID: projectID}
}

func TestValidateAPIKey_OrgAPIKeyNeverSendsProject(t *testing.T) {
	var headers []string
	ts := orgAPIKeyServer(t, "tm_ok", &headers)
	defer ts.Close()

	response, err := orgKeyClient(t, ts, "tm_stale").ValidateAPIKey()
	require.NoError(t, err)
	assert.True(t, response.OrgLevel)
	assert.Equal(t, "apk_1", response.APIKeyID)
	assert.Empty(t, response.ProjectID)
	assert.Equal(t, []string{""}, headers, "plain validate describes the key alone, so a stale project can't fail it")
}

func TestValidateAPIKeyForProject_OrgAPIKeyAsksAgainWithProject(t *testing.T) {
	var headers []string
	ts := orgAPIKeyServer(t, "tm_ok", &headers)
	defer ts.Close()

	response, err := orgKeyClient(t, ts, "tm_ok").ValidateAPIKeyForProject(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"", "tm_ok"}, headers)
	assert.Equal(t, "tm_ok", response.ProjectID)
	assert.Equal(t, "outpost", response.ProjectType)
	assert.True(t, response.OrgLevel)
}

func TestValidateAPIKeyForProject_UnreachableProjectNamesIt(t *testing.T) {
	var headers []string
	ts := orgAPIKeyServer(t, "tm_ok", &headers)
	defer ts.Close()

	_, err := orgKeyClient(t, ts, "tm_gone").ValidateAPIKeyForProject(context.Background())
	require.Error(t, err)
	var unreachable *ProjectUnreachableError
	require.ErrorAs(t, err, &unreachable)
	assert.Contains(t, err.Error(), "tm_gone")
	assert.Contains(t, err.Error(), "hookdeck project use")
}

func TestValidateAPIKeyForProject_OneRequestWhenNotNeeded(t *testing.T) {
	t.Run("organization key with no project selected", func(t *testing.T) {
		var headers []string
		ts := orgAPIKeyServer(t, "tm_ok", &headers)
		defer ts.Close()
		response, err := orgKeyClient(t, ts, "").ValidateAPIKeyForProject(context.Background())
		require.NoError(t, err)
		assert.Len(t, headers, 1)
		assert.Empty(t, response.ProjectID)
	})
	t.Run("project-bound CLI key", func(t *testing.T) {
		hits := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits++
			_, _ = w.Write([]byte(`{"team_id":"tm_bound","team_type":"gateway","organization_name":"Acme"}`))
		}))
		defer ts.Close()
		base, _ := url.Parse(ts.URL)
		client := &Client{BaseURL: base, APIKey: "hk_test_bound_key_1234", ProjectID: "tm_bound"}
		response, err := client.ValidateAPIKeyForProject(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 1, hits)
		assert.Equal(t, "tm_bound", response.ProjectID)
	})
}

// GET /cli-auth/validate refuses anything but a CLI key, and GET /cli-auth/api-key
// anything but an API key, so the path has to follow the key type.
func TestValidate_PathFollowsKeyType(t *testing.T) {
	var paths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path+" team="+r.Header.Get("X-Hookdeck-Team-ID"))
		_, _ = w.Write([]byte(`{"organization_name":"Acme"}`))
	}))
	defer ts.Close()
	base, _ := url.Parse(ts.URL)

	cliKey := &Client{BaseURL: base, APIKey: "hk_test_cli_key_1234", ProjectID: "tm_1"}
	_, err := cliKey.ValidateAPIKey()
	require.NoError(t, err)

	orgKey := &Client{BaseURL: base, APIKey: "hk_test_org_api_key", OrgAPIKey: true, ProjectID: "tm_1"}
	_, err = orgKey.ValidateAPIKey()
	require.NoError(t, err)

	// InspectAPIKey is for a key of unknown type, before anything is saved.
	_, err = cliKey.InspectAPIKey(context.Background())
	require.NoError(t, err)

	assert.Equal(t, []string{
		APIPathPrefix + "/cli-auth/validate team=",
		APIPathPrefix + "/cli-auth/api-key team=",
		APIPathPrefix + "/cli-auth/api-key team=",
	}, paths)
	assert.False(t, cliKey.OrgAPIKey, "InspectAPIKey must not change the client it was called on")
}

// The copies the client makes for one request must keep the key type, or an
// account-level call with an organization key would be validated as a CLI key.
func TestClientCopiesKeepOrgAPIKey(t *testing.T) {
	c := &Client{APIKey: "k", OrgAPIKey: true, ProjectID: "tm_1"}
	assert.True(t, c.withoutProjectScope().OrgAPIKey)
	assert.True(t, c.WithTelemetry(nil).OrgAPIKey)
}

func TestIsProjectRequiredError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"PROJECT_REQUIRED","status":401,"message":"This organization API key requires a project: send the X-Hookdeck-Team-ID header, or run ` + "`hookdeck project use`" + `"}`))
	}))
	defer ts.Close()
	base, _ := url.Parse(ts.URL)
	client := &Client{BaseURL: base, APIKey: "hk_test_org_api_key", OrgAPIKey: true}

	_, err := client.Get(context.Background(), APIPathPrefix+"/sources", "", nil)
	require.Error(t, err)
	assert.True(t, IsProjectRequiredError(err))
	assert.True(t, IsUnauthorizedError(err), "still a 401 for callers that only check the status")

	assert.False(t, IsProjectRequiredError(&APIError{StatusCode: http.StatusUnauthorized}))
}

// An organization key that can list projects can still lack a grant on one. The
// first real request in that project gets the API's bare 401, which says "bad
// credential". It must come back as ProjectUnreachableError, but only when the
// key is valid without a project and refused with it: a bad key, or a failure
// that is not about reaching the project, keeps the original error.
func TestPerformRequest_OrgKeyUnreachableProject(t *testing.T) {
	newServer := func(keyValid bool, projectReachable bool, status int) (*httptest.Server, *[]string) {
		var seen []string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			team := r.Header.Get("X-Hookdeck-Team-ID")
			seen = append(seen, r.URL.Path+" team="+team)
			if r.URL.Path == APIPathPrefix+"/cli-auth/api-key" {
				if !keyValid || (team != "" && !projectReachable) {
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"status":401,"message":"Unauthorized"}`))
					return
				}
				_, _ = w.Write([]byte(`{"org_level":true,"organization_name":"Acme","api_key_id":"apk_1"}`))
				return
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"Unauthorized"}`))
		}))
		t.Cleanup(ts.Close)
		return ts, &seen
	}
	get := func(ts *httptest.Server) error {
		_, err := orgKeyClient(t, ts, "tm_limited").Get(context.Background(), APIPathPrefix+"/connections", "", nil)
		return err
	}

	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status)+" for a project the key can't reach", func(t *testing.T) {
			ts, _ := newServer(true, false, status)
			err := get(ts)
			var unreachable *ProjectUnreachableError
			require.ErrorAs(t, err, &unreachable)
			assert.Equal(t, "tm_limited", unreachable.ProjectID)
		})
	}

	t.Run("an invalid key stays an invalid key", func(t *testing.T) {
		ts, _ := newServer(false, false, http.StatusUnauthorized)
		err := get(ts)
		require.Error(t, err)
		var unreachable *ProjectUnreachableError
		assert.False(t, errors.As(err, &unreachable))
		assert.True(t, IsUnauthorizedError(err))
	})

	t.Run("a refusal in a reachable project is not reported as unreachable", func(t *testing.T) {
		ts, _ := newServer(true, true, http.StatusForbidden)
		err := get(ts)
		require.Error(t, err)
		var unreachable *ProjectUnreachableError
		assert.False(t, errors.As(err, &unreachable), "the project is reachable, so the 403 is about something else")
	})

	t.Run("a key with no selected project is not probed", func(t *testing.T) {
		ts, seen := newServer(true, false, http.StatusUnauthorized)
		_, err := orgKeyClient(t, ts, "").Get(context.Background(), APIPathPrefix+"/connections", "", nil)
		require.Error(t, err)
		assert.Equal(t, []string{APIPathPrefix + "/connections team="}, *seen)
	})
}
