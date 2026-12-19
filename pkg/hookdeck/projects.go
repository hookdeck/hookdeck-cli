package hookdeck

import (
	"context"
	"fmt"
	"strings"
)

type Project struct {
	Id   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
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
