package proxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io/ioutil"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/listen/forwardurl"
	"github.com/hookdeck/hookdeck-cli/pkg/listen/healthcheck"
	"github.com/hookdeck/hookdeck-cli/pkg/websocket"
)

const (
	healthyCheckInterval   = 15 * time.Second // Check every 15s when server is healthy
	unhealthyCheckInterval = 5 * time.Second  // Check every 5s when server is unhealthy
)

// The retry budget for a session that has never connected, and the fixed delay
// between those first attempts. Vars rather than consts only so a test can
// drive Run to its give-up path in milliseconds instead of twenty seconds;
// nothing in the CLI changes them.
var (
	maxConnectAttempts    = 10
	fixedConnectBackoffMS = 2000
)

// Config provides the configuration of a Proxy
type Config struct {
	// DeviceName is the name of the device sent to Hookdeck to help identify the device
	DeviceName string
	// Key is the API key used to authenticate with Hookdeck
	Key              string
	ProjectID        string
	ProjectType      string
	URL              *url.URL
	APIBaseURL       string
	DashboardBaseURL string
	InspectBaseURL   string
	WSBaseURL        string
	Log              *log.Logger
	// Force use of unencrypted ws:// protocol instead of wss://
	NoWSS    bool
	Insecure bool
	// Disable periodic health checks of the local server
	NoHealthcheck bool
	// Output mode: interactive, compact, quiet
	Output   string
	GuestURL string
	// MaxConnections allows tuning the maximum concurrent connections per host.
	// Default: 50 concurrent connections
	// This can be increased for high-volume testing scenarios where the local
	// endpoint can handle more concurrent requests.
	// Example: Set to 100+ when load testing with many parallel webhooks.
	// Warning: Setting this too high may cause resource exhaustion.
	MaxConnections int
	// Filters for this CLI session
	Filters *hookdeck.SessionFilters
	// APIClient is the shared API client (from config.GetAPIClient)
	APIClient *hookdeck.Client
}

// A Proxy opens a websocket connection with Hookdeck, listens for incoming
// webhook events, forwards them to the local endpoint and sends the response
// back to Hookdeck.
type Proxy struct {
	cfg         *Config
	connections []*hookdeck.Connection
	// webSocketClient is reassigned by Run's reconnect loop and read from other goroutines
	// (signal handler, event handlers). Always access it through currentWebSocketClient /
	// setWebSocketClient.
	webSocketClient   *websocket.Client
	webSocketClientMu sync.Mutex
	connectionTimer   *time.Timer
	httpClient        *http.Client
	transport         *http.Transport
	activeRequests    int32
	maxConnWarned     bool // Track if we've warned about connection limit
	renderer          Renderer

	// Server health monitoring
	serverHealthy atomic.Bool
}

func withSIGTERMCancel(ctx context.Context, onCancel func()) context.Context {
	ctx, cancel := context.WithCancel(ctx)

	interruptCh := make(chan os.Signal, 1)
	signal.Notify(interruptCh, os.Interrupt, syscall.SIGTERM)

	go func() {
		<-interruptCh
		onCancel()
		cancel()
	}()
	return ctx
}

// currentWebSocketClient returns the active websocket client (nil before the first connect).
// Guards against the reconnect loop reassigning the client while another goroutine reads it.
func (p *Proxy) currentWebSocketClient() *websocket.Client {
	p.webSocketClientMu.Lock()
	defer p.webSocketClientMu.Unlock()
	return p.webSocketClient
}

func (p *Proxy) setWebSocketClient(client *websocket.Client) {
	p.webSocketClientMu.Lock()
	defer p.webSocketClientMu.Unlock()
	p.webSocketClient = client
}

// Run manages the connection to Hookdeck.
// The connection is established in phases:
//   - Create a new CLI session
//   - Create a new websocket connection
func (p *Proxy) Run(parentCtx context.Context) error {
	nAttempts := 0

	// Track whether or not we have connected successfully.
	// Once we have connected we no longer limit the number
	// of connection attempts that will be made and will retry
	// until the connection is successful or the user terminates
	// the program.
	// Atomic: written by the per-attempt connection monitor goroutine below and
	// read by canConnect on this goroutine.
	var hasConnectedOnce atomic.Bool
	canConnect := func() bool {
		if hasConnectedOnce.Load() {
			return true
		} else {
			return nAttempts < maxConnectAttempts
		}
	}

	// Set before the websocket is stopped below, so the reconnect loop can tell an
	// intentional shutdown from a real disconnect. Stopping the client closes its
	// NotifyExpired channel, which would otherwise race the context cancellation and
	// make the loop announce "Connection lost, reconnecting..." as the CLI exits.
	var shuttingDown atomic.Bool

	signalCtx := withSIGTERMCancel(parentCtx, func() {
		log.WithFields(log.Fields{
			"prefix": "proxy.Proxy.Run",
		}).Debug("Ctrl+C received, cleaning up...")

		shuttingDown.Store(true)

		// Send a clean WebSocket close (1000) before the context is
		// cancelled. This lets the server tombstone the session
		// immediately instead of holding it for the 2-minute grace
		// window, so subsequent events don't get routed to a
		// disconnected CLI and old sessions don't pile up.
		if wsClient := p.currentWebSocketClient(); wsClient != nil {
			wsClient.Stop()
		}
	})

	// Notify renderer we're connecting
	p.renderer.OnConnecting()

	session, err := p.createSession(signalCtx)
	if err != nil {
		p.renderer.OnError(err)
		p.renderer.Cleanup()
		return fmt.Errorf("error while authenticating with Hookdeck: %v", err)
	}

	if session.Id == "" {
		p.renderer.OnError(fmt.Errorf("error while starting a new session"))
		p.renderer.Cleanup()
		return fmt.Errorf("error while starting a new session")
	}

	// Build session data to send on every connect/reconnect so the server
	// can recreate the session if it expired in Redis.
	var connectionIDs []string
	for _, connection := range p.connections {
		connectionIDs = append(connectionIDs, connection.ID)
	}

	var filtersJSON string
	if p.cfg.Filters != nil {
		if b, err := json.Marshal(p.cfg.Filters); err == nil {
			filtersJSON = string(b)
		}
	}

	// Main loop to keep attempting to connect to Hookdeck once
	// we have created a session.
	for canConnect() {
		wsClient := websocket.NewClient(
			p.cfg.WSBaseURL,
			session.Id,
			p.cfg.Key,
			p.cfg.ProjectID,
			connectionIDs,
			filtersJSON,
			&websocket.Config{
				Log:          p.cfg.Log,
				NoWSS:        p.cfg.NoWSS,
				EventHandler: websocket.EventHandlerFunc(p.processAttempt),
			},
		)
		p.setWebSocketClient(wsClient)

		// Monitor the websocket for connection
		go func() {
			<-wsClient.Connected()
			p.renderer.OnConnected()

			// Only start health monitoring on first successful connection to prevent
			// goroutine leaks on reconnects. The compare-and-swap ensures that even
			// if the websocket reconnects multiple times (which happens in the Run()
			// loop, each attempt spawning its own monitor goroutine), we only spawn
			// the health monitor goroutine once.
			if hasConnectedOnce.CompareAndSwap(false, true) {
				// Skip health monitoring if disabled via --no-healthcheck flag
				if p.cfg.NoHealthcheck {
					// Assume server is healthy when healthchecks are disabled
					p.serverHealthy.Store(true)
				} else {
					// Perform initial health check and notify renderer immediately
					healthy, err := checkServerHealth(p.cfg.URL, 3*time.Second, p.cfg.Insecure)
					p.serverHealthy.Store(healthy)
					p.renderer.OnServerHealthChanged(healthy, err)

					// Start health check monitor after initial check
					go p.startHealthCheckMonitor(signalCtx, p.cfg.URL)
				}
			}
		}()

		// Run the websocket in the background
		go wsClient.Run(signalCtx)
		nAttempts++

		// Block until ctrl+c, renderer quit, or websocket connection is interrupted
		select {
		case <-signalCtx.Done():
			// The clean close (Stop) already ran in the withSIGTERMCancel callback,
			// before the context was cancelled.
			return nil
		case <-p.renderer.Done():
			// Renderer stopped: either the user quit (q/Ctrl-C), or it failed to
			// start. Err() distinguishes the two — a failure must surface as a
			// non-zero exit rather than a silent success with no tunnel (#333).
			wsClient.Stop()
			p.renderer.Cleanup()
			return p.renderer.Err()
		case <-wsClient.NotifyExpired:
			// Stopping the client on shutdown closes NotifyExpired, so this case can
			// win the race against signalCtx.Done(). That's an intentional exit, not a
			// dropped connection — don't tell the user we're reconnecting.
			if shuttingDown.Load() {
				p.renderer.Cleanup()
				return nil
			}

			// Hookdeck won't let this key connect again (revoked, no access to the
			// project, MFA required). Retrying would loop forever, so stop and say why.
			if accessErr := wsClient.AccessEndedErr(); accessErr != nil {
				p.renderer.OnConnectionFailed(accessErr)
				p.renderer.Cleanup()
				return accessErr
			}

			p.renderer.OnDisconnected()
			// If this attempt connected successfully before dropping (e.g. a
			// routine server deploy closing with 1001), reset the counter so
			// backoff reflects consecutive failures, not lifetime reconnects.
			// Without this, a long-running CLI drifts toward the maximum
			// backoff even though every reconnect succeeds immediately.
			if wsClient.HasConnected() {
				nAttempts = 0
			}
			if !canConnect() {
				// Report the reason, not just the count. Without this the user is
				// told the CLI gave up but not whether it was DNS, a refused
				// connection, a proxy, or a rejected session — and the reason is
				// only logged at debug level.
				var giveUpErr error
				if connectErr := wsClient.LastConnectErr(); connectErr != nil {
					giveUpErr = fmt.Errorf("Could not connect. Terminating after %d failed attempts to establish a connection. Last error: %v", nAttempts, connectErr)
				} else {
					giveUpErr = fmt.Errorf("Could not connect. Terminating after %d failed attempts to establish a connection.", nAttempts)
				}
				// Say so in the renderer before tearing it down. The interactive
				// renderer otherwise spends the whole attempt budget looking live
				// and then vanishes (#399).
				p.renderer.OnConnectionFailed(giveUpErr)
				p.renderer.Cleanup()
				return giveUpErr
			}
		}

		// Add backoff delay between all retry attempts
		if canConnect() {
			var sleepDurationMS int

			if nAttempts <= maxConnectAttempts {
				// First 10 attempts: use a fixed 2 second delay
				sleepDurationMS = fixedConnectBackoffMS
			} else {
				// After max attempts: exponential backoff, maximum of 10 second intervals
				attemptsOverMax := float64(nAttempts - maxConnectAttempts)
				sleepDurationMS = int(math.Round(math.Min(100, math.Pow(attemptsOverMax, 2)) * 100))
			}

			log.WithField(
				"prefix", "proxy.Proxy.Run",
			).Debugf(
				"Connect backoff (%dms)", sleepDurationMS,
			)

			// Reset the timer to the next duration
			p.connectionTimer.Stop()
			p.connectionTimer.Reset(time.Duration(sleepDurationMS) * time.Millisecond)

			// Block until the timer completes or we get interrupted by the user
			select {
			case <-p.connectionTimer.C:
			case <-signalCtx.Done():
				p.connectionTimer.Stop()
				return nil
			}
		}
	}

	if wsClient := p.currentWebSocketClient(); wsClient != nil {
		wsClient.Stop()
	}

	// Clean up renderer
	p.renderer.Cleanup()

	log.WithFields(log.Fields{
		"prefix": "proxy.Proxy.Run",
	}).Debug("Bye!")

	return nil
}

func (p *Proxy) createSession(ctx context.Context) (hookdeck.Session, error) {
	var session hookdeck.Session
	var err error

	client := p.cfg.APIClient

	var connectionIDs []string
	for _, connection := range p.connections {
		connectionIDs = append(connectionIDs, connection.ID)
	}

	for i := 0; i <= 5; i++ {
		session, err = client.CreateSession(hookdeck.CreateSessionInput{
			ConnectionIds: connectionIDs,
			Filters:       p.cfg.Filters,
		})

		if err == nil {
			return session, nil
		}

		select {
		case <-ctx.Done():
			return session, errors.New("canceled by context")
		case <-time.After(1 * time.Second):
		}
	}

	return session, err
}

func (p *Proxy) processAttempt(msg websocket.IncomingMessage) {
	if msg.Attempt == nil {
		p.cfg.Log.Debug("WebSocket specified for Events received unexpected event")
		return
	}

	webhookEvent := msg.Attempt
	eventID := webhookEvent.Body.EventID

	p.cfg.Log.WithFields(log.Fields{
		"prefix": "proxy.Proxy.processAttempt",
	}).Debugf("Processing webhook event")

	url := forwardurl.Build(p.cfg.URL, webhookEvent.Body.Path)

	// Create request with context for timeout control
	timeout := webhookEvent.Body.Request.Timeout
	if timeout == 0 {
		timeout = 1000 * 30
	}

	// Track active requests
	atomic.AddInt32(&p.activeRequests, 1)
	defer atomic.AddInt32(&p.activeRequests, -1)

	activeCount := atomic.LoadInt32(&p.activeRequests)

	// Calculate warning thresholds proportionally to max connections
	maxConns := int32(p.transport.MaxConnsPerHost)
	warningThreshold := int32(float64(maxConns) * 0.8) // Warn at 80% capacity
	resetThreshold := int32(float64(maxConns) * 0.6)   // Reset warning at 60% capacity

	// Warn when approaching connection limit
	if activeCount > warningThreshold && !p.maxConnWarned {
		p.maxConnWarned = true
		p.renderer.OnConnectionWarning(activeCount, p.transport.MaxConnsPerHost)
	} else if activeCount < resetThreshold && p.maxConnWarned {
		// Reset warning flag when load decreases
		p.maxConnWarned = false
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, webhookEvent.Body.Request.Method, url, nil)
	if err != nil {
		p.renderer.OnEventError(eventID, webhookEvent, err, time.Now())
		return
	}
	x := make(map[string]json.RawMessage)
	err = json.Unmarshal(webhookEvent.Body.Request.Headers, &x)
	if err != nil {
		p.renderer.OnEventError(eventID, webhookEvent, err, time.Now())
		return
	}

	for key, value := range x {
		unquoted_value, _ := strconv.Unquote(string(value))
		req.Header.Set(key, unquoted_value)
	}

	// Binary bodies (data_base64) are forwarded as the original bytes, with the
	// original Content-Type (multipart boundary included) already set above.
	// net/http ignores Content-Length in req.Header and uses ContentLength.
	body, err := webhookEvent.Body.Request.Body()
	if err != nil {
		p.renderer.OnEventError(eventID, webhookEvent, fmt.Errorf("decoding binary request body: %w", err), time.Now())
		// Fail the attempt now rather than leave Hookdeck waiting for its timeout.
		if wsClient := p.currentWebSocketClient(); wsClient != nil {
			wsClient.SendMessage(&websocket.OutgoingMessage{
				ErrorAttemptResponse: &websocket.ErrorAttemptResponse{
					Event: "attempt_response",
					Body: websocket.ErrorAttemptBody{
						AttemptId: webhookEvent.Body.AttemptId,
						Error:     true,
					},
				}})
		}
		return
	}
	req.Body = ioutil.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))

	// For interactive mode: start 100ms timer and HTTP request concurrently
	requestStartTime := time.Now()

	// Channel to receive HTTP response or error
	type httpResult struct {
		res *http.Response
		err error
	}
	responseCh := make(chan httpResult, 1)

	// Make HTTP request in goroutine
	go func() {
		res, err := p.httpClient.Do(req)
		responseCh <- httpResult{res: res, err: err}
	}()

	// For interactive mode, wait 100ms before showing pending event
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()

	var eventShown bool
	var result httpResult

	select {
	case result = <-responseCh:
		// Response came back within 100ms - show final event immediately
		timer.Stop()
		if result.err != nil {
			p.renderer.OnEventError(eventID, webhookEvent, result.err, requestStartTime)
			p.currentWebSocketClient().SendMessage(&websocket.OutgoingMessage{
				ErrorAttemptResponse: &websocket.ErrorAttemptResponse{
					Event: "attempt_response",
					Body: websocket.ErrorAttemptBody{
						AttemptId: webhookEvent.Body.AttemptId,
						Error:     true,
					},
				}})
		} else {
			p.processEndpointResponse(eventID, webhookEvent, result.res, requestStartTime)
			result.res.Body.Close()
		}
		return

	case <-timer.C:
		// 100ms passed - show pending event (interactive mode only)
		eventShown = true
		p.renderer.OnEventPending(eventID, webhookEvent, requestStartTime)

		// Wait for HTTP response to complete
		result = <-responseCh
	}

	// If we showed pending event, now handle the final result
	if eventShown {
		if result.err != nil {
			p.renderer.OnEventError(eventID, webhookEvent, result.err, requestStartTime)
			p.currentWebSocketClient().SendMessage(&websocket.OutgoingMessage{
				ErrorAttemptResponse: &websocket.ErrorAttemptResponse{
					Event: "attempt_response",
					Body: websocket.ErrorAttemptBody{
						AttemptId: webhookEvent.Body.AttemptId,
						Error:     true,
					},
				}})
		} else {
			p.processEndpointResponse(eventID, webhookEvent, result.res, requestStartTime)
			result.res.Body.Close()
		}
	}
}

func (p *Proxy) processEndpointResponse(eventID string, webhookEvent *websocket.Attempt, resp *http.Response, requestStartTime time.Time) {
	buf, err := ioutil.ReadAll(resp.Body)
	if err != nil {
		log.Errorf("Failed to read response from endpoint, error = %v\n", err)
		p.renderer.OnEventError(eventID, webhookEvent, fmt.Errorf("reading response from endpoint: %w", err), requestStartTime)
		if wsClient := p.currentWebSocketClient(); wsClient != nil {
			wsClient.SendMessage(&websocket.OutgoingMessage{
				ErrorAttemptResponse: &websocket.ErrorAttemptResponse{
					Event: "attempt_response",
					Body: websocket.ErrorAttemptBody{
						AttemptId: webhookEvent.Body.AttemptId,
						Error:     true,
					},
				}})
		}
		return
	}

	// Calculate response duration
	responseDuration := time.Since(requestStartTime)

	// Prepare response headers
	responseHeaders := make(map[string][]string)
	for key, values := range resp.Header {
		responseHeaders[key] = values
	}

	// Call renderer with response data
	p.renderer.OnEventComplete(eventID, webhookEvent, &EventResponse{
		StatusCode: resp.StatusCode,
		Headers:    responseHeaders,
		Body:       string(buf),
		Duration:   responseDuration,
	}, requestStartTime)

	// Send response back to Hookdeck
	if wsClient := p.currentWebSocketClient(); wsClient != nil {
		wsClient.SendMessage(&websocket.OutgoingMessage{
			AttemptResponse: &websocket.AttemptResponse{
				Event: "attempt_response",
				Body: websocket.AttemptResponseBody{
					AttemptId: webhookEvent.Body.AttemptId,
					CLIPath:   webhookEvent.Body.Path,
					Status:    resp.StatusCode,
					Data:      string(buf),
				},
			}})
	}
}

// checkServerHealth is a simple wrapper around the healthcheck package's CheckServerHealth
func checkServerHealth(targetURL *url.URL, timeout time.Duration, insecure bool) (bool, error) {
	result := healthcheck.CheckServerHealth(targetURL, timeout, insecure)
	return result.Healthy, result.Error
}

// startHealthCheckMonitor runs periodic health checks in the background
func (p *Proxy) startHealthCheckMonitor(ctx context.Context, targetURL *url.URL) {
	// Determine initial interval based on current server health state
	initialInterval := healthyCheckInterval
	if !p.serverHealthy.Load() {
		// Server is unhealthy, check more frequently
		initialInterval = unhealthyCheckInterval
	}

	ticker := time.NewTicker(initialInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Perform health check
			healthy, err := checkServerHealth(targetURL, 3*time.Second, p.cfg.Insecure)

			// Only notify on state changes, atomically
			prevHealthy := p.serverHealthy.Swap(healthy)
			if healthy != prevHealthy {
				p.renderer.OnServerHealthChanged(healthy, err)

				// Adjust check interval based on health status
				if healthy {
					// Server is healthy, check less frequently
					ticker.Reset(healthyCheckInterval)
				} else {
					// Server is unhealthy, check more frequently to detect recovery
					ticker.Reset(unhealthyCheckInterval)
				}
			}
		}
	}
}

//
// Public functions
//

// New creates a new Proxy
func New(cfg *Config, connections []*hookdeck.Connection, renderer Renderer) *Proxy {
	if cfg.Log == nil {
		cfg.Log = &log.Logger{Out: ioutil.Discard}
	}

	// Default to 50 connections if not specified
	maxConns := cfg.MaxConnections
	if maxConns <= 0 {
		maxConns = 50
	}

	// Create a shared HTTP transport with connection pooling
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: cfg.Insecure},
		// Connection pool settings - sensible defaults for typical usage
		MaxIdleConns:        20,               // Total idle connections across all hosts
		MaxIdleConnsPerHost: 10,               // Keep some idle connections for reuse
		IdleConnTimeout:     30 * time.Second, // Clean up idle connections
		DisableKeepAlives:   false,
		// Limit concurrent connections to prevent resource exhaustion
		MaxConnsPerHost:       maxConns, // User-configurable (default: 50)
		ResponseHeaderTimeout: 60 * time.Second,
	}

	p := &Proxy{
		cfg:             cfg,
		connections:     connections,
		connectionTimer: time.NewTimer(0), // Defaults to no delay
		transport:       tr,
		httpClient: &http.Client{
			Transport: tr,
			// Timeout is controlled per-request via context in processAttempt
		},
		renderer: renderer,
	}

	return p
}
