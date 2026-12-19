package project

import (
	"fmt"
	"sort"
	"strings"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// ResolveProjectRef finds the project that ref names among the projects the key
// can list: by ID first, then by project name. A name matches the project part
// of "[Organization] Project", case-sensitively, the way `project use <org>
// <project>` matches. "Organization/Project" also works, for a login that sees
// more than one organization with a project of the same name.
//
// A name that matches more than one project is an error that lists them by ID,
// because guessing would run the command against the wrong project.
func ResolveProjectRef(projects []hookdeck.Project, ref string) (ProjectListItem, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ProjectListItem{}, fmt.Errorf("--project needs a project ID or name")
	}
	items := NormalizeProjects(projects, "")
	for _, it := range items {
		if it.Id == ref {
			return it, nil
		}
	}

	var matches []ProjectListItem
	for _, it := range items {
		if it.Project == ref || (it.Org != "" && it.Org+"/"+it.Project == ref) {
			matches = append(matches, it)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return ProjectListItem{}, fmt.Errorf("project %q not found. Run 'hookdeck project list' to see the projects this key can use", ref)
	}
	lines := make([]string, len(matches))
	for i, m := range matches {
		lines[i] = fmt.Sprintf("  %s  %s", m.Id, m.DisplayLine())
	}
	sort.Strings(lines)
	return ProjectListItem{}, fmt.Errorf("%d projects are named %q; pass the project ID instead:\n%s", len(matches), ref, strings.Join(lines, "\n"))
}
