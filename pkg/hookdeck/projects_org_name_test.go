package hookdeck

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// For an org-level `hookdeck ci` key the API sends project names without the
// "[Organization] " prefix it gives a CLI login. The client adds it, so
// `project use <org> <project>` and --project "Org/Project" match either way.
func TestListProjects_addsOrganizationToNames(t *testing.T) {
	cases := []struct {
		name      string
		list      string
		orgStatus int
		want      []string
		wantOrgs  int
	}{
		{
			name:      "names without the organization",
			list:      `[{"id":"tm_1","name":"Production","type":"event_gateway"},{"id":"tm_2","name":"Staging","type":"outpost"}]`,
			orgStatus: http.StatusOK,
			want:      []string{"[Acme] Production", "[Acme] Staging"},
			wantOrgs:  1,
		},
		{
			name:     "names a CLI login gets are left alone, with no extra request",
			list:     `[{"id":"tm_1","name":"[Acme] Production","type":"event_gateway"}]`,
			want:     []string{"[Acme] Production"},
			wantOrgs: 0,
		},
		{
			name:      "the organization can't be read: names as they came",
			list:      `[{"id":"tm_1","name":"Production","type":"event_gateway"}]`,
			orgStatus: http.StatusUnauthorized,
			want:      []string{"Production"},
			wantOrgs:  1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orgHits := 0
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/projects"):
					_, _ = w.Write([]byte(tc.list))
				case strings.HasSuffix(r.URL.Path, "/organizations/current"):
					orgHits++
					assert.Empty(t, r.Header.Get("X-Hookdeck-Team-ID"))
					w.WriteHeader(tc.orgStatus)
					_, _ = w.Write([]byte(`{"id":"org_1","name":"Acme"}`))
				default:
					t.Fatalf("unexpected request %s", r.URL.Path)
				}
			}))
			t.Cleanup(ts.Close)
			base, _ := url.Parse(ts.URL)
			client := &Client{BaseURL: base, APIKey: "hk_test_key_123456789", ProjectID: "tm_1"}

			projects, err := client.ListProjects()
			require.NoError(t, err)
			var names []string
			for _, p := range projects {
				names = append(names, p.Name)
			}
			assert.Equal(t, tc.want, names)
			assert.Equal(t, tc.wantOrgs, orgHits)
		})
	}
}
