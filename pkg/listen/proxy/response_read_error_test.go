package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hookdeck/hookdeck-cli/pkg/websocket"
)

type eventErrorRenderer struct {
	*recordingRenderer
	eventErr error
}

func (r *eventErrorRenderer) OnEventError(_ string, _ *websocket.Attempt, err error, _ time.Time) {
	r.eventErr = err
}

// The local server can send its status line and then fail before the body is
// complete. Hookdeck and the renderer must still be told the attempt failed.
func TestProcessAttemptReportsResponseBodyReadFailure(t *testing.T) {
	for name, delay := range map[string]time.Duration{
		"fast response":    0,
		"after pending UI": 200 * time.Millisecond,
	} {
		t.Run(name, func(t *testing.T) {
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(delay)
				// Promise more bytes than are sent, so the connection is cut mid-body.
				w.Header().Set("Content-Length", "100")
				_, _ = w.Write([]byte("partial"))
			}))
			t.Cleanup(local.Close)

			messages := make(chan []byte, 1)
			hookdeckWS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := (&ws.Upgrader{}).Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				for {
					_, msg, err := conn.ReadMessage()
					if err != nil {
						return
					}
					messages <- msg
				}
			}))
			t.Cleanup(hookdeckWS.Close)

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			client := websocket.NewClient("ws"+strings.TrimPrefix(hookdeckWS.URL, "http"), "ws_test", "sk_test_123456789012", "tm_test", nil, "", &websocket.Config{NoWSS: true})
			go client.Run(ctx)

			target, err := url.Parse(local.URL)
			require.NoError(t, err)
			renderer := &eventErrorRenderer{recordingRenderer: newRecordingRenderer()}
			p := New(&Config{URL: target, NoHealthcheck: true}, nil, renderer)
			p.setWebSocketClient(client)

			p.processAttempt(websocket.IncomingMessage{Attempt: &websocket.Attempt{
				Body: websocket.AttemptBody{Path: "/webhooks", EventID: "evt_test", AttemptId: "atm_test", Request: websocket.AttemptRequest{
					Method: http.MethodPost, DataString: "{}", Headers: json.RawMessage(`{}`),
				}},
			}})

			assert.ErrorContains(t, renderer.eventErr, "unexpected EOF")

			select {
			case msg := <-messages:
				assert.JSONEq(t, `{"event":"attempt_response","body":{"attempt_id":"atm_test","error":true}}`, string(msg))
			case <-time.After(5 * time.Second):
				t.Fatal("Hookdeck was never told the attempt failed")
			}
		})
	}
}
