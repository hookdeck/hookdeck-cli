package mcpcore

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/project"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

const (
	// LoginPollInterval is how long the login tool waits between polls while the
	// user completes browser sign-in.
	LoginPollInterval = 2 * time.Second
	loginMaxAttempts  = 120 // ~4 minutes
)

// loginState tracks a background login poll so that repeated calls to the
// login tool don't start duplicate auth flows.
//
// Synchronization: err is written by the goroutine before close(done).
// The handler only reads err after receiving from done, so the channel
// close provides the happens-before guarantee — no separate mutex needed.
type loginState struct {
	browserURL string        // URL the user must open
	done       chan struct{} // closed when polling finishes
	err        error         // non-nil if polling failed
}

// LoginToolDef returns the login tool for this server, named "<prefix>_login".
//
// It is always registered: it signs in when unauthenticated, or with
// reauth: true clears stored credentials and starts a fresh browser login.
// The description is supplied by the product so it can speak about its own
// tools; the behaviour is shared.
var loginIsNotDestructive = false

func (s *Server) LoginToolDef(description string) ToolDef {
	return ToolDef{
		Tool: &mcpsdk.Tool{
			Name:        s.LoginToolName(),
			Description: description,
			InputSchema: Schema(map[string]Prop{
				"reauth": {Type: "boolean", Desc: fmt.Sprintf("If true, clear stored credentials and start a new browser login. Use when project listing fails — complete login in the browser, then retry %s.", s.ProjectsReadToolName())},
			}),
			// Stated rather than left to the default. An unset ReadOnlyHint
			// reads as false, which happens to be right here — signing in
			// changes stored credentials — but an unset DestructiveHint is a
			// silent gap, and a client gating on it cannot tell "not
			// destructive" from "nobody said". Logging in destroys nothing;
			// with reauth it replaces the stored session, which is the point.
			Annotations: &mcpsdk.ToolAnnotations{
				ReadOnlyHint:    false,
				DestructiveHint: &loginIsNotDestructive,
			},
		},
		Handler: handleLogin(s),
	}
}

// loginProjectMismatch reports why a completed login cannot be adopted by this
// server, or nil when it can.
//
// Kept apart from the polling goroutine so the decision can be tested without
// standing up a browser flow: it is the whole of the rule, and the caller does
// nothing but persist or refuse on the back of it.
func loginProjectMismatch(filter string, response *hookdeck.PollAPIKeyResponse, loginTool string) error {
	if filter == "" {
		return nil
	}
	got := config.NormalizeProjectType(response.ProjectType)
	if matchesProjectFilter(got, filter) {
		return nil
	}
	return fmt.Errorf(
		"signed in as %s, but the browser selected project %q, which is %s; this server only serves %s projects. "+
			"Nothing was saved. Switch to a %s project in the dashboard and run %s again",
		response.UserName, response.ProjectName,
		describeProjectType(got), config.ProjectTypeToJSON(filter),
		config.ProjectTypeToJSON(filter), loginTool,
	)
}

// describeProjectType renders a project type for an error message, including
// the case where the API returned one this build does not recognise.
func describeProjectType(projectType string) string {
	if projectType == "" {
		return "of an unrecognised type"
	}
	return "a " + config.ProjectTypeToJSON(projectType) + " project"
}

func handleLogin(srv *Server) mcpsdk.ToolHandler {
	loginTool := srv.LoginToolName()
	client := srv.client
	// Credential checks are account-level, so they go to the account API rather
	// than a product API that would not answer them.
	accountClient := srv.accountClient
	cfg := srv.cfg
	var stateMu sync.Mutex
	var state *loginState

	return func(ctx context.Context, req *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
		in, err := ParseInput(req.Params.Arguments)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		reauth := in.Bool("reauth")

		stateMu.Lock()
		defer stateMu.Unlock()

		if reauth && client.APIKey != "" {
			if state != nil {
				select {
				case <-state.done:
					state = nil
				default:
					return ErrorResult(fmt.Sprintf(
						"A login flow is already in progress. Call %s again after it completes, then use reauth: true if you still need to sign in again.",
						loginTool,
					)), nil
				}
			}
			// Clear in memory only. The stored credentials stay until the new
			// sign-in completes, which overwrites them; removing them up front
			// would sign the user out of every terminal and every future
			// session if the browser flow is never finished.
			if err := cfg.CheckLoginReplacement(); err != nil {
				return ErrorResult(err.Error()), nil
			}
			cfg.ClearActiveProfileCredentialsInMemory()
			for _, c := range srv.projectClients() {
				c.APIKey = ""
				c.ProjectID = ""
				c.ProjectOrg = ""
				c.ProjectName = ""
			}
		}

		// Already authenticated with a user-associated key — nothing to do.
		loginPrefix := ""
		if client.APIKey != "" {
			lacks_user, err := project.CredentialsLackUserAssociation(accountClient)
			if err != nil && !hookdeck.IsUnauthorizedError(err) {
				return ErrorResult(fmt.Sprintf("Failed to verify credentials: %s", err)), nil
			}
			if err == nil && !lacks_user {
				return TextResult("Already authenticated. All Hookdeck tools are available."), nil
			}
			if err == nil && lacks_user {
				loginPrefix = "Current credentials are scoped to one project; opening browser sign-in for full access.\n\n"
			}
		}

		// If a login flow is already in progress, check its status.
		if state != nil {
			select {
			case <-state.done:
				// Polling finished — check result.
				if state.err != nil {
					if state.err == config.ErrLoginWouldReplaceAccess {
						state = nil
						return ErrorResult(config.ErrLoginWouldReplaceAccess.Error()), nil
					}
					errMsg := state.err.Error()
					browserURL := state.browserURL
					state = nil // allow a fresh retry
					return ErrorResult(fmt.Sprintf(
						"Authentication failed: %s\n\nPlease call %s again to retry.\nThe user needs to open this URL in their browser:\n\n%s",
						errMsg, loginTool, browserURL,
					)), nil
				}
				// Success was already handled by the goroutine (client.APIKey set).
				return TextResult("Already authenticated. All Hookdeck tools are available."), nil
			default:
				// Still polling — remind the agent about the URL.
				return TextResult(fmt.Sprintf(
					"Login is already in progress. Waiting for the user to complete authentication.\n\nThe user needs to open this URL in their browser:\n\n%s\n\nCall %s again to check status.",
					state.browserURL, loginTool,
				)), nil
			}
		}

		if err := cfg.CheckLoginReplacement(); err != nil {
			return ErrorResult(err.Error()), nil
		}
		parsedBaseURL, err := url.Parse(cfg.APIBaseURL)
		if err != nil {
			return ErrorResult(fmt.Sprintf("Invalid API base URL: %s", err)), nil
		}

		deviceName, _ := os.Hostname()
		if cfg.DeviceName == "" {
			cfg.DeviceName = deviceName
		}

		authClient := &hookdeck.Client{BaseURL: parsedBaseURL, TelemetryDisabled: cfg.TelemetryDisabled}
		session, err := authClient.StartLogin(cfg.DeviceName)
		if err != nil {
			return ErrorResult(fmt.Sprintf("Failed to start login: %s", err)), nil
		}

		// Set up background polling state.
		state = &loginState{
			browserURL: session.BrowserURL,
			done:       make(chan struct{}),
		}

		// Poll in the background so we return the URL to the agent immediately.
		// WaitForAPIKey blocks with time.Sleep internally, so we run it in an
		// inner goroutine and select on the session-level context (not the
		// per-request ctx, which is cancelled when this handler returns).
		sessionCtx := srv.sessionCtx
		go func(s *loginState) {
			defer close(s.done)

			type pollResult struct {
				resp *hookdeck.PollAPIKeyResponse
				err  error
			}
			ch := make(chan pollResult, 1)
			go func() {
				resp, err := session.WaitForAPIKey(LoginPollInterval, loginMaxAttempts)
				ch <- pollResult{resp, err}
			}()

			var response *hookdeck.PollAPIKeyResponse
			select {
			case <-sessionCtx.Done():
				s.err = fmt.Errorf("login cancelled: MCP session closed")
				log.Debug("Login polling cancelled — MCP session closed")
				return
			case r := <-ch:
				if r.err != nil {
					s.err = r.err
					log.WithError(r.err).Debug("Login polling failed")
					return
				}
				response = r.resp
			}

			if err := validators.APIKey(response.APIKey); err != nil {
				s.err = fmt.Errorf("received invalid API key: %s", err)
				return
			}

			// The browser flow lands on whichever project the user was last in,
			// which need not be one this server can serve. ProjectFilter is
			// enforced by the projects tools alone — resource handlers only
			// check RequireAuth — so adopting a Gateway project here would
			// point the Outpost client at it and every later call would come
			// back 404: data that reads as missing rather than a project that
			// was never right.
			//
			// Rejected before anything is persisted rather than after. Writing
			// the mismatched project would also leave a config the next server
			// start refuses, turning one wrong answer into a broken session.
			if err := loginProjectMismatch(srv.ProjectFilter(), response, srv.LoginToolName()); err != nil {
				s.err = err
				return
			}

			// Only the credential swap needs the lock. Browser polling stays
			// asynchronous and other tools can run while the user signs in.
			srv.loginCommitMu.Lock()
			defer srv.loginCommitMu.Unlock()

			// Persist credentials so future MCP sessions start authenticated.
			if err := cfg.CheckLoginReplacement(); err != nil {
				s.err = err
				return
			}
			cfg.Profile.ApplyPollAPIKeyResponse(response, "")

			cfg.SaveActiveProfileAfterLogin()

			// Update the server-held client (in production this is the same pointer as
			// config.GetAPIClient(); tests inject a separate *hookdeck.Client, so we must
			// mutate this handle — RefreshCachedAPIClient only touches the global singleton).
			org, proj, err := project.ParseProjectName(response.ProjectName)
			if err != nil {
				org, proj = "", response.ProjectName
			}
			if o := strings.TrimSpace(response.OrganizationName); o != "" {
				org = o
			}
			for _, c := range srv.projectClients() {
				c.APIKey = response.APIKey
				c.ProjectID = response.ProjectID
				c.ProjectOrg = org
				c.ProjectName = proj
			}

			log.WithFields(log.Fields{
				"user":    response.UserName,
				"project": response.ProjectName,
			}).Info("MCP login completed successfully")
		}(state)

		// Return the URL immediately so the agent can show it to the user.
		return TextResult(fmt.Sprintf(
			"%sLogin initiated. The user must open the following URL in their browser to authenticate:\n\n%s\n\nOnce the user completes authentication in the browser, all Hookdeck tools will become available.\nCall %s again to check if authentication has completed.",
			loginPrefix,
			session.BrowserURL,
			loginTool,
		)), nil
	}
}
