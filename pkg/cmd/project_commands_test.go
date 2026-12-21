package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// projectAPI stubs the routes the project commands call and records what it
// was sent. The project list prefixes names with the organization, as the real
// API does for a CLI login; GET /projects/{id} returns the project's own name.
// That difference is what the delete name check depends on.
type projectAPI struct {
	mu       sync.Mutex
	requests []projectAPIRequest
	// userless makes cli-auth/validate describe a key with no user, which is a
	// key that hookdeck ci made from a project API key.
	userless bool
	// failWith, when set, answers every project route with this status and body.
	failStatus int
	failBody   string
	// stagedName, when set, is the name GET /projects/tm_stage returns,
	// instead of "Staging".
	stagedName string
}

type projectAPIRequest struct {
	method, path, team string
	body               map[string]interface{}
}

func (a *projectAPI) server(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		req := projectAPIRequest{method: r.Method, path: strings.TrimPrefix(r.URL.Path, hookdeck.APIPathPrefix), team: r.Header.Get("X-Team-ID")}
		if len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, &req.body))
		}
		a.mu.Lock()
		a.requests = append(a.requests, req)
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")

		if a.failStatus != 0 && strings.HasPrefix(req.path, "/projects") {
			w.WriteHeader(a.failStatus)
			_, _ = w.Write([]byte(a.failBody))
			return
		}
		const proj = `{"id":"%s","organization_id":"org_1","name":"%s","type":"%s","private":%s,"created_at":"2026-01-01T00:00:00.000Z","updated_at":"2026-01-02T00:00:00.000Z"}`
		switch {
		case req.path == "/cli-auth/validate":
			if a.userless {
				_, _ = w.Write([]byte(`{"organization_name":"Acme","team_id":"tm_stage","team_type":"gateway"}`))
				return
			}
			_, _ = w.Write([]byte(`{"user_id":"usr_1","user_name":"Phil","organization_name":"Acme","team_id":"tm_prod","team_type":"gateway"}`))
		case req.path == "/organizations/current":
			_, _ = w.Write([]byte(`{"id":"org_1","name":"Acme"}`))
		case req.path == "/projects" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[{"id":"tm_prod","name":"[Acme] Production","type":"event_gateway"},{"id":"tm_stage","name":"[Acme] Staging","type":"event_gateway"}]`))
		case req.path == "/projects" && r.Method == http.MethodPost:
			typ, _ := req.body["type"].(string)
			private := "false"
			if p, _ := req.body["private"].(bool); p {
				private = "true"
			}
			_, _ = w.Write([]byte(sprintfJSON(proj, "tm_new", req.body["name"].(string), typ, private)))
		case req.path == "/projects/tm_stage" && r.Method == http.MethodGet:
			stagedName := "Staging"
			if a.stagedName != "" {
				stagedName = a.stagedName
			}
			_, _ = w.Write([]byte(sprintfJSON(proj, "tm_stage", stagedName, "event_gateway", "false")))
		case req.path == "/projects/tm_prod" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(sprintfJSON(proj, "tm_prod", "Production", "event_gateway", "true")))
		case strings.HasPrefix(req.path, "/projects/") && r.Method == http.MethodPut:
			name := "Staging"
			if n, ok := req.body["name"].(string); ok {
				name = n
			}
			private := "false"
			if p, _ := req.body["private"].(bool); p {
				private = "true"
			}
			_, _ = w.Write([]byte(sprintfJSON(proj, strings.TrimPrefix(req.path, "/projects/"), name, "event_gateway", private)))
		case strings.HasPrefix(req.path, "/projects/") && r.Method == http.MethodDelete:
			_, _ = w.Write([]byte(`{"id":"` + strings.TrimPrefix(req.path, "/projects/") + `"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

func sprintfJSON(format string, args ...string) string {
	out := format
	for _, a := range args {
		out = strings.Replace(out, "%s", a, 1)
	}
	return out
}

// calls returns the recorded requests for a method and path.
func (a *projectAPI) calls(method, path string) []projectAPIRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []projectAPIRequest
	for _, r := range a.requests {
		if r.method == method && r.path == path {
			out = append(out, r)
		}
	}
	return out
}

// setTerminal makes the commands believe stdin is (or isn't) a terminal, and
// feeds them what the user "types".
func setTerminal(t *testing.T, isTerminal bool, typed string) {
	t.Helper()
	orig := stdinIsTerminal
	t.Cleanup(func() { stdinIsTerminal = orig })
	stdinIsTerminal = func() bool { return isTerminal }

	in, inW, err := os.Pipe()
	require.NoError(t, err)
	_, _ = inW.WriteString(typed)
	require.NoError(t, inW.Close())
	oldIn := os.Stdin
	os.Stdin = in
	t.Cleanup(func() { os.Stdin = oldIn })
}

// captureProjectStderr runs fn and returns what it wrote to os.Stderr.
func captureProjectStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	old := os.Stderr
	os.Stderr = w
	fn()
	os.Stderr = old
	require.NoError(t, w.Close())
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(out)
}

func useProjectAPI(t *testing.T, a *projectAPI, projectID string) {
	t.Helper()
	useKeyAPI(t, a.server(t), projectID)
}

func runCreate(t *testing.T, args []string, flags map[string]string) (string, error) {
	t.Helper()
	cc := newProjectCreateCmd()
	for k, v := range flags {
		require.NoError(t, cc.cmd.Flags().Set(k, v))
	}
	if err := cc.validateFlags(cc.cmd, args); err != nil {
		return "", err
	}
	return captureStdoutErr(t, func() error { return cc.run(cc.cmd, args) })
}

// ---- create ----

func TestProjectCreate_flagValidation(t *testing.T) {
	cases := map[string]struct {
		args  []string
		flags map[string]string
		want  string
	}{
		"type is required": {[]string{"Staging"}, nil, "--type is required"},
		"unknown type":     {[]string{"Staging"}, map[string]string{"type": "console"}, `invalid --type value: "console"`},
		"empty name":       {[]string{"  "}, map[string]string{"type": "outpost"}, "name can't be empty"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			api := &projectAPI{}
			useProjectAPI(t, api, "tm_prod")
			_, err := runCreate(t, tc.args, tc.flags)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Empty(t, api.calls("POST", "/projects"), "a refused flag must not reach the API")
		})
	}
}

func TestProjectCreate_loginNamesTheOrganization(t *testing.T) {
	api := &projectAPI{}
	useProjectAPI(t, api, "tm_prod")

	out, err := runCreate(t, []string{"Staging 2"}, map[string]string{"type": "event_gateway", "private": "true"})
	require.NoError(t, err)

	posts := api.calls("POST", "/projects")
	require.Len(t, posts, 1)
	assert.Equal(t, map[string]interface{}{
		"name": "Staging 2", "type": "event_gateway", "private": true, "organization_id": "org_1",
	}, posts[0].body)
	assert.Empty(t, posts[0].team, "a project route is called without a project header")
	assert.Contains(t, out, "Project created")
	assert.Contains(t, out, "tm_new")
}

// "gateway" is what project list prints, so it's accepted and sent as the API
// type; the API would refuse it.
func TestProjectCreate_gatewayIsAnAliasForEventGateway(t *testing.T) {
	api := &projectAPI{}
	useProjectAPI(t, api, "tm_prod")
	_, err := runCreate(t, []string{"A"}, map[string]string{"type": "gateway"})
	require.NoError(t, err)
	assert.Equal(t, "event_gateway", api.calls("POST", "/projects")[0].body["type"])
}

// An organization API key implies its organization, so no lookup and no
// organization_id.
func TestProjectCreate_orgKeyOmitsOrganization(t *testing.T) {
	api := &projectAPI{}
	useProjectAPI(t, api, "")
	Config.Profile.ApplyOrgAPIKey("hk_org_key_123456789")

	_, err := runCreate(t, []string{"A"}, map[string]string{"type": "outpost"})
	require.NoError(t, err)

	assert.Empty(t, api.calls("GET", "/organizations/current"))
	body := api.calls("POST", "/projects")[0].body
	assert.NotContains(t, body, "organization_id")
	assert.Equal(t, "outpost", body["type"])
	assert.NotContains(t, body, "private", "private is sent only when asked for")
}

func TestProjectCreate_jsonOutput(t *testing.T) {
	api := &projectAPI{}
	useProjectAPI(t, api, "tm_prod")
	out, err := runCreate(t, []string{"A"}, map[string]string{"type": "outpost", "output": "json"})
	require.NoError(t, err)
	var got map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(out), &got), "stdout must be only JSON: %q", out)
	assert.Equal(t, "tm_new", got["id"])
	assert.Equal(t, "outpost", got["type"])
	assert.Equal(t, "A", got["name"])
}

func TestProjectCreate_useSwitchesTheSavedProject(t *testing.T) {
	api := &projectAPI{}
	ts := api.server(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	seedConfig(t, cfgPath)
	t.Setenv("HOOKDECK_CONFIG_FILE", "")

	orig := Config
	t.Cleanup(func() { Config = orig })
	config.ResetAPIClientForTesting()
	t.Cleanup(config.ResetAPIClientForTesting)
	Config = config.Config{LogLevel: "info", APIBaseURL: ts.URL, ConfigFileFlag: cfgPath, TelemetryDisabled: true}
	Config.InitConfig()
	require.Equal(t, testProjectIDFirst, projectIDIn(t, cfgPath))

	out, err := runCreate(t, []string{"Fresh"}, map[string]string{"type": "event_gateway", "use": "true"})
	require.NoError(t, err)

	assert.Equal(t, "tm_new", projectIDIn(t, cfgPath), "--use must save the new project as the selected one")
	assert.Equal(t, "tm_new", Config.Profile.ProjectId)
	assert.Contains(t, out, "Switched to Fresh")
}

// A key that can create but can't switch would leave a project behind and then
// fail, so --use checks first.
func TestProjectCreate_useWithProjectScopedKeyCreatesNothing(t *testing.T) {
	api := &projectAPI{userless: true}
	useProjectAPI(t, api, "tm_stage")

	_, err := runCreate(t, []string{"A"}, map[string]string{"type": "event_gateway", "use": "true"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no project was created")
	assert.Empty(t, api.calls("POST", "/projects"))
}

// ---- refused keys ----

func TestProjectCommands_refusedKeysSayWhatToDo(t *testing.T) {
	refusals := map[string]struct {
		status int
		body   string
	}{
		"401 from a project API key":       {401, `{"status":401,"message":"Unauthorized"}`},
		"403 key limited to some projects": {403, `{"status":403,"code":"CLI_KEY_LIMITED","message":"This key can only reach some of the organization's projects"}`},
		"403 key scoped to one project":    {403, `{"status":403,"code":"CLI_PROJECT_SCOPED","message":"This credential is scoped to a single project"}`},
	}
	actions := map[string]func() error{
		"create": func() error { _, err := runCreate(t, []string{"A"}, map[string]string{"type": "outpost"}); return err },
		"get": func() error {
			c := newProjectGetCmd()
			_, err := captureStdoutErr(t, func() error { return c.run(c.cmd, []string{"tm_stage"}) })
			return err
		},
		"update": func() error {
			c := newProjectUpdateCmd()
			_ = c.cmd.Flags().Set("name", "x")
			_, err := captureStdoutErr(t, func() error { return c.run(c.cmd, []string{"tm_stage"}) })
			return err
		},
		"delete": func() error {
			c := newProjectDeleteCmd()
			_ = c.cmd.Flags().Set("force", "true")
			_, err := captureStdoutErr(t, func() error { return c.run(c.cmd, []string{"tm_stage"}) })
			return err
		},
	}
	for rname, refusal := range refusals {
		for aname, action := range actions {
			t.Run(aname+"/"+rname, func(t *testing.T) {
				api := &projectAPI{failStatus: refusal.status, failBody: refusal.body}
				useProjectAPI(t, api, "tm_prod")
				err := action()
				require.Error(t, err)
				assert.Contains(t, err.Error(), "hookdeck login")
				assert.Contains(t, err.Error(), "organization API key")
				assert.Contains(t, err.Error(), "projects.", "the scope the action needs is named")
				var actionable *actionableError
				assert.ErrorAs(t, err, &actionable, "Execute must not replace this with its generic 401 text")
			})
		}
	}
}

// A bare 401 doesn't say which of its causes applies, so the message names
// them all and leaves out the API's raw status text.
func TestProjectCommands_bare401CoversNonAdminsAndHidesRawText(t *testing.T) {
	api := &projectAPI{failStatus: 401, failBody: `Unauthorized`}
	useProjectAPI(t, api, "tm_prod")
	c := newProjectGetCmd()
	_, err := captureStdoutErr(t, func() error { return c.run(c.cmd, []string{"tm_stage"}) })
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "unexpected http status code")
	assert.NotContains(t, err.Error(), "raw response body")
	assert.NotContains(t, err.Error(), "Unauthorized")
	assert.Contains(t, err.Error(), "admin or owner of the organization")
	assert.Contains(t, err.Error(), "project API key from hookdeck ci")
	assert.Contains(t, err.Error(), "run hookdeck login again")
}

func TestProjectCommands_missingScopeNamesIt(t *testing.T) {
	api := &projectAPI{failStatus: 403, failBody: `{"status":403,"code":"INSUFFICIENT_SCOPE","message":"The API key does not have the required scope for this operation"}`}
	useProjectAPI(t, api, "tm_prod")
	c := newProjectUpdateCmd()
	_ = c.cmd.Flags().Set("name", "x")
	_, err := captureStdoutErr(t, func() error { return c.run(c.cmd, []string{"tm_stage"}) })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "doesn't hold the projects.write scope")
}

// Anything else is passed through with no login advice: a 404 is not a key
// problem.
func TestProjectCommands_otherErrorsAreNotBlamedOnTheKey(t *testing.T) {
	api := &projectAPI{failStatus: 404, failBody: `{"status":404,"message":"project not found"}`}
	useProjectAPI(t, api, "tm_prod")
	c := newProjectGetCmd()
	_, err := captureStdoutErr(t, func() error { return c.run(c.cmd, []string{"tm_nope"}) })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project not found")
	assert.NotContains(t, err.Error(), "hookdeck login")
}

// ---- get ----

func TestProjectGet(t *testing.T) {
	t.Run("defaults to the current project", func(t *testing.T) {
		api := &projectAPI{}
		useProjectAPI(t, api, "tm_prod")
		c := newProjectGetCmd()
		out, err := captureStdoutErr(t, func() error { return c.run(c.cmd, nil) })
		require.NoError(t, err)
		assert.NotEmpty(t, api.calls("GET", "/projects/tm_prod"))
		assert.Empty(t, api.calls("GET", "/projects"), "an ID or the current project needs no list")
		assert.Contains(t, out, "Production (tm_prod)")
		assert.Contains(t, out, "Current:")
	})
	t.Run("a name is resolved through the list, then read by ID", func(t *testing.T) {
		api := &projectAPI{}
		useProjectAPI(t, api, "tm_prod")
		c := newProjectGetCmd()
		out, err := captureStdoutErr(t, func() error { return c.run(c.cmd, []string{"Staging"}) })
		require.NoError(t, err)
		assert.NotEmpty(t, api.calls("GET", "/projects/tm_stage"))
		assert.Contains(t, out, "Staging (tm_stage)")
		assert.NotContains(t, out, "Current:")
	})
	t.Run("no project selected and no argument", func(t *testing.T) {
		api := &projectAPI{}
		useProjectAPI(t, api, "")
		c := newProjectGetCmd()
		_, err := captureStdoutErr(t, func() error { return c.run(c.cmd, nil) })
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no project selected")
	})
	t.Run("unknown name", func(t *testing.T) {
		api := &projectAPI{}
		useProjectAPI(t, api, "tm_prod")
		c := newProjectGetCmd()
		_, err := captureStdoutErr(t, func() error { return c.run(c.cmd, []string{"Nope"}) })
		require.Error(t, err)
		assert.Contains(t, err.Error(), `"Nope" not found`)
	})
	t.Run("json", func(t *testing.T) {
		api := &projectAPI{}
		useProjectAPI(t, api, "tm_prod")
		c := newProjectGetCmd()
		require.NoError(t, c.cmd.Flags().Set("output", "json"))
		out, err := captureStdoutErr(t, func() error { return c.run(c.cmd, nil) })
		require.NoError(t, err)
		var got projectJSON
		require.NoError(t, json.Unmarshal([]byte(out), &got), "stdout must be only JSON: %q", out)
		assert.Equal(t, projectJSON{
			ID: "tm_prod", Name: "Production", Type: "gateway", OrganizationID: "org_1", Private: true, Current: true,
			CreatedAt: "2026-01-01T00:00:00.000Z", UpdatedAt: "2026-01-02T00:00:00.000Z",
		}, got)
	})
}

// ---- update ----

func TestProjectUpdate(t *testing.T) {
	run := func(t *testing.T, api *projectAPI, flags map[string]string, args ...string) (string, error) {
		useProjectAPI(t, api, "tm_prod")
		c := newProjectUpdateCmd()
		for k, v := range flags {
			require.NoError(t, c.cmd.Flags().Set(k, v))
		}
		if err := c.validateFlags(c.cmd, args); err != nil {
			return "", err
		}
		return captureStdoutErr(t, func() error { return c.run(c.cmd, args) })
	}

	t.Run("needs something to change", func(t *testing.T) {
		api := &projectAPI{}
		_, err := run(t, api, nil, "Staging")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no updates specified")
		assert.Empty(t, api.calls("PUT", "/projects/tm_stage"))
	})
	t.Run("empty name is refused", func(t *testing.T) {
		_, err := run(t, &projectAPI{}, map[string]string{"name": " "}, "Staging")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--name can't be empty")
	})
	t.Run("only the flags passed are sent", func(t *testing.T) {
		api := &projectAPI{}
		out, err := run(t, api, map[string]string{"name": "Renamed"}, "Staging")
		require.NoError(t, err)
		puts := api.calls("PUT", "/projects/tm_stage")
		require.Len(t, puts, 1)
		assert.Equal(t, map[string]interface{}{"name": "Renamed"}, puts[0].body)
		assert.Contains(t, out, "Project updated")
		assert.Contains(t, out, "Renamed (tm_stage)")
	})
	t.Run("--private=false is sent, not dropped", func(t *testing.T) {
		api := &projectAPI{}
		_, err := run(t, api, map[string]string{"private": "false"}, "tm_stage")
		require.NoError(t, err)
		assert.Equal(t, map[string]interface{}{"private": false}, api.calls("PUT", "/projects/tm_stage")[0].body)
	})
	t.Run("json", func(t *testing.T) {
		out, err := run(t, &projectAPI{}, map[string]string{"private": "true", "output": "json"}, "tm_stage")
		require.NoError(t, err)
		var got projectJSON
		require.NoError(t, json.Unmarshal([]byte(out), &got), "stdout must be only JSON: %q", out)
		assert.True(t, got.Private)
	})
}

// ---- delete ----

func runDelete(t *testing.T, api *projectAPI, force bool, current string, arg string) (stdout, stderr string, err error) {
	t.Helper()
	useProjectAPI(t, api, current)
	c := newProjectDeleteCmd()
	if force {
		require.NoError(t, c.cmd.Flags().Set("force", "true"))
	}
	stderr = captureProjectStderr(t, func() {
		stdout, err = captureStdoutErr(t, func() error { return c.run(c.cmd, []string{arg}) })
	})
	return
}

func TestProjectDelete_typingTheNameConfirms(t *testing.T) {
	api := &projectAPI{}
	setTerminal(t, true, "Staging\n")
	out, errOut, err := runDelete(t, api, false, "tm_prod", "tm_stage")
	require.NoError(t, err)

	assert.Contains(t, errOut, `Delete project "Staging" (tm_stage)?`)
	assert.Contains(t, errOut, "Type the project name to confirm: ")
	assert.NotContains(t, out, "Type the project name", "the prompt belongs on stderr")
	dels := api.calls("DELETE", "/projects/tm_stage")
	require.Len(t, dels, 1)
	assert.Equal(t, map[string]interface{}{"name": "Staging"}, dels[0].body)
	assert.Contains(t, out, "Project deleted: Staging (tm_stage)")
}

// The list shows "[Acme] Staging", the project's name is "Staging", and the API
// compares against the name. Resolving a name through the list must still send
// the real one.
func TestProjectDelete_sendsTheProjectsOwnNameNotTheListedOne(t *testing.T) {
	api := &projectAPI{}
	setTerminal(t, true, "Staging\n")
	_, _, err := runDelete(t, api, false, "tm_prod", "Staging")
	require.NoError(t, err)
	assert.Equal(t, "Staging", api.calls("DELETE", "/projects/tm_stage")[0].body["name"])
}

func TestProjectDelete_wrongNameDeletesNothing(t *testing.T) {
	for _, typed := range []string{"staging\n", "Production\n", "[Acme] Staging\n", "y\n"} {
		t.Run(strings.TrimSpace(typed), func(t *testing.T) {
			api := &projectAPI{}
			setTerminal(t, true, typed)
			_, _, err := runDelete(t, api, false, "tm_prod", "tm_stage")
			require.Error(t, err, "a wrong name must be an error, not a cancelled run that exits 0")
			assert.Contains(t, err.Error(), `doesn't match "Staging"`)
			assert.Empty(t, api.calls("DELETE", "/projects/tm_stage"))
		})
	}
}

// A stored name with stray spaces can't be typed back by a person whose
// terminal trims what they enter, so the check ignores them. The API still gets
// the stored name exactly, because it compares exactly.
func TestProjectDelete_nameWithStraySpacesIsConfirmedAndSentAsStored(t *testing.T) {
	api := &projectAPI{stagedName: "Staging "}
	setTerminal(t, true, "Staging\n")
	_, _, err := runDelete(t, api, false, "tm_prod", "tm_stage")
	require.NoError(t, err)
	dels := api.calls("DELETE", "/projects/tm_stage")
	require.Len(t, dels, 1)
	assert.Equal(t, "Staging ", dels[0].body["name"])
}

func TestProjectDelete_emptyAnswerCancels(t *testing.T) {
	api := &projectAPI{}
	setTerminal(t, true, "\n")
	out, errOut, err := runDelete(t, api, false, "tm_prod", "tm_stage")
	require.NoError(t, err)
	assert.Contains(t, errOut, "Deletion cancelled.")
	assert.NotContains(t, out, "deleted")
	assert.Empty(t, api.calls("DELETE", "/projects/tm_stage"))
}

func TestProjectDelete_noTerminalRefusesWithoutForce(t *testing.T) {
	api := &projectAPI{}
	setTerminal(t, false, "Staging\n") // even a name on stdin isn't accepted
	_, _, err := runDelete(t, api, false, "tm_prod", "tm_stage")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no terminal is attached")
	assert.Contains(t, err.Error(), "--force")
	assert.Empty(t, api.calls("DELETE", "/projects/tm_stage"))
}

func TestProjectDelete_forceSkipsThePromptButSendsTheName(t *testing.T) {
	api := &projectAPI{}
	setTerminal(t, false, "")
	out, errOut, err := runDelete(t, api, true, "tm_prod", "tm_stage")
	require.NoError(t, err)
	assert.Empty(t, errOut, "--force must not prompt")
	dels := api.calls("DELETE", "/projects/tm_stage")
	require.Len(t, dels, 1)
	assert.Equal(t, "Staging", dels[0].body["name"], "the API needs the exact name even with --force")
	assert.Contains(t, out, "Project deleted")
}

func TestProjectDelete_tellsYouWhenItWasTheSelectedProject(t *testing.T) {
	api := &projectAPI{}
	out, _, err := runDelete(t, api, true, "tm_stage", "tm_stage")
	require.NoError(t, err)
	assert.Contains(t, out, "hookdeck project use")

	api = &projectAPI{}
	out, _, err = runDelete(t, api, true, "tm_prod", "tm_stage")
	require.NoError(t, err)
	assert.NotContains(t, out, "hookdeck project use")
}
