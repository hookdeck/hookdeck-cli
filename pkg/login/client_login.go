package login

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	"golang.org/x/term"

	"github.com/briandowns/spinner"

	"github.com/hookdeck/hookdeck-cli/pkg/ansi"
	configpkg "github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/open"
	"github.com/hookdeck/hookdeck-cli/pkg/project"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

var openBrowser = open.Browser
var canOpenBrowser = open.CanOpenBrowser
var stdinIsTerminal = func() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// ErrRejectedKeyNoTerminal is returned when the key was rejected and there is no
// terminal to complete browser sign-in with. It names the likely cause because
// "invalid or expired" is often untrue: a project API key is valid but not
// accepted by the CLI auth endpoints, and an org key is not accepted at all.
var ErrRejectedKeyNoTerminal = errors.New(
	"the API key was rejected, and browser sign-in needs an interactive terminal; " +
		"check the key is a CLI key from hookdeck login rather than a project or organization API key, " +
		"or use hookdeck ci --api-key with a project API key",
)

// ErrOrgLevelKeyNoTerminal is returned by `hookdeck login` when the saved key is
// an organization API key saved by `hookdeck ci` and there is no terminal for
// browser sign-in. The key works as it is, so it is left in place.
var ErrOrgLevelKeyNoTerminal = errors.New(
	"the saved key is an organization API key saved by hookdeck ci, and it is still valid; " +
		"hookdeck login replaces it with your own sign-in, which needs an interactive terminal. " +
		"To keep using the organization API key, run commands directly; select a project with hookdeck project use or --project",
)

// ErrNoCredentialsNoTerminal is returned when nothing is saved to sign in with
// and there is no terminal to complete browser sign-in with. It names the ways
// in that need no terminal, because the only other advice - "run it in a
// terminal" - is no help to the CI job, container or agent that hit this.
var ErrNoCredentialsNoTerminal = errors.New(
	"no saved credentials, and browser sign-in needs an interactive terminal; " +
		"use hookdeck ci --api-key with a project API key, " +
		"hookdeck login --cli-key with a CLI key, " +
		"or set HOOKDECK_API_KEY to a project API key",
)

// ErrGuestUpgradeNoTerminal is returned when a guest profile's browser sign-up
// would have to read stdin and there is no terminal. Unlike the other two this
// one has no headless equivalent - a permanent account is created in the
// browser - so it names signing in with an account that already exists.
var ErrGuestUpgradeNoTerminal = errors.New(
	"creating a permanent account needs browser sign-up, and browser sign-up needs an interactive terminal; " +
		"run hookdeck login in a terminal to keep this sandbox's data, " +
		"or sign in to an account you already have with hookdeck ci --api-key or hookdeck login --cli-key",
)

// browserSignInNeedsStdin reports whether waitForLoginSession would take the
// branch that prompts for Enter and opens a browser. Its other branch prints
// the URL and polls without reading stdin, which works headlessly and must not
// be blocked.
func browserSignInNeedsStdin() bool {
	return !isSSH() && canOpenBrowser()
}

const guestUpgradePollInterval = 2 * time.Second
const guestUpgradeMaxAttempts = 2 * 60

// Login function is used to obtain credentials via hookdeck dashboard.
func Login(config *configpkg.Config, input io.Reader) error {
	var s *spinner.Spinner

	if config.Profile.APIKey != "" {
		log.WithFields(log.Fields{
			"prefix": "login.Login",
		}).Debug("Logging in with saved API key")

		s = ansi.StartNewSpinner("Verifying credentials...", os.Stdout)
		response, err := config.GetAPIClient().ValidateAPIKey()
		if err != nil {
			ansi.StopSpinner(s, "", os.Stdout)
			if !hookdeck.IsUnauthorizedError(err) {
				return err
			}
			// Refuse only where the flow would have to read stdin, mirroring the
			// branch in waitForLoginSession.
			if !stdinIsTerminal() && browserSignInNeedsStdin() {
				return ErrRejectedKeyNoTerminal
			}
			// Must clear the key first or we would re-enter this branch only.
			fmt.Fprintln(os.Stdout, "Your saved API key is no longer valid. Starting browser sign-in...")
			config.Profile.APIKey = ""
			config.Profile.APIKeyType = ""
		} else if response.UserID != "" {
			if config.Profile.GuestURL == "" || !response.UserIsGuest {
				message := SuccessMessage(response.UserName, response.UserEmail, response.OrganizationName, response.ProjectName, configpkg.IsConsoleProject(response.ProjectType, response.ProjectMode))
				ansi.StopSpinner(s, message, os.Stdout)

				config.Profile.ApplyValidateAPIKeyResponse(response, true)

				if err = config.Profile.SaveProfile(); err != nil {
					return err
				}
				if err = config.Profile.UseProfile(); err != nil {
					return err
				}

				config.RefreshCachedAPIClient()

				return nil
			}
			ansi.StopSpinner(s, "", os.Stdout)
			return waitForGuestUpgrade(config, input)
		} else {
			ansi.StopSpinner(s, "", os.Stdout)
			if response.OrgLevel {
				// Valid, and not limited to one project: only the sign-in it
				// stands for differs. Say that, not "scoped to a single project".
				if !stdinIsTerminal() {
					return ErrOrgLevelKeyNoTerminal
				}
				fmt.Fprintln(os.Stdout, "Your saved key is an organization API key saved by hookdeck ci. Starting browser sign-in to replace it with your own...")
				config.Profile.APIKey = ""
				config.Profile.APIKeyType = ""
			} else {
				if !stdinIsTerminal() {
					return project.ErrProjectScopedCredentials
				}
				fmt.Fprintln(os.Stdout, "Your saved key is scoped to a single project (CI). Starting browser sign-in...")
				config.Profile.APIKey = ""
			}
		}
	}

	// Same guard, for the path that never had a key to reject. An empty config
	// skipped the block above entirely and arrived here, where waitForLoginSession
	// prompted for Enter, read EOF from /dev/null instantly, opened a browser
	// window on somebody's desktop and then polled forever. Refuse before
	// StartLogin so no session is created for a sign-in nobody can complete.
	if !stdinIsTerminal() && browserSignInNeedsStdin() {
		return ErrNoCredentialsNoTerminal
	}

	parsedBaseURL, err := url.Parse(config.APIBaseURL)
	if err != nil {
		return err
	}

	client := &hookdeck.Client{
		BaseURL:           parsedBaseURL,
		TelemetryDisabled: config.TelemetryDisabled,
	}

	session, err := client.StartLogin(config.DeviceName)
	if err != nil {
		return err
	}

	return waitForLoginSession(config, input, session)
}

func waitForLoginSession(config *configpkg.Config, input io.Reader, session *hookdeck.LoginSession) error {
	var s *spinner.Spinner

	if isSSH() || !canOpenBrowser() {
		fmt.Printf("To authenticate with Hookdeck, please go to: %s\n", session.BrowserURL)

		s = ansi.StartNewSpinner("Waiting for confirmation...", os.Stdout)
	} else {
		// Reached only with a terminal on stdin (Login refuses otherwise), so
		// there is someone to press Enter and a terminal to deliver ^C to.
		fmt.Println("Press Enter to open the browser (^C to quit)")
		fmt.Fscanln(input)

		// Print the URL whether or not the browser opens (#373). open.Browser
		// is exec.Command(...).Start(), which returns nil the moment the child
		// is spawned, so a browser that dies straight after - WSL, containers,
		// VS Code Remote - reports success and leaves the user with a spinner
		// and no link. The error branch below is the detectable half only.
		fmt.Printf("To authenticate with Hookdeck, please go to: %s\n", session.BrowserURL)

		if err := openBrowser(session.BrowserURL); err != nil {
			fmt.Println("Could not open the browser for you; use the link above.")
		}

		s = ansi.StartNewSpinner("Waiting for confirmation...", os.Stdout)
	}

	response, err := session.WaitForAPIKey(0, 0)
	if err != nil {
		return err
	}

	err = validators.APIKey(response.APIKey)
	if err != nil {
		return err
	}

	config.Profile.ApplyPollAPIKeyResponse(response, "")

	if err = config.Profile.SaveProfile(); err != nil {
		return err
	}
	if err = config.Profile.UseProfile(); err != nil {
		return err
	}

	config.RefreshCachedAPIClient()

	message := SuccessMessage(response.UserName, response.UserEmail, response.OrganizationName, response.ProjectName, configpkg.IsConsoleProject(response.ProjectType, response.ProjectMode))
	ansi.StopSpinner(s, message, os.Stdout)

	return nil
}

func GuestLogin(config *configpkg.Config) (string, error) {
	parsedBaseURL, err := url.Parse(config.APIBaseURL)
	if err != nil {
		return "", err
	}

	client := &hookdeck.Client{
		BaseURL:           parsedBaseURL,
		TelemetryDisabled: config.TelemetryDisabled,
	}

	fmt.Println("\n🚩 You are using the CLI for the first time without a permanent account. Creating a guest account...")

	session, err := client.StartGuestLogin(config.DeviceName)
	if err != nil {
		return "", err
	}

	response, err := session.WaitForAPIKey(0, 0)
	if err != nil {
		return "", err
	}

	if err = validators.APIKey(response.APIKey); err != nil {
		return "", err
	}

	config.Profile.ApplyPollAPIKeyResponse(response, session.GuestURL)

	if err = config.Profile.SaveProfile(); err != nil {
		return "", err
	}
	if err = config.Profile.UseProfile(); err != nil {
		return "", err
	}

	return session.GuestURL, nil
}

// CILogin is CILoginWithProject with no project named.
func CILogin(config *configpkg.Config, apiKey string, name string) error {
	return ciLogin(config, apiKey, name, "", false)
}

// OrgKeyNeedsProjectError means the key is an organization API key and the
// caller can't use one without a project, so nothing was saved.
type OrgKeyNeedsProjectError struct {
	OrganizationName string
}

func (e *OrgKeyNeedsProjectError) Error() string {
	return fmt.Sprintf("this is an organization API key for %s, which has no project of its own", e.OrganizationName)
}

// CILoginProjectKey is CILogin for a caller that needs the key to carry a
// project, such as listen reading HOOKDECK_API_KEY. A project API key is
// exchanged and saved as CILogin does. An organization API key has no project
// yet, so it is not saved and the caller gets an *OrgKeyNeedsProjectError.
// Saving it would leave the config holding a key the caller has just said it
// can't use, as a side effect of a command that failed.
func CILoginProjectKey(config *configpkg.Config, apiKey string, name string) error {
	return ciLogin(config, apiKey, name, "", true)
}

// CILoginWithProject is `hookdeck ci`: it sets the CLI up with a project or
// organization API key and saves the result. projectRef, from
// `hookdeck ci --project`, is a project ID or name to save as the selected project.
//
// A project API key is exchanged for a CLI key bound to its project, as it
// always has been. projectRef must then name that same project: the key can't
// work anywhere else, so a different project is an error rather than a selection
// that every command would fail on.
//
// An organization API key can't be exchanged without naming a project: the API
// refuses the mint. The CLI keeps the key itself instead and sends it as it is,
// naming the project on each request (X-Hookdeck-Team-ID), so `project use` and --project
// can switch projects later. Without projectRef the profile is saved with no
// project, and commands that need one say so until one is selected.
//
// Nothing is saved unless every step succeeds.
func CILoginWithProject(config *configpkg.Config, apiKey string, name string, projectRef string) error {
	return ciLogin(config, apiKey, name, projectRef, false)
}

// ciLogin is CILoginWithProject. With refuseOrgKeyWithoutProject, an
// organization API key with no projectRef is refused unsaved instead of saved
// with no project selected.
func ciLogin(config *configpkg.Config, apiKey string, name string, projectRef string, refuseOrgKeyWithoutProject bool) error {
	parsedBaseURL, err := url.Parse(config.APIBaseURL)
	if err != nil {
		return err
	}

	client := &hookdeck.Client{
		BaseURL:           parsedBaseURL,
		APIKey:            apiKey,
		TelemetryDisabled: config.TelemetryDisabled,
	}

	deviceName := name
	if deviceName == "" {
		deviceName = config.DeviceName
	}
	response, err := client.CreateCIClient(hookdeck.CreateCIClientInput{
		DeviceName: deviceName,
	})
	if err != nil {
		// Try the mint first, so a project API key works exactly as before and
		// doesn't depend on the newer GET /cli-auth/api-key. An organization key
		// is refused with a 401, and only then is the key inspected.
		if !hookdeck.IsUnauthorizedError(err) {
			return err
		}
		inspected, inspectErr := client.InspectAPIKey(context.Background())
		if inspectErr != nil || !inspected.OrgLevel {
			return err
		}
		if refuseOrgKeyWithoutProject && projectRef == "" {
			return &OrgKeyNeedsProjectError{OrganizationName: inspected.OrganizationName}
		}
		return ciLoginWithOrgAPIKey(config, parsedBaseURL, apiKey, inspected, projectRef)
	}

	if err := validators.APIKey(response.APIKey); err != nil {
		return err
	}

	var selected *project.ProjectListItem
	if projectRef != "" {
		// A key bound to one project can't list projects: the API refuses it.
		// Its own project is the only one --project may name, and the mint
		// already said which that is.
		selected, err = matchBoundCIProject(response, projectRef)
		if err != nil {
			return err
		}
	}

	config.Profile.ApplyCIClient(response)
	if selected != nil {
		config.Profile.SelectProject(selected.Id, selected.Type)
	}

	if err = saveCIProfile(config); err != nil {
		return err
	}

	color := ansi.Color(os.Stdout)
	projectName := response.ProjectName
	if selected != nil {
		projectName = selected.Project
	}
	log.Println(fmt.Sprintf("The Hookdeck CLI is configured on project %s in organization %s\n",
		color.Bold(projectName), color.Bold(response.OrganizationName)))

	return nil
}

// ciLoginWithOrgAPIKey saves an organization API key as the profile's key,
// with the project projectRef names selected, if any.
func ciLoginWithOrgAPIKey(config *configpkg.Config, baseURL *url.URL, apiKey string, inspected *hookdeck.ValidateAPIKeyResponse, projectRef string) error {
	var selected *hookdeck.ValidateAPIKeyResponse
	if projectRef != "" {
		var err error
		selected, err = resolveOrgKeyProject(&hookdeck.Client{
			BaseURL:           baseURL,
			APIKey:            apiKey,
			OrgAPIKey:         true,
			TelemetryDisabled: config.TelemetryDisabled,
		}, projectRef)
		if err != nil {
			return err
		}
	}

	config.Profile.ApplyOrgAPIKey(apiKey)
	if selected != nil {
		config.Profile.SelectProject(selected.ProjectID, configpkg.NormalizeProjectType(firstNonEmpty(selected.ProjectType, configpkg.ModeToType(selected.ProjectMode))))
	}

	if err := saveCIProfile(config); err != nil {
		return err
	}

	color := ansi.Color(os.Stdout)
	if selected != nil {
		log.Println(fmt.Sprintf("The Hookdeck CLI is configured on project %s in organization %s, with an organization API key\n",
			color.Bold(selected.ProjectName), color.Bold(inspected.OrganizationName)))
	} else {
		log.Println(fmt.Sprintf("The Hookdeck CLI is configured for organization %s with an organization API key. No project is selected: run 'hookdeck project use', or pass --project to a command.\n",
			color.Bold(inspected.OrganizationName)))
	}
	return nil
}

// resolveOrgKeyProject finds the project projectRef names and checks that the
// organization key can work in it.
//
// It lists the organization's projects to match a name. A key scoped to some
// projects or some scopes may not be allowed to list them, so a failed list
// falls back to treating projectRef as a project ID. Either way the API is then
// asked about the key in that project, which is what proves the key can reach it.
func resolveOrgKeyProject(client *hookdeck.Client, projectRef string) (*hookdeck.ValidateAPIKeyResponse, error) {
	projectID := strings.TrimSpace(projectRef)
	projects, listErr := client.ListProjects()
	if listErr == nil {
		item, err := project.ResolveProjectRef(projects, projectRef)
		if err != nil {
			return nil, err
		}
		projectID = item.Id
	}

	client.ProjectID = projectID
	inProject, err := client.ValidateAPIKeyForProject(context.Background())
	if err != nil {
		if listErr != nil {
			return nil, fmt.Errorf("could not find --project %q: listing projects failed (%v), and %w", projectRef, listErr, err)
		}
		return nil, err
	}
	return inProject, nil
}

func saveCIProfile(config *configpkg.Config) error {
	if err := config.Profile.SaveProfile(); err != nil {
		return err
	}
	if err := config.Profile.UseProfile(); err != nil {
		return err
	}
	config.RefreshCachedAPIClient()
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// matchBoundCIProject accepts --project for a key bound to one project only when
// it names that project, by ID, by name, or as "Organization/Project".
func matchBoundCIProject(minted hookdeck.CIClient, projectRef string) (*project.ProjectListItem, error) {
	ref := strings.TrimSpace(projectRef)
	if ref == minted.ProjectID || ref == minted.ProjectName ||
		(minted.OrganizationName != "" && ref == minted.OrganizationName+"/"+minted.ProjectName) {
		projectType := configpkg.NormalizeProjectType(minted.ProjectType)
		if projectType == "" {
			projectType = configpkg.ModeToType(minted.ProjectMode)
		}
		return &project.ProjectListItem{
			Id:      minted.ProjectID,
			Org:     minted.OrganizationName,
			Project: minted.ProjectName,
			Type:    projectType,
		}, nil
	}
	return nil, fmt.Errorf("this API key belongs to project %s (%s), so --project can't select %q. Use that project's API key, or an organization API key", minted.ProjectName, minted.ProjectID, ref)
}

func isSSH() bool {
	if os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_CLIENT") != "" {
		return true
	}

	return false
}

func waitForGuestUpgrade(config *configpkg.Config, input io.Reader) error {
	// The third copy of the same branch (#408). Refuse before
	// RefreshGuestSigninLink mints a link for a sign-up nobody can complete:
	// without this, a guest profile with a still-valid key opened a browser
	// window unasked and then polled for four minutes.
	if !stdinIsTerminal() && browserSignInNeedsStdin() {
		return ErrGuestUpgradeNoTerminal
	}

	guestURL := RefreshGuestSigninLink(config)
	if guestURL == "" {
		return fmt.Errorf("unable to create guest sign-up link")
	}

	var s *spinner.Spinner
	if isSSH() || !canOpenBrowser() {
		fmt.Printf("To create a permanent Hookdeck account, please go to: %s\n", guestURL)
		s = ansi.StartNewSpinner("Waiting for account creation...", os.Stdout)
	} else {
		// Reached only with a terminal on stdin (guarded above), so there is
		// someone to press Enter and a terminal to deliver ^C to.
		fmt.Println("Press Enter to open the browser (^C to quit)")
		fmt.Fscanln(input)

		// Printed whether or not the browser opens, for the reason given in
		// waitForLoginSession (#373).
		fmt.Printf("To create a permanent Hookdeck account, please go to: %s\n", guestURL)

		if err := openBrowser(guestURL); err != nil {
			fmt.Println("Could not open the browser for you; use the link above.")
		}

		s = ansi.StartNewSpinner("Waiting for account creation...", os.Stdout)
	}

	response, err := waitForGuestUpgradeCompletion(config)
	if err != nil {
		return err
	}

	config.Profile.ApplyValidateAPIKeyResponse(response, true)

	if err = config.Profile.SaveProfile(); err != nil {
		return err
	}
	if err = config.Profile.UseProfile(); err != nil {
		return err
	}

	config.RefreshCachedAPIClient()

	message := SuccessMessage(response.UserName, response.UserEmail, response.OrganizationName, response.ProjectName, configpkg.IsConsoleProject(response.ProjectType, response.ProjectMode))
	ansi.StopSpinner(s, message, os.Stdout)

	return nil
}

func waitForGuestUpgradeCompletion(config *configpkg.Config) (*hookdeck.ValidateAPIKeyResponse, error) {
	for attempt := 0; attempt < guestUpgradeMaxAttempts; attempt++ {
		response, err := config.GetAPIClient().ValidateAPIKey()
		if err != nil {
			return nil, err
		}
		if !response.UserIsGuest {
			return response, nil
		}
		time.Sleep(guestUpgradePollInterval)
	}

	return nil, fmt.Errorf("exceeded max attempts waiting for guest account creation")
}
