package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/hookdeck/hookdeck-cli/pkg/ansi"
	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/project"
)

// ResourceProject is the resource name for shared help text.
const ResourceProject = "project"

// projectJSON is the --output json shape of one project, for create, get and
// update. id, type and current match `project list --output json`: type is
// "gateway" or "outpost", not the API's "event_gateway". name is the project's
// own name, without the "[Organization] " prefix that the list adds.
type projectJSON struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Type           string `json:"type"`
	OrganizationID string `json:"organization_id,omitempty"`
	Private        bool   `json:"private"`
	Current        bool   `json:"current"`
	CreatedAt      string `json:"created_at,omitempty"`
	UpdatedAt      string `json:"updated_at,omitempty"`
}

func toProjectJSON(p *hookdeck.Project) projectJSON {
	return projectJSON{
		ID:             p.Id,
		Name:           p.Name,
		Type:           config.ProjectTypeToJSON(p.Type),
		OrganizationID: p.OrganizationID,
		Private:        p.Private,
		Current:        p.Id == Config.Profile.ProjectId,
		CreatedAt:      p.CreatedAt,
		UpdatedAt:      p.UpdatedAt,
	}
}

// printProject prints one project for people.
func printProject(w io.Writer, p *hookdeck.Project) {
	color := ansi.Color(w)
	fmt.Fprintf(w, "%s (%s)\n", color.Bold(p.Name), p.Id)
	label := config.TypeLabel(config.NormalizeProjectType(p.Type))
	if label == "" {
		label = p.Type
	}
	fmt.Fprintf(w, "  Type:         %s\n", label)
	if p.OrganizationID != "" {
		fmt.Fprintf(w, "  Organization: %s\n", p.OrganizationID)
	}
	fmt.Fprintf(w, "  Private:      %t\n", p.Private)
	if p.Id == Config.Profile.ProjectId {
		fmt.Fprintf(w, "  Current:      yes\n")
	}
	if p.CreatedAt != "" {
		fmt.Fprintf(w, "  Created:      %s\n", p.CreatedAt)
	}
	if p.UpdatedAt != "" {
		fmt.Fprintf(w, "  Updated:      %s\n", p.UpdatedAt)
	}
}

// resolveProjectArg turns a project ID or name into an ID. An ID is used as
// given, which costs no request; a name is looked up in the projects the
// sign-in can list, and a name that matches more than one project is an error
// that lists them by ID.
func resolveProjectArg(ctx context.Context, client *hookdeck.Client, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", errors.New("a project ID or name is required")
	}
	if looksLikeProjectID(ref) {
		return ref, nil
	}
	projects, err := client.ListProjectsContext(ctx)
	if err != nil {
		return "", projectRouteError("list projects", "projects.read", err)
	}
	item, err := project.ResolveProjectRef(projects, ref)
	if err != nil {
		return "", err
	}
	return item.Id, nil
}

// projectRouteError wraps a failure from a project route. Creating, updating,
// deleting and reading a project by ID are organization-level actions, so the
// API refuses a sign-in that is limited to one project, or to some of the
// organization's projects, with a bare 401 or a 403 whose text is about the
// key, not about what to do next. This says what to do: sign in with
// hookdeck login, or use an organization API key that holds the scope.
// scope is the API key scope the action needs.
func projectRouteError(action, scope string, err error) error {
	var apiErr *hookdeck.APIError
	isAPIErr := errors.As(err, &apiErr)
	switch {
	case isAPIErr && apiErr.Code == "INSUFFICIENT_SCOPE":
		return &actionableError{err: fmt.Errorf(
			"failed to %s: this API key doesn't hold the %s scope (%w).\n\n"+
				"Use an organization API key that does, or run hookdeck login",
			action, scope, err)}
	case isAPIErr && (apiErr.Code == "CLI_KEY_LIMITED" || apiErr.Code == "CLI_PROJECT_SCOPED"):
		return &actionableError{err: fmt.Errorf(
			"failed to %s: this sign-in can't manage projects (%w).\n\n"+
				"These commands need hookdeck login, or hookdeck ci with an organization API key that holds the %s scope. "+
				"A key from hookdeck ci with a project API key, and a login key limited to some projects, work in their own projects only. "+
				"If you signed in with hookdeck login, it may have expired: run hookdeck login again",
			action, err, scope)}
	case hookdeck.IsUnauthorizedError(err):
		// The API sends a bare 401 for several different reasons, so the raw
		// status text says nothing useful and is left out.
		return &actionableError{err: fmt.Errorf(
			"failed to %s: the API refused this sign-in for managing projects.\n\n"+
				"These commands need an account that is an admin or owner of the organization, signed in with hookdeck login, "+
				"or hookdeck ci with an organization API key that holds the %s scope. "+
				"They don't work with a project API key from hookdeck ci, or with a login key limited to some projects. "+
				"If your account isn't an admin or owner of the organization, ask one to make the change. "+
				"If you signed in with hookdeck login, it may have expired: run hookdeck login again",
			action, scope)}
	}
	return fmt.Errorf("failed to %s: %w", action, err)
}

// confirmProjectDelete asks the user to type the project's name before it is
// deleted, and returns (true, nil) only when what they type is exactly that
// name. The prompt goes to w, which is stderr in the command, so stdout stays
// clear for output.
//
// Pressing Enter with nothing typed cancels and is not an error. Typing
// anything else is an error, so a script that feeds the wrong name fails
// rather than reading as a cancelled run. With no terminal there is nobody to
// ask, which is also an error: --force is the way to delete without one.
func confirmProjectDelete(w io.Writer, p *hookdeck.Project) (bool, error) {
	if !stdinIsTerminal() {
		return false, errors.New(
			"cannot confirm this action: no terminal is attached.\n" +
				"Re-run with --force to confirm, or run it in an interactive terminal.")
	}
	fmt.Fprintf(w, "\nDelete project %q (%s)?\n", p.Name, p.Id)
	fmt.Fprintln(w, "This permanently deletes the project and everything in it, including its sources, connections, destinations and events. This cannot be undone.")
	fmt.Fprint(w, "Type the project name to confirm: ")

	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	typed := strings.TrimSpace(line)
	if typed == "" {
		fmt.Fprintln(w, "Deletion cancelled.")
		return false, nil
	}
	if typed != strings.TrimSpace(p.Name) {
		return false, fmt.Errorf("the name you typed doesn't match %q. The project was not deleted", p.Name)
	}
	return true, nil
}
