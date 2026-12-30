package listen

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

func newListenTestClient(t *testing.T, handler http.HandlerFunc) *hookdeck.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	baseURL, _ := url.Parse(server.URL)
	return &hookdeck.Client{BaseURL: baseURL, APIKey: "test-api-key"}
}

func writeJSON(t *testing.T, w http.ResponseWriter, v interface{}) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Fatal(err)
	}
}

func page(models interface{}, next string) map[string]interface{} {
	pagination := map[string]interface{}{"order_by": "created_at", "dir": "desc", "limit": 255}
	if next != "" {
		pagination["next"] = next
	} else {
		pagination["next"] = nil
	}
	return map[string]interface{}{"models": models, "pagination": pagination}
}

// The connection list is paginated, newest first. A source whose CLI
// connection is older than a page of other connections must still be found,
// not recreated (which the API rejects with 409 because the name exists).
func TestGetConnectionsReadsEveryPage(t *testing.T) {
	httpConn := map[string]interface{}{
		"id": "web_http", "name": "prod",
		"source":      map[string]interface{}{"id": "src_1", "name": "stripe"},
		"destination": map[string]interface{}{"id": "des_http", "name": "prod-http", "type": "HTTP", "config": map[string]interface{}{"url": "https://example.com"}},
	}
	cliConn := map[string]interface{}{
		"id": "web_cli", "name": "cli-stripe",
		"source":      map[string]interface{}{"id": "src_1", "name": "stripe"},
		"destination": map[string]interface{}{"id": "des_cli", "name": "cli-stripe", "type": "CLI", "config": map[string]interface{}{"path": "/"}},
	}

	var created bool
	client := newListenTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			created = true
			w.WriteHeader(http.StatusConflict)
			writeJSON(t, w, map[string]interface{}{"message": "Resource already exists"})
			return
		}
		switch r.URL.Query().Get("next") {
		case "":
			writeJSON(t, w, page([]interface{}{httpConn}, "cursor_2"))
		case "cursor_2":
			writeJSON(t, w, page([]interface{}{cliConn}, ""))
		default:
			t.Errorf("unexpected cursor %q", r.URL.Query().Get("next"))
		}
	})

	sources := []*hookdeck.Source{{ID: "src_1", Name: "stripe"}}
	connections, err := getConnections(client, sources, "", false, "")
	if err != nil {
		t.Fatalf("getConnections: %v", err)
	}
	if created {
		t.Error("created a new connection although a CLI connection exists on a later page")
	}
	if len(connections) != 1 || connections[0].ID != "web_cli" {
		t.Fatalf("got %d connections, want the CLI connection web_cli", len(connections))
	}
}

// listen '*' must listen to every source, not only the first page of them.
func TestGetSourcesAllReadsEveryPage(t *testing.T) {
	client := newListenTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("next") {
		case "":
			writeJSON(t, w, page([]interface{}{map[string]interface{}{"id": "src_1", "name": "one"}}, "cursor_2"))
		case "cursor_2":
			writeJSON(t, w, page([]interface{}{map[string]interface{}{"id": "src_2", "name": "two"}}, ""))
		default:
			t.Errorf("unexpected cursor %q", r.URL.Query().Get("next"))
		}
	})

	sources, err := getSources(client, []string{"*"})
	if err != nil {
		t.Fatalf("getSources: %v", err)
	}
	if len(sources) != 2 {
		t.Fatalf("got %d sources, want 2", len(sources))
	}
}
