package hookdeck

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type Project struct {
	Id   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	// The fields below come from GET, POST and PUT /projects/{id}. A list for a
	// CLI login sends them too, but nothing that lists reads them.
	OrganizationID string `json:"organization_id,omitempty"`
	Private        bool   `json:"private,omitempty"`
	CreatedAt      string `json:"created_at,omitempty"`
	UpdatedAt      string `json:"updated_at,omitempty"`
}

// ProjectCreateRequest is the body of POST /projects. Type is event_gateway or
// outpost. OrganizationID is required for a CLI login and unnecessary for an
// organization API key, which implies its organization.
type ProjectCreateRequest struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	OrganizationID string `json:"organization_id,omitempty"`
	Private        bool   `json:"private,omitempty"`
}

// ProjectUpdateRequest is the body of PUT /projects/{id}. A nil field is left
// as it is. Private is a pointer so that false, which makes a project public
// again, is sent rather than omitted.
type ProjectUpdateRequest struct {
	Name    *string `json:"name,omitempty"`
	Private *bool   `json:"private,omitempty"`
}

// Project routes by ID belong to the organization, so they are called without
// a project (see withoutProjectScope), like the project list.

// CreateProject creates a project in the caller's organization.
func (c *Client) CreateProject(ctx context.Context, input ProjectCreateRequest) (*Project, error) {
	path, err := apiPath("projects")
	if err != nil {
		return nil, err
	}
	return c.sendProjectRequest(ctx, "POST", path, input)
}

// GetProject returns one project by ID.
func (c *Client) GetProject(ctx context.Context, id string) (*Project, error) {
	path, err := apiPath("projects", id)
	if err != nil {
		return nil, err
	}
	return c.sendProjectRequest(ctx, "GET", path, nil)
}

// UpdateProject changes a project's name or privacy.
func (c *Client) UpdateProject(ctx context.Context, id string, input ProjectUpdateRequest) (*Project, error) {
	path, err := apiPath("projects", id)
	if err != nil {
		return nil, err
	}
	return c.sendProjectRequest(ctx, "PUT", path, input)
}

// DeleteProject deletes a project and everything in it. A CLI login must send
// the project's exact name in the body, or the API answers 400
// PROJECT_NAME_MISMATCH; an API key may send it too, and the CLI always does.
func (c *Client) DeleteProject(ctx context.Context, id, name string) error {
	path, err := apiPath("projects", id)
	if err != nil {
		return err
	}
	data, err := json.Marshal(struct {
		Name string `json:"name"`
	}{name})
	if err != nil {
		return err
	}
	client := c.withoutProjectScope()
	req, err := client.newRequest(ctx, "DELETE", path, data)
	if err != nil {
		return err
	}
	res, err := client.PerformRequest(ctx, req)
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

func (c *Client) sendProjectRequest(ctx context.Context, method, path string, body interface{}) (*Project, error) {
	var data []byte
	if body != nil {
		var err error
		if data, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	client := c.withoutProjectScope()
	req, err := client.newRequest(ctx, method, path, data)
	if err != nil {
		return nil, err
	}
	res, err := client.PerformRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	p := &Project{}
	if _, err := postprocessJsonResponse(res, p); err != nil {
		return nil, fmt.Errorf("failed to parse project response: %w", err)
	}
	return p, nil
}

func (c *Client) ListProjects() ([]Project, error) {
	return c.ListProjectsContext(context.Background())
}

// ListProjectsContext is ListProjects bounded by ctx, for callers that must not
// wait indefinitely on the API.
func (c *Client) ListProjectsContext(ctx context.Context) ([]Project, error) {
	res, err := c.clientForCLIAuthValidate().Get(ctx, APIPathPrefix+"/projects", "", nil)
	if err != nil {
		return []Project{}, err
	}
	if err := checkAndPrintError(res); err != nil {
		return []Project{}, err
	}
	projects := []Project{}
	// A shape mismatch here used to return an empty list and a nil error, so a
	// renamed field or a wrapped envelope read as "you have no projects".
	if _, err := postprocessJsonResponse(res, &projects); err != nil {
		return []Project{}, fmt.Errorf("failed to parse project list response: %w", err)
	}

	c.addOrganizationToNames(ctx, projects)
	return projects, nil
}

// addOrganizationToNames gives project names the "[Organization] Project" form
// when the API sent them without it. It does that for a CLI login, but not for
// an organization API key.
// Without the organization, `project use <org> <project>`, the project picker
// and --project "Org/Project" can't match. All the projects are then in the
// key's one organization, so one lookup names it. If that fails, the names are
// left as they came.
func (c *Client) addOrganizationToNames(ctx context.Context, projects []Project) {
	if len(projects) == 0 {
		return
	}
	for _, p := range projects {
		if strings.HasPrefix(p.Name, "[") && strings.Contains(p.Name, "] ") {
			return
		}
	}
	org, err := c.GetOrganization(ctx)
	if err != nil || org.Name == "" {
		return
	}
	for i := range projects {
		projects[i].Name = "[" + org.Name + "] " + projects[i].Name
	}
}
