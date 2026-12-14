package project

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

var resolveFixture = []hookdeck.Project{
	{Id: "tm_prod", Name: "[Acme] Production", Type: "gateway"},
	{Id: "tm_stage", Name: "[Acme] Staging", Type: "outpost"},
	{Id: "tm_other_stage", Name: "[Globex] Staging", Type: "gateway"},
}

func TestResolveProjectRef(t *testing.T) {
	cases := []struct {
		ref, wantID string
	}{
		{"tm_stage", "tm_stage"},
		{"Production", "tm_prod"},
		{"Acme/Staging", "tm_stage"},
		{"Globex/Staging", "tm_other_stage"},
		{"  tm_prod ", "tm_prod"},
	}
	for _, tc := range cases {
		t.Run(tc.ref, func(t *testing.T) {
			item, err := ResolveProjectRef(resolveFixture, tc.ref)
			require.NoError(t, err)
			assert.Equal(t, tc.wantID, item.Id)
		})
	}
}

// Negative controls: a name that matches nothing, and one that matches two
// projects, must fail rather than fall back to some project.
func TestResolveProjectRef_Refusals(t *testing.T) {
	_, err := ResolveProjectRef(resolveFixture, "production")
	require.Error(t, err, "match is case-sensitive, like project use")
	assert.Contains(t, err.Error(), "not found")

	_, err = ResolveProjectRef(resolveFixture, "tm_bogus")
	require.Error(t, err)

	_, err = ResolveProjectRef(resolveFixture, "Staging")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tm_stage")
	assert.Contains(t, err.Error(), "tm_other_stage")

	_, err = ResolveProjectRef(resolveFixture, "")
	require.Error(t, err)
}

func TestCanSwitchProjects(t *testing.T) {
	assert.True(t, CanSwitchProjects(&hookdeck.ValidateAPIKeyResponse{UserID: "usr_1", ProjectID: "tm_1"}))
	assert.True(t, CanSwitchProjects(&hookdeck.ValidateAPIKeyResponse{OrgLevel: true}))
	assert.False(t, CanSwitchProjects(&hookdeck.ValidateAPIKeyResponse{ProjectID: "tm_1"}), "a project-bound hookdeck ci key")
	assert.False(t, CanSwitchProjects(nil))
}
