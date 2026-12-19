package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/project"
)

// projectFlagUsage is the help for the root --project flag.
const projectFlagUsage = "Project ID or name to run this command in, instead of the selected project. Not saved: the next command uses the selected project again"

// applyProjectFlag runs after config is loaded (cobra.OnInitialize). The flag is
// resolved before any command runs, so every request the command makes, through
// either API client, goes to the named project.
//
// It exits on failure, as InitConfig does: a command that ran against the
// selected project after --project named another one would act on the wrong
// project. The error goes through reportExecuteError, as a failed command's
// does, so it reaches the same stream and gets the same message mapping.
func applyProjectFlag() {
	if Config.ProjectFlag == "" {
		return
	}
	if err := resolveProjectFlag(&Config); err != nil {
		reportExecuteError(rootCmd, err)
	}
}

// resolveProjectFlag turns --project into a project ID and type, and selects it
// for this invocation only (Profile.OverrideProject).
//
// The value is looked up in the projects the key can list, by ID or name. A key
// that `hookdeck ci` made from a project API key can't list projects, and the
// API ignores the project header for it, running every request in the key's
// own project. So for that key --project must name its own project; any other
// is refused here rather than silently ignored.
func resolveProjectFlag(cfg *config.Config) error {
	ref := strings.TrimSpace(cfg.ProjectFlag)
	if ref == "" {
		return fmt.Errorf("--project needs a project ID or name")
	}
	if err := cfg.Profile.ValidateAPIKey(); err != nil {
		return fmt.Errorf("--project needs a signed-in CLI (hookdeck login or hookdeck ci): %w", err)
	}

	projects, listErr := cfg.GetAPIClient().ListProjects()
	if listErr != nil {
		return resolveProjectFlagForBoundKey(cfg, ref, listErr)
	}

	item, err := project.ResolveProjectRef(projects, ref)
	if err != nil {
		return err
	}
	cfg.Profile.OverrideProject(item.Id, item.Type)
	cfg.RefreshCachedAPIClient()
	return nil
}

// resolveProjectFlagForBoundKey handles a key that could not list projects. If
// the key is bound to one project, --project may name only that one. An
// organization API key whose scopes don't let it list projects may still work
// in some: --project is then taken as a project ID, and accepted if the API says
// the key can reach it. Otherwise the listing error is the answer.
func resolveProjectFlagForBoundKey(cfg *config.Config, ref string, listErr error) error {
	resp, err := cfg.GetAPIClient().ValidateAPIKey()
	if err == nil && resp.OrgLevel {
		return resolveProjectFlagByID(cfg, ref, listErr)
	}
	if err != nil || resp.ProjectID == "" {
		return fmt.Errorf("could not list projects to find --project %q: %w", ref, listErr)
	}
	if ref != resp.ProjectID && ref != resp.ProjectName &&
		!(resp.OrganizationName != "" && ref == resp.OrganizationName+"/"+resp.ProjectName) {
		return fmt.Errorf("this CLI key works only in project %s (%s), so --project can't select %q. Keys from hookdeck ci with a project API key are bound to that project", resp.ProjectName, resp.ProjectID, ref)
	}
	projectType := config.NormalizeProjectType(resp.ProjectType)
	if projectType == "" {
		projectType = config.ModeToType(resp.ProjectMode)
	}
	cfg.Profile.OverrideProject(resp.ProjectID, projectType)
	cfg.RefreshCachedAPIClient()
	return nil
}

// resolveProjectFlagByID selects ref as a project ID for an organization API key
// that can't list projects, once the API confirms the key can reach it.
func resolveProjectFlagByID(cfg *config.Config, ref string, listErr error) error {
	probe := cfg.GetAPIClient().WithTelemetry(cfg.GetAPIClient().Telemetry)
	probe.ProjectID = ref
	inProject, err := probe.ValidateAPIKeyForProject(context.Background())
	if err != nil {
		return fmt.Errorf("could not find --project %q: listing projects failed (%v), and %w", ref, listErr, err)
	}
	projectType := config.NormalizeProjectType(inProject.ProjectType)
	if projectType == "" {
		projectType = config.ModeToType(inProject.ProjectMode)
	}
	cfg.Profile.OverrideProject(inProject.ProjectID, projectType)
	cfg.RefreshCachedAPIClient()
	return nil
}

// explainProjectUnreachable keeps the message of a hookdeck.ProjectUnreachableError.
// It wraps a 401, which Execute would otherwise replace with "your API key is
// invalid or expired".
func explainProjectUnreachable(err error) error {
	var unreachable *hookdeck.ProjectUnreachableError
	if errors.As(err, &unreachable) {
		return &actionableError{err: err}
	}
	return err
}

// looksLikeProjectID reports whether ref has the shape of a project ID. The API
// calls projects teams, and their IDs start with tm_.
func looksLikeProjectID(ref string) bool {
	return strings.HasPrefix(ref, "tm_")
}

// errOrgLevelKeyNoProject is the answer for a command that needs a project when
// the CLI holds an organization API key and none is selected.
var errOrgLevelKeyNoProject = errors.New("no project selected. This CLI uses an organization API key, which has no project of its own: run 'hookdeck project use' to select one, or pass --project <id or name>")

// requireProjectForOrgLevelKey fails early when the stored key is an
// organization API key and no project is selected. Without it the API answers
// 401 PROJECT_REQUIRED partway through the command. A login key with no project
// is left alone: the API picks its project, as before.
func requireProjectForOrgLevelKey(cfg *config.Config) error {
	if cfg.Profile.IsOrgAPIKey() && cfg.Profile.ProjectId == "" {
		return errOrgLevelKeyNoProject
	}
	return nil
}
