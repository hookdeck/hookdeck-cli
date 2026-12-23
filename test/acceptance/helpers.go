package acceptance

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// defaultAPIUpstream is the real Hookdeck API base URL used by the recording proxy.
const defaultAPIUpstream = "https://api.hookdeck.com"

// acceptance502MaxAttempts is how many times CLIRunner runs a command when the
// combined output looks like a transient Hookdeck API error (HTTP 502 gateway or
// occasional HTTP 500 from upstream).
const acceptance502MaxAttempts = 4

// acceptance502RetryDelay is the pause between transient-error retries.
const acceptance502RetryDelay = 2 * time.Second

// acceptance502LogExcerpt is the max chars of stdout/stderr to include in retry logs.
const acceptance502LogExcerpt = 800

// combinedOutputLooksLikeHTTP502 returns true when stdout+stderr match patterns
// emitted by the CLI/API client for transient HTTP 502/500 (503/504 are not retried here).
func combinedOutputLooksLikeHTTP502(stdout, stderr string) bool {
	combined := stdout + "\n" + stderr
	return strings.Contains(combined, "status code: 502") ||
		strings.Contains(combined, "status=502") ||
		strings.Contains(combined, "error code: 502") ||
		strings.Contains(combined, "status code: 500") ||
		strings.Contains(combined, "status=500") ||
		strings.Contains(combined, "error code: 500")
}

func excerptFor502Log(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(empty)"
	}
	if len(s) <= max {
		return s
	}
	return "…" + s[len(s)-max:]
}

func commandSummaryFor502Log(args []string) string {
	const max = 200
	s := strings.Join(args, " ")
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

// runWithHTTP502Retry re-runs run() when the process exits with an error and
// output looks like a transient Hookdeck API HTTP 502/500. Logs each retry clearly via t.Logf.
func (r *CLIRunner) runWithHTTP502Retry(commandSummary string, args []string, run func() (stdout, stderr string, err error)) (stdout, stderr string, err error) {
	r.t.Helper()

	// Every CLI command a runner executes passes through here, which makes it
	// the one place resource bookkeeping can happen without each call site
	// having to remember it. See resource_cleanup.go.
	defer func() { r.recordCommandResources(args, stdout, err) }()

	var lastStdout, lastStderr string
	var lastErr error
	for attempt := 1; attempt <= acceptance502MaxAttempts; attempt++ {
		if attempt > 1 {
			// A retry re-runs the whole CLI command, which emits a fresh
			// invocation_id. If a recording proxy captured the failed attempt's
			// requests too, AssertTelemetryConsistent would see two invocation_ids
			// and fail. Drop the previous attempt's recorded requests so only the
			// final (successful) attempt remains. No-op when no recording proxy is
			// referenced by --api-base.
			resetRecordingProxiesForArgs(args)
		}
		lastStdout, lastStderr, lastErr = run()
		if lastErr == nil || !combinedOutputLooksLikeHTTP502(lastStdout, lastStderr) {
			return lastStdout, lastStderr, lastErr
		}
		if attempt < acceptance502MaxAttempts {
			r.t.Logf("acceptance: Hookdeck API transient HTTP 502/500; retrying CLI command [%s] (attempt %d/%d, next retry after %v)\nstderr excerpt:\n%s\nstdout excerpt:\n%s",
				commandSummary, attempt, acceptance502MaxAttempts, acceptance502RetryDelay,
				excerptFor502Log(lastStderr, acceptance502LogExcerpt),
				excerptFor502Log(lastStdout, acceptance502LogExcerpt))
			time.Sleep(acceptance502RetryDelay)
		}
	}
	if lastErr != nil && combinedOutputLooksLikeHTTP502(lastStdout, lastStderr) {
		r.t.Logf("acceptance: Hookdeck API transient HTTP 502/500 still failing after %d attempts (command [%s]); giving up. stderr excerpt:\n%s\nstdout excerpt:\n%s",
			acceptance502MaxAttempts, commandSummary,
			excerptFor502Log(lastStderr, acceptance502LogExcerpt),
			excerptFor502Log(lastStdout, acceptance502LogExcerpt))
	}
	return lastStdout, lastStderr, lastErr
}

// RecordedRequest holds a single HTTP request as captured by the recording proxy.
type RecordedRequest struct {
	Method string
	Path   string
	// Query is the raw, still-encoded query string. Filter tests assert on it
	// because a list command that sends a filter under the wrong key is not an
	// error the API reports — the parameter is ignored and the unfiltered list
	// comes back looking like a correct answer.
	Query     string
	Telemetry string
}

// RecordingProxy is an HTTP server that forwards requests to the real API and
// records each request (including X-Hookdeck-CLI-Telemetry). Use it to run the
// CLI with --api-base pointing at the proxy so all API traffic is captured
// while still hitting the real backend.
type RecordingProxy struct {
	t        *testing.T
	server   *httptest.Server
	upstream string
	mu       sync.Mutex
	recorded []RecordedRequest
}

// URL returns the proxy base URL (e.g. http://127.0.0.1:port). Pass this to
// the CLI as --api-base so requests go through the proxy.
func (p *RecordingProxy) URL() string {
	return p.server.URL
}

// Recorded returns a copy of the slice of recorded requests. Safe to call
// after the CLI command has finished.
func (p *RecordingProxy) Recorded() []RecordedRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]RecordedRequest, len(p.recorded))
	copy(out, p.recorded)
	return out
}

// Reset clears the recorded requests. Used between CLI retries so only the
// final (successful) attempt's requests are asserted.
func (p *RecordingProxy) Reset() {
	p.mu.Lock()
	p.recorded = p.recorded[:0]
	p.mu.Unlock()
}

// Close shuts down the proxy server.
func (p *RecordingProxy) Close() {
	unregisterRecordingProxy(p)
	p.server.Close()
}

// recordingProxyByURL maps a proxy's base URL to the proxy so the CLI retry loop
// can reset the correct proxy (found via --api-base in the command args) between
// attempts, without every test having to wire it up.
var (
	recordingProxyMu    sync.Mutex
	recordingProxyByURL = map[string]*RecordingProxy{}
)

func registerRecordingProxy(p *RecordingProxy) {
	recordingProxyMu.Lock()
	recordingProxyByURL[p.server.URL] = p
	recordingProxyMu.Unlock()
}

func unregisterRecordingProxy(p *RecordingProxy) {
	recordingProxyMu.Lock()
	delete(recordingProxyByURL, p.server.URL)
	recordingProxyMu.Unlock()
}

func lookupRecordingProxy(baseURL string) *RecordingProxy {
	recordingProxyMu.Lock()
	defer recordingProxyMu.Unlock()
	return recordingProxyByURL[baseURL]
}

// resetRecordingProxiesForArgs clears the recorded requests of any recording
// proxy referenced by --api-base in args. Called before a CLI retry so a failed
// attempt's requests (which carry a different invocation_id) don't linger.
func resetRecordingProxiesForArgs(args []string) {
	for i, a := range args {
		var baseURL string
		switch {
		case a == "--api-base" && i+1 < len(args):
			baseURL = args[i+1]
		case strings.HasPrefix(a, "--api-base="):
			baseURL = strings.TrimPrefix(a, "--api-base=")
		}
		if baseURL == "" {
			continue
		}
		if p := lookupRecordingProxy(baseURL); p != nil {
			p.Reset()
		}
	}
}

// StartRecordingProxy starts an httptest.Server that acts as a reverse proxy to
// upstreamBase (e.g. https://api.hookdeck.com). Every request is recorded
// (method, path, query, X-Hookdeck-CLI-Telemetry) and then forwarded to the upstream;
// the upstream response is returned to the client. Use with CLIRunner.Run("--api-base", proxy.URL(), "gateway", ...).
func StartRecordingProxy(t *testing.T, upstreamBase string) *RecordingProxy {
	t.Helper()
	upstream, err := url.Parse(strings.TrimSuffix(upstreamBase, "/"))
	require.NoError(t, err, "parse upstream URL")

	p := &RecordingProxy{
		t:        t,
		upstream: upstream.String(),
		recorded: make([]RecordedRequest, 0),
	}

	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Record before forwarding
		p.mu.Lock()
		p.recorded = append(p.recorded, RecordedRequest{
			Method:    r.Method,
			Path:      r.URL.Path,
			Query:     r.URL.RawQuery,
			Telemetry: r.Header.Get("X-Hookdeck-CLI-Telemetry"),
		})
		p.mu.Unlock()

		// Build upstream request: same method, path, query, body
		targetPath := r.URL.Path
		if r.URL.RawQuery != "" {
			targetPath += "?" + r.URL.RawQuery
		}
		dest, err := url.Parse(upstream.String() + targetPath)
		require.NoError(p.t, err)

		var bodyReader io.Reader
		if r.Body != nil {
			bodyReader = r.Body
		}

		req, err := http.NewRequest(r.Method, dest.String(), bodyReader)
		require.NoError(p.t, err)

		// Copy headers that the API cares about
		for _, k := range []string{
			"Authorization", "Content-Type", "X-Team-ID", "X-Project-ID",
			"X-Hookdeck-CLI-Telemetry", "X-Hookdeck-Client-User-Agent", "User-Agent",
		} {
			if v := r.Header.Get(k); v != "" {
				req.Header.Set(k, v)
			}
		}

		resp, err := http.DefaultClient.Do(req)
		require.NoError(p.t, err)
		defer resp.Body.Close()

		// Copy response back
		for k, v := range resp.Header {
			for _, vv := range v {
				w.Header().Add(k, vv)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))

	registerRecordingProxy(p)
	return p
}

// RecordedQueryForPath returns the parsed query string of the first recorded
// request whose path ends with suffix, failing the test if there is none.
//
// Use it to assert that a list command's filter flags reached the API under the
// keys the API expects. An unrecognised query parameter is ignored rather than
// rejected, so a command that misspells a filter key still exits zero and still
// prints results — asserting on the query is the only way to catch it.
func RecordedQueryForPath(t *testing.T, proxy *RecordingProxy, suffix string) url.Values {
	t.Helper()

	recorded := proxy.Recorded()
	for _, r := range recorded {
		if !strings.HasSuffix(r.Path, suffix) {
			continue
		}
		values, err := url.ParseQuery(r.Query)
		require.NoError(t, err, "parse recorded query %q", r.Query)
		return values
	}

	paths := make([]string, 0, len(recorded))
	for _, r := range recorded {
		paths = append(paths, r.Method+" "+r.Path)
	}
	t.Fatalf("no request recorded for a path ending %q; recorded: %v", suffix, paths)
	return nil
}

// telemetryPayload is the structure of the X-Hookdeck-CLI-Telemetry header (JSON).
type telemetryPayload struct {
	CommandPath  string `json:"command_path"`
	InvocationID string `json:"invocation_id"`
}

// AssertTelemetryConsistent checks that every recorded request that has a
// telemetry header shares the same invocation_id and command_path, and that
// command_path equals expectedCommandPath.
func AssertTelemetryConsistent(t *testing.T, recorded []RecordedRequest, expectedCommandPath string) {
	t.Helper()
	var invocationID, commandPath string
	for i, r := range recorded {
		if r.Telemetry == "" {
			continue
		}
		var p telemetryPayload
		require.NoError(t, json.Unmarshal([]byte(r.Telemetry), &p), "request %d: invalid telemetry JSON: %s", i, r.Telemetry)
		if invocationID == "" {
			invocationID = p.InvocationID
			commandPath = p.CommandPath
		}
		require.Equal(t, invocationID, p.InvocationID, "request %d (%s %s): invocation_id should be consistent", i, r.Method, r.Path)
		require.Equal(t, commandPath, p.CommandPath, "request %d (%s %s): command_path should be consistent", i, r.Method, r.Path)
	}
	if invocationID == "" && len(recorded) > 0 {
		t.Fatalf("telemetry: %d HTTP request(s) recorded but X-Hookdeck-CLI-Telemetry was empty on every one (unset HOOKDECK_CLI_TELEMETRY_DISABLED / config telemetry_disabled for these tests)", len(recorded))
	}
	require.Equal(t, expectedCommandPath, commandPath, "command_path should match expected")
	require.NotEmpty(t, invocationID, "at least one request should have invocation_id")
}

func init() {
	// Attempt to load .env file from test/acceptance/.env for local development
	// In CI, the environment variable will be set directly
	loadEnvFile()
}

// loadEnvFile loads environment variables from test/acceptance/.env if it exists
func loadEnvFile() {
	envPath := filepath.Join(".", ".env")
	file, err := os.Open(envPath)
	if err != nil {
		// .env file doesn't exist, which is fine (env var might be set directly)
		return
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			key := strings.TrimSpace(parts[0])
			value := strings.TrimSpace(parts[1])
			// Only set if not already set
			if os.Getenv(key) == "" {
				os.Setenv(key, value)
			}
		}
	}
}

// CLIRunner provides utilities for running CLI commands in tests
type CLIRunner struct {
	t           *testing.T
	apiKey      string
	projectRoot string
	configPath  string // passed as HOOKDECK_CONFIG_FILE so the run never touches the default config; see getAcceptanceConfigPath

	// tracker records the gateway resources commands run through this runner
	// created, so anything the test does not delete itself is deleted when the
	// test ends. See resource_cleanup.go. Nil for runners that are not pointed
	// at an acceptance-test project.
	trackerMu sync.Mutex
	tracker   *resourceTracker
}

// enableResourceSweep starts recording created resources and registers the sweep
// that deletes the leftovers. Call it from a constructor, before the runner runs
// anything, so the sweep is the last cleanup to run and the cleanups the test
// registers itself still get first go.
func (r *CLIRunner) enableResourceSweep() {
	if r.t == nil || r.tracker != nil {
		return
	}
	r.tracker = &resourceTracker{
		seen:    make(map[string]bool),
		deleted: make(map[string]bool),
	}
	r.t.Cleanup(r.sweepCreatedResources)
}

// NewCLIRunner creates a new CLI runner for tests
// It requires HOOKDECK_CLI_TESTING_API_KEY (and optionally HOOKDECK_CLI_TESTING_API_KEY_2 for slice 1, HOOKDECK_CLI_TESTING_API_KEY_3 for slice 2) to be set
func NewCLIRunner(t *testing.T) *CLIRunner {
	t.Helper()

	apiKey := getAcceptanceAPIKey(t)
	require.NotEmpty(t, apiKey, "HOOKDECK_CLI_TESTING_API_KEY (or HOOKDECK_CLI_TESTING_API_KEY_2 for slice 1, HOOKDECK_CLI_TESTING_API_KEY_3 for slice 2) must be set")

	// Get and store the absolute project root path before any directory changes
	projectRoot, err := filepath.Abs("../..")
	require.NoError(t, err, "Failed to get project root path")

	runner := &CLIRunner{
		t:           t,
		apiKey:      apiKey,
		projectRoot: projectRoot,
		configPath:  getAcceptanceConfigPath(),
	}
	runner.enableResourceSweep()

	// Authenticate in CI mode for tests
	stdout, stderr, err := runner.Run("ci", "--api-key", apiKey)
	require.NoError(t, err, "Failed to authenticate CLI: stdout=%s, stderr=%s", stdout, stderr)

	return runner
}

// NewCLIRunnerWithConfigPath creates a CLI runner that uses the given config file path.
// It runs "ci --api-key" so the config is populated (api_key, project_id, project_mode, etc.).
// Use this when a test needs a known config path (e.g. to write a minimal variant for another run).
func NewCLIRunnerWithConfigPath(t *testing.T, configPath string) *CLIRunner {
	t.Helper()
	apiKey := getAcceptanceAPIKey(t)
	require.NotEmpty(t, apiKey, "HOOKDECK_CLI_TESTING_API_KEY must be set")
	projectRoot, err := filepath.Abs("../..")
	require.NoError(t, err, "Failed to get project root path")
	runner := &CLIRunner{
		t:           t,
		apiKey:      apiKey,
		projectRoot: projectRoot,
		configPath:  configPath,
	}
	runner.enableResourceSweep()
	stdout, stderr, err := runner.Run("ci", "--api-key", apiKey)
	require.NoError(t, err, "Failed to authenticate CLI with config at %s: stdout=%s stderr=%s", configPath, stdout, stderr)
	return runner
}

// NewCLIRunnerWithConfigPathNoCI creates a CLI runner that uses the given config file path,
// without running "ci". Use when the config file is already populated (e.g. a minimal config
// written by the test). The runner will pass HOOKDECK_CONFIG_FILE to all Run() calls.
func NewCLIRunnerWithConfigPathNoCI(t *testing.T, configPath string) *CLIRunner {
	t.Helper()
	apiKey := getAcceptanceAPIKey(t)
	require.NotEmpty(t, apiKey, "HOOKDECK_CLI_TESTING_API_KEY must be set")
	return newCLIRunnerWithConfigPathAndKey(t, configPath, apiKey)
}

// newCLIRunnerWithConfigPathAndKey is NewCLIRunnerWithConfigPathNoCI for a
// caller that authenticates with its own key rather than the Gateway acceptance
// key.
//
// The Outpost live smoke test runs `hookdeck ci` with the Outpost Project API
// key and never uses the Gateway one, but building its runner through
// NewCLIRunnerWithConfigPathNoCI still required HOOKDECK_CLI_TESTING_API_KEY.
// Its workflow does not receive that secret -- and should not, since the job
// has no use for it -- so the test failed on its first scheduled run.
func newCLIRunnerWithConfigPathAndKey(t *testing.T, configPath, apiKey string) *CLIRunner {
	t.Helper()
	projectRoot, err := filepath.Abs("../..")
	require.NoError(t, err, "Failed to get project root path")
	runner := &CLIRunner{
		t:           t,
		apiKey:      apiKey,
		projectRoot: projectRoot,
		configPath:  configPath,
	}
	runner.enableResourceSweep()
	return runner
}

// getAcceptanceAPIKey returns the API key for the current acceptance slice.
// When ACCEPTANCE_SLICE=1 and HOOKDECK_CLI_TESTING_API_KEY_2 is set, use it; when ACCEPTANCE_SLICE=2 and HOOKDECK_CLI_TESTING_API_KEY_3 is set, use that; else HOOKDECK_CLI_TESTING_API_KEY.
func getAcceptanceAPIKey(t *testing.T) string {
	t.Helper()
	switch os.Getenv("ACCEPTANCE_SLICE") {
	case "1":
		if k := os.Getenv("HOOKDECK_CLI_TESTING_API_KEY_2"); k != "" {
			return k
		}
	case "2":
		if k := os.Getenv("HOOKDECK_CLI_TESTING_API_KEY_3"); k != "" {
			return k
		}
	}
	return os.Getenv("HOOKDECK_CLI_TESTING_API_KEY")
}

// NewOutpostCLIRunner creates a runner authenticated against the Outpost test
// project.
//
// It cannot share the keys the other slices use: every `hookdeck outpost`
// command requires an Outpost project, and those keys belong to Gateway
// projects, so the project gate would reject them before any request is made.
func NewOutpostCLIRunner(t *testing.T) *CLIRunner {
	t.Helper()

	apiKey := os.Getenv("HOOKDECK_CLI_OUTPOST_TESTING_API_KEY")
	require.NotEmpty(t, apiKey, "HOOKDECK_CLI_OUTPOST_TESTING_API_KEY must be set (a Project API key for an Outpost project)")

	projectRoot, err := filepath.Abs("../..")
	require.NoError(t, err, "Failed to get project root path")

	runner := &CLIRunner{
		t:           t,
		apiKey:      apiKey,
		projectRoot: projectRoot,
		configPath:  getAcceptanceConfigPath(),
	}
	runner.enableResourceSweep()

	stdout, stderr, err := runner.Run("ci", "--api-key", apiKey)
	require.NoError(t, err, "Failed to authenticate CLI against the Outpost project: stdout=%s, stderr=%s", stdout, stderr)

	return runner
}

// NewCLIRunnerWithKey creates a new CLI runner authenticated with the given CLI key via
// hookdeck login --api-key. Used only for project list/use tests (HOOKDECK_CLI_TESTING_CLI_KEY);
// API and CI keys cannot list or switch projects, so those tests require a CLI key and login auth.
func NewCLIRunnerWithKey(t *testing.T, apiKey string) *CLIRunner {
	t.Helper()
	require.NotEmpty(t, apiKey, "api key must be non-empty for NewCLIRunnerWithKey")

	projectRoot, err := filepath.Abs("../..")
	require.NoError(t, err, "Failed to get project root path")

	runner := &CLIRunner{
		t:           t,
		apiKey:      apiKey,
		projectRoot: projectRoot,
		configPath:  getAcceptanceConfigPath(),
	}

	stdout, stderr, err := runner.Run("login", "--api-key", apiKey)
	require.NoError(t, err, "Failed to authenticate CLI (login --api-key): stdout=%s, stderr=%s", stdout, stderr)

	return runner
}

// getAcceptanceConfigPath returns the config file every runner passes to the CLI
// as HOOKDECK_CONFIG_FILE. It is never empty.
//
// It used to return "" when ACCEPTANCE_SLICE was unset, and the CLI then fell
// back to the default config. NewCLIRunner runs `hookdeck ci --api-key`, so a
// local run without a slice (including the README's "run all" command)
// replaced the developer's own `hookdeck login` in
// ~/.config/hookdeck/config.toml with a CI key for a test project, and every
// later hookdeck command on that machine targeted the test project.
//
// With a slice, the path is per slice, so parallel slices keep separate
// configs. Without one, it is per test process, so two local runs at once do
// not overwrite each other either.
func getAcceptanceConfigPath() string {
	if slice := os.Getenv("ACCEPTANCE_SLICE"); slice != "" {
		return filepath.Join(os.TempDir(), "hookdeck-acceptance-slice"+slice+"-config.toml")
	}
	return filepath.Join(os.TempDir(), "hookdeck-acceptance-local-"+strconv.Itoa(os.Getpid())+"-config.toml")
}

// appendEnvOverride returns a copy of env with key=value set, replacing any existing key.
func appendEnvOverride(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if !strings.HasPrefix(e, prefix) {
			out = append(out, e)
		}
	}
	out = append(out, prefix+value)
	return out
}

// NewManualCLIRunner creates a CLI runner for manual tests that use human authentication.
// Unlike NewCLIRunner, this does NOT run `hookdeck ci` and relies on existing CLI credentials
// from `hookdeck login`.
func NewManualCLIRunner(t *testing.T) *CLIRunner {
	t.Helper()

	// Get and store the absolute project root path before any directory changes
	projectRoot, err := filepath.Abs("../..")
	require.NoError(t, err, "Failed to get project root path")

	runner := &CLIRunner{
		t:           t,
		apiKey:      "", // No API key - using CLI credentials from `hookdeck login`
		projectRoot: projectRoot,
	}

	// Do NOT run `hookdeck ci` - manual tests use credentials from `hookdeck login`

	return runner
}

// Run executes the CLI with the given arguments and returns stdout, stderr, and error
// The CLI is executed via `go run main.go` from the project root.
// When configPath is set, HOOKDECK_CONFIG_FILE is set so the run never reads or writes the default config.
func (r *CLIRunner) Run(args ...string) (stdout, stderr string, err error) {
	r.t.Helper()

	summary := commandSummaryFor502Log(args)
	return r.runWithHTTP502Retry(summary, args, func() (string, string, error) {
		mainGoPath := filepath.Join(r.projectRoot, "main.go")
		cmdArgs := append([]string{"run", mainGoPath}, args...)
		cmd := exec.Command("go", cmdArgs...)
		cmd.Dir = r.projectRoot
		if r.configPath != "" {
			cmd.Env = appendEnvOverride(os.Environ(), "HOOKDECK_CONFIG_FILE", r.configPath)
		}
		var stdoutBuf, stderrBuf bytes.Buffer
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf
		runErr := cmd.Run()
		return stdoutBuf.String(), stderrBuf.String(), runErr
	})
}

// RunWithEnv is like Run but merges extraEnv into the process environment (e.g. for HOOKDECK_CLI_USE_SYSTEM_BINARY).
// When extraEnv["HOOKDECK_CLI_USE_SYSTEM_BINARY"] == "1", runs the installed "hookdeck" binary on PATH instead of "go run main.go"
// (e.g. to run tests against 2.0.0 or another installed version).
func (r *CLIRunner) RunWithEnv(extraEnv map[string]string, args ...string) (stdout, stderr string, err error) {
	r.t.Helper()

	summary := commandSummaryFor502Log(args)
	return r.runWithHTTP502Retry(summary, args, func() (string, string, error) {
		env := os.Environ()
		if r.configPath != "" {
			env = appendEnvOverride(env, "HOOKDECK_CONFIG_FILE", r.configPath)
		}
		for k, v := range extraEnv {
			env = appendEnvOverride(env, k, v)
		}

		var cmd *exec.Cmd
		if extraEnv != nil && extraEnv["HOOKDECK_CLI_USE_SYSTEM_BINARY"] == "1" {
			hookdeckPath, lookErr := exec.LookPath("hookdeck")
			if lookErr != nil {
				return "", "", fmt.Errorf("HOOKDECK_CLI_USE_SYSTEM_BINARY=1 but hookdeck not on PATH: %w", lookErr)
			}
			cmd = exec.Command(hookdeckPath, args...)
			cmd.Dir = r.projectRoot
		} else {
			mainGoPath := filepath.Join(r.projectRoot, "main.go")
			cmdArgs := append([]string{"run", mainGoPath}, args...)
			cmd = exec.Command("go", cmdArgs...)
			cmd.Dir = r.projectRoot
		}
		cmd.Env = env

		var stdoutBuf, stderrBuf bytes.Buffer
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf
		runErr := cmd.Run()
		return stdoutBuf.String(), stderrBuf.String(), runErr
	})
}

// RunListenWithTimeout starts the CLI with the given args (e.g. "--api-base", proxyURL,
// "listen", port, sourceName, "--output", "compact"), lets it run for runDuration, then
// kills the process. Uses a pre-built binary so we terminate the actual listen process
// (not a "go run" parent). Returns stdout, stderr, and the error from Wait (often
// non-nil because the process was killed). Uses the same project root and config env as Run().
func (r *CLIRunner) RunListenWithTimeout(args []string, runDuration time.Duration) (stdout, stderr string, err error) {
	r.t.Helper()
	// listen creates the source it is pointed at when that source does not
	// exist, along with a cli-<source> connection and destination. None of that
	// goes through Run, so it is registered for cleanup by name instead.
	registerListenCleanup(r.t, r, args)
	tmpBinary := filepath.Join(r.projectRoot, "hookdeck-listen-test-"+generateTimestamp())
	defer os.Remove(tmpBinary)

	buildCmd := exec.Command("go", "build", "-o", tmpBinary, ".")
	buildCmd.Dir = r.projectRoot
	if err := buildCmd.Run(); err != nil {
		return "", "", fmt.Errorf("build CLI for listen test: %w", err)
	}

	cmd := exec.Command(tmpBinary, args...)
	cmd.Dir = r.projectRoot
	if r.configPath != "" {
		cmd.Env = appendEnvOverride(os.Environ(), "HOOKDECK_CONFIG_FILE", r.configPath)
	}
	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		return "", "", err
	}
	timer := time.AfterFunc(runDuration, func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	defer timer.Stop()
	waitErr := cmd.Wait()
	return stdoutBuf.String(), stderrBuf.String(), waitErr
}

// RunGatewayMCPSubprocess runs `gateway mcp`. See RunMCPSubprocess.
func RunGatewayMCPSubprocess(t *testing.T, projectRoot, configPath string, extraEnv map[string]string, stdin string, runDuration time.Duration) (stdout, stderr string, err error) {
	t.Helper()
	return RunMCPSubprocess(t, projectRoot, configPath, []string{"gateway", "mcp"}, extraEnv, stdin, runDuration)
}

// RunOutpostMCPSubprocess runs `outpost mcp` with the given extra arguments
// (e.g. --allow-write). See RunMCPSubprocess.
func RunOutpostMCPSubprocess(t *testing.T, projectRoot, configPath string, args []string, extraEnv map[string]string, stdin string, runDuration time.Duration) (stdout, stderr string, err error) {
	t.Helper()
	return RunMCPSubprocess(t, projectRoot, configPath, append([]string{"outpost", "mcp"}, args...), extraEnv, stdin, runDuration)
}

// mcpShutdownGrace is how long a server gets to exit after its stdin is closed
// before it is killed.
const mcpShutdownGrace = 5 * time.Second

// RunMCPSubprocess builds the CLI binary and drives the given MCP command over
// stdio the way an MCP client does. stdin holds newline-delimited JSON-RPC
// messages. An initialize request is sent on its own, and the messages after it
// only once the server has answered it. Stdout is read as it arrives, and as soon
// as every request in stdin has a response, stdin is closed (how a client ends a
// stdio session) and the process is left to exit.
//
// runDuration is an upper bound, not a fixed wait: if the responses have not all
// arrived by then, the process is killed and the caller sees whatever it did
// write. With no requests in stdin (none at all, or only notifications) there is
// nothing to wait for, so the process runs until it exits or runDuration passes.
// An empty stdin reads as EOF at once, for commands expected to fail before they
// serve.
//
// Returns stdout, stderr, and the error from Wait (non-nil when the process was
// killed or exited non-zero). configPath, when non-empty, is passed as
// HOOKDECK_CONFIG_FILE. extraEnv entries override the process environment.
func RunMCPSubprocess(t *testing.T, projectRoot, configPath string, args []string, extraEnv map[string]string, stdin string, runDuration time.Duration) (stdout, stderr string, err error) {
	t.Helper()
	tmpBinary := filepath.Join(projectRoot, "hookdeck-mcp-test-"+generateTimestamp())
	defer os.Remove(tmpBinary)

	buildCmd := exec.Command("go", "build", "-o", tmpBinary, ".")
	buildCmd.Dir = projectRoot
	if buildErr := buildCmd.Run(); buildErr != nil {
		return "", "", fmt.Errorf("build CLI for mcp test: %w", buildErr)
	}

	cmd := exec.Command(tmpBinary, args...)
	cmd.Dir = projectRoot
	env := os.Environ()
	if configPath != "" {
		env = appendEnvOverride(env, "HOOKDECK_CONFIG_FILE", configPath)
	}
	for k, v := range extraEnv {
		env = appendEnvOverride(env, k, v)
	}
	cmd.Env = env

	out := newMCPStdout()
	var stderrBuf bytes.Buffer
	cmd.Stdout = out
	cmd.Stderr = &stderrBuf

	messages := splitMCPMessages(stdin)
	var stdinPipe io.WriteCloser
	if stdin != "" {
		pipe, pipeErr := cmd.StdinPipe()
		if pipeErr != nil {
			return "", "", pipeErr
		}
		stdinPipe = pipe
	}

	if err := cmd.Start(); err != nil {
		return "", "", err
	}
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(exited)
	}()
	// Killing here, not only signalling, is what bounds a write to a server
	// that has stopped reading.
	expired := make(chan struct{})
	timer := time.AfterFunc(runDuration, func() {
		close(expired)
		_ = cmd.Process.Kill()
	})
	defer timer.Stop()

	// awaitResponses reports whether every id has a response, waiting until
	// they do, the process exits, or runDuration passes.
	awaitResponses := func(ids []string) bool {
		for {
			if out.hasResponses(ids) {
				return true
			}
			select {
			case <-out.changed:
			case <-exited:
				return out.hasResponses(ids)
			case <-expired:
				return false
			}
		}
	}

	requests := mcpRequestIDs(messages)
	answered := false
	if stdinPipe != nil {
		head, tail, initID := splitAtMCPInitialize(messages)
		writeMCPMessages(stdinPipe, head)
		if initID == "" || awaitResponses([]string{initID}) {
			writeMCPMessages(stdinPipe, tail)
			answered = len(requests) > 0 && awaitResponses(requests)
		}
	}

	if answered {
		_ = stdinPipe.Close()
		select {
		case <-exited:
		case <-expired:
		case <-time.After(mcpShutdownGrace):
		}
	} else {
		select {
		case <-exited:
		case <-expired:
		}
	}
	_ = cmd.Process.Kill()
	<-exited
	return out.String(), stderrBuf.String(), waitErr
}

// mcpStdout collects a server's stdout and tracks which JSON-RPC responses have
// arrived, so the harness can stop waiting as soon as the one it needs is there.
type mcpStdout struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	partial   []byte
	responses map[string]bool
	// changed is signalled after every write.
	changed chan struct{}
}

func newMCPStdout() *mcpStdout {
	return &mcpStdout{responses: map[string]bool{}, changed: make(chan struct{}, 1)}
}

func (o *mcpStdout) Write(p []byte) (int, error) {
	o.mu.Lock()
	o.buf.Write(p)
	o.partial = append(o.partial, p...)
	for {
		i := bytes.IndexByte(o.partial, '\n')
		if i < 0 {
			break
		}
		if id, ok := mcpResponseID(o.partial[:i]); ok {
			o.responses[id] = true
		}
		o.partial = o.partial[i+1:]
	}
	o.mu.Unlock()
	select {
	case o.changed <- struct{}{}:
	default:
	}
	return len(p), nil
}

func (o *mcpStdout) hasResponses(ids []string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, id := range ids {
		if !o.responses[id] {
			return false
		}
	}
	return true
}

func (o *mcpStdout) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

// jsonRPCEnvelope is the part of a JSON-RPC message the harness routes on.
type jsonRPCEnvelope struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
}

// mcpMessageID returns a JSON-RPC message's id as a comparable key, and whether
// it has one. The raw JSON is the key, so 2 and "2" stay distinct.
func mcpMessageID(env jsonRPCEnvelope) (string, bool) {
	id := strings.TrimSpace(string(env.ID))
	if id == "" || id == "null" {
		return "", false
	}
	return id, true
}

// mcpResponseID returns the id of a response line. Requests the server sends to
// the client carry an id too, so a method rules a line out.
func mcpResponseID(line []byte) (string, bool) {
	var env jsonRPCEnvelope
	if json.Unmarshal(line, &env) != nil || env.Method != "" {
		return "", false
	}
	return mcpMessageID(env)
}

// splitMCPMessages returns the non-blank lines of stdin, one message each.
func splitMCPMessages(stdin string) []string {
	var messages []string
	for _, line := range strings.Split(stdin, "\n") {
		if strings.TrimSpace(line) != "" {
			messages = append(messages, line)
		}
	}
	return messages
}

// mcpRequestIDs returns the ids of the requests in messages: everything that
// expects a response. Notifications and lines that are not JSON are skipped.
func mcpRequestIDs(messages []string) []string {
	var ids []string
	for _, message := range messages {
		var env jsonRPCEnvelope
		if json.Unmarshal([]byte(message), &env) != nil || env.Method == "" {
			continue
		}
		if id, ok := mcpMessageID(env); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

// splitAtMCPInitialize splits messages after the initialize request, returning
// its id. Without one, everything is head and the id is empty.
func splitAtMCPInitialize(messages []string) (head, tail []string, initID string) {
	for i, message := range messages {
		var env jsonRPCEnvelope
		if json.Unmarshal([]byte(message), &env) != nil || env.Method != "initialize" {
			continue
		}
		if id, ok := mcpMessageID(env); ok {
			return messages[:i+1], messages[i+1:], id
		}
	}
	return messages, nil, ""
}

// writeMCPMessages writes each message as one line. Errors are ignored: a server
// that has exited cannot read them, and its output says why.
func writeMCPMessages(w io.Writer, messages []string) {
	for _, message := range messages {
		_, _ = io.WriteString(w, message+"\n")
	}
}

// MCPToolCallResult is the parsed JSON-RPC response for an MCP tools/call request.
type MCPToolCallResult struct {
	IsError bool
	Text    string
	Raw     map[string]any
}

// parseJSONRPCLines returns decoded JSON-RPC messages from stdout (one object per line).
func parseJSONRPCLines(t *testing.T, stdout string) []map[string]any {
	t.Helper()
	var messages []map[string]any
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		if _, ok := msg["jsonrpc"]; ok {
			messages = append(messages, msg)
		}
	}
	return messages
}

// findJSONRPCResponseByID returns the response object for the given request id.
func findJSONRPCResponseByID(t *testing.T, stdout string, id int) map[string]any {
	t.Helper()
	for _, msg := range parseJSONRPCLines(t, stdout) {
		if msgID, ok := msg["id"].(float64); ok && int(msgID) == id {
			return msg
		}
	}
	t.Fatalf("no JSON-RPC response with id %d in stdout: %q", id, stdout)
	return nil
}

// mcpInitializeJSON is a minimal initialize request, for tests that only need
// the server to answer one.
const mcpInitializeJSON = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":"test","version":"1.0"},"capabilities":{}}}`

// firstJSONRPCMessageLine returns the first JSON-RPC message on stdout.
func firstJSONRPCMessageLine(t *testing.T, stdout string) map[string]any {
	t.Helper()
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		if _, ok := msg["jsonrpc"]; ok {
			return msg
		}
	}
	t.Fatalf("no JSON-RPC line in stdout: %q", stdout)
	return nil
}

// mcpHandshake is the initialize + initialized prelude every session needs
// before it can issue requests.
var mcpHandshake = []string{
	`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":"acceptance-test","version":"1.0"},"capabilities":{}}}`,
	`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
}

// CallGatewayMCPTool runs initialize + notifications/initialized + tools/call over gateway mcp stdio.
func CallGatewayMCPTool(t *testing.T, projectRoot, configPath, toolName string, arguments map[string]any, runDuration time.Duration) MCPToolCallResult {
	t.Helper()
	return CallMCPTool(t, projectRoot, configPath, []string{"gateway", "mcp"}, toolName, arguments, runDuration)
}

// CallOutpostMCPTool runs a tools/call over outpost mcp stdio. args carries the
// command's own flags (e.g. --allow-write).
func CallOutpostMCPTool(t *testing.T, projectRoot, configPath string, args []string, toolName string, arguments map[string]any, runDuration time.Duration) MCPToolCallResult {
	t.Helper()
	return CallMCPTool(t, projectRoot, configPath, append([]string{"outpost", "mcp"}, args...), toolName, arguments, runDuration)
}

// CallMCPTool runs initialize + notifications/initialized + tools/call over the
// given MCP command's stdio.
func CallMCPTool(t *testing.T, projectRoot, configPath string, command []string, toolName string, arguments map[string]any, runDuration time.Duration) MCPToolCallResult {
	t.Helper()
	argsJSON, err := json.Marshal(arguments)
	require.NoError(t, err)
	stdin := strings.Join(append(append([]string{}, mcpHandshake...),
		fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, toolName, string(argsJSON)),
	), "\n") + "\n"

	extra := map[string]string{}
	if configPath != "" {
		extra["HOOKDECK_CONFIG_FILE"] = configPath
	}
	stdout, stderr, waitErr := RunMCPSubprocess(t, projectRoot, configPath, command, extra, stdin, runDuration)
	if waitErr != nil {
		t.Logf("%v subprocess wait: %v (stderr=%q)", command, waitErr, stderr)
	}

	resp := findJSONRPCResponseByID(t, stdout, 2)
	result, ok := resp["result"].(map[string]any)
	require.True(t, ok, "tools/call result missing in %v", resp)

	out := MCPToolCallResult{Raw: result}
	if isError, ok := result["isError"].(bool); ok {
		out.IsError = isError
	}
	if content, ok := result["content"].([]any); ok && len(content) > 0 {
		if block, ok := content[0].(map[string]any); ok {
			if text, ok := block["text"].(string); ok {
				out.Text = text
			}
		}
	}
	return out
}

// ListMCPTools runs initialize + notifications/initialized + tools/list over the
// given MCP command's stdio, and returns the tools by name along with the raw
// stdout and stderr so callers can also assert on stream hygiene.
func ListMCPTools(t *testing.T, projectRoot, configPath string, command []string, runDuration time.Duration) (tools map[string]map[string]any, stdout, stderr string) {
	t.Helper()
	stdin := strings.Join(append(append([]string{}, mcpHandshake...),
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
	), "\n") + "\n"

	extra := map[string]string{}
	if configPath != "" {
		extra["HOOKDECK_CONFIG_FILE"] = configPath
	}
	stdout, stderr, waitErr := RunMCPSubprocess(t, projectRoot, configPath, command, extra, stdin, runDuration)
	if waitErr != nil {
		t.Logf("%v subprocess wait: %v (stderr=%q)", command, waitErr, stderr)
	}

	resp := findJSONRPCResponseByID(t, stdout, 2)
	result, ok := resp["result"].(map[string]any)
	require.True(t, ok, "tools/list result missing in %v", resp)

	list, ok := result["tools"].([]any)
	require.True(t, ok, "tools/list returned no tools array: %v", result)

	tools = make(map[string]map[string]any, len(list))
	for _, entry := range list {
		tool, ok := entry.(map[string]any)
		require.True(t, ok)
		name, _ := tool["name"].(string)
		tools[name] = tool
	}
	return tools, stdout, stderr
}

// MCPToolActionEnum returns the action enum a tool advertises, which is how an
// MCP server tells a client which actions it may call.
func MCPToolActionEnum(t *testing.T, tool map[string]any) []string {
	t.Helper()
	schema, ok := tool["inputSchema"].(map[string]any)
	require.True(t, ok, "tool has no inputSchema: %v", tool)
	properties, ok := schema["properties"].(map[string]any)
	require.True(t, ok, "schema has no properties: %v", schema)
	action, ok := properties["action"].(map[string]any)
	if !ok {
		return nil
	}
	rawEnum, ok := action["enum"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(rawEnum))
	for _, v := range rawEnum {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// RunFromCwd executes the CLI from the current working directory.
// This is useful for tests that need to test --local flag behavior,
// which creates config in the current directory.
//
// This builds a temporary binary in the project root, then runs it from
// the current working directory.
func (r *CLIRunner) RunFromCwd(args ...string) (stdout, stderr string, err error) {
	r.t.Helper()

	tmpBinary := filepath.Join(r.projectRoot, "hookdeck-test-"+generateTimestamp())
	defer os.Remove(tmpBinary)

	buildCmd := exec.Command("go", "build", "-o", tmpBinary, ".")
	buildCmd.Dir = r.projectRoot
	if err := buildCmd.Run(); err != nil {
		return "", "", fmt.Errorf("failed to build CLI binary: %w", err)
	}

	summary := commandSummaryFor502Log(args)
	return r.runWithHTTP502Retry(summary, args, func() (string, string, error) {
		cmd := exec.Command(tmpBinary, args...)
		if r.configPath != "" {
			cmd.Env = appendEnvOverride(os.Environ(), "HOOKDECK_CONFIG_FILE", r.configPath)
		}

		var stdoutBuf, stderrBuf bytes.Buffer
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf
		cmd.Stdin = os.Stdin

		runErr := cmd.Run()
		return stdoutBuf.String(), stderrBuf.String(), runErr
	})
}

// RunFromCwdWithEnv is RunFromCwd with additional environment overrides. Use it
// when a test must pin HOOKDECK_CONFIG_FILE itself — for example to assert that
// a command leaves the "global" config untouched — rather than relying on the
// runner's own path from getAcceptanceConfigPath.
func (r *CLIRunner) RunFromCwdWithEnv(extraEnv map[string]string, args ...string) (stdout, stderr string, err error) {
	r.t.Helper()

	tmpBinary := filepath.Join(r.projectRoot, "hookdeck-test-"+generateTimestamp())
	defer os.Remove(tmpBinary)

	buildCmd := exec.Command("go", "build", "-o", tmpBinary, ".")
	buildCmd.Dir = r.projectRoot
	if err := buildCmd.Run(); err != nil {
		return "", "", fmt.Errorf("failed to build CLI binary: %w", err)
	}

	summary := commandSummaryFor502Log(args)
	return r.runWithHTTP502Retry(summary, args, func() (string, string, error) {
		cmd := exec.Command(tmpBinary, args...)

		env := os.Environ()
		if r.configPath != "" {
			env = appendEnvOverride(env, "HOOKDECK_CONFIG_FILE", r.configPath)
		}
		for k, v := range extraEnv {
			env = appendEnvOverride(env, k, v)
		}
		cmd.Env = env

		var stdoutBuf, stderrBuf bytes.Buffer
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf
		cmd.Stdin = os.Stdin

		runErr := cmd.Run()
		return stdoutBuf.String(), stderrBuf.String(), runErr
	})
}

// RunExpectSuccess runs the CLI command and fails the test if it returns an error
// Returns only stdout for convenience
func (r *CLIRunner) RunExpectSuccess(args ...string) string {
	r.t.Helper()

	stdout, stderr, err := r.Run(args...)
	require.NoError(r.t, err, "CLI command failed: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)

	return stdout
}

// RunJSON runs the CLI command with --output json flag and unmarshals the result
// Automatically adds --output json to the arguments
func (r *CLIRunner) RunJSON(result interface{}, args ...string) error {
	r.t.Helper()

	// Append --output json to arguments
	argsWithJSON := append(args, "--output", "json")

	stdout, stderr, err := r.Run(argsWithJSON...)
	if err != nil {
		return fmt.Errorf("CLI command failed: %w\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}

	// Unmarshal JSON output
	if err := json.Unmarshal([]byte(stdout), result); err != nil {
		return fmt.Errorf("failed to unmarshal JSON output: %w\noutput: %s", err, stdout)
	}

	return nil
}

// assertFilterRuleFieldMatches asserts that a filter rule field (body or headers) matches the expected JSON.
// The API may return the field as either a string or a parsed map; both are accepted.
func assertFilterRuleFieldMatches(t *testing.T, actual interface{}, expectedJSON string, fieldName string) {
	t.Helper()
	var expectedMap map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(expectedJSON), &expectedMap), "expectedJSON should be valid JSON")
	var actualMap map[string]interface{}
	switch v := actual.(type) {
	case string:
		require.NoError(t, json.Unmarshal([]byte(v), &actualMap), "actual string should be valid JSON")
	case map[string]interface{}:
		actualMap = v
	default:
		t.Fatalf("%s should be string or map, got %T", fieldName, actual)
	}
	assert.Equal(t, expectedMap, actualMap, "%s should match expected JSON", fieldName)
}

// assertResponseStatusCodesMatch asserts that response_status_codes from the API match expected values.
// The API may return codes as strings or numbers; both are accepted.
func assertResponseStatusCodesMatch(t *testing.T, statusCodes interface{}, expected ...string) {
	t.Helper()
	slice, ok := statusCodes.([]interface{})
	require.True(t, ok, "response_status_codes should be an array, got %T", statusCodes)
	require.Len(t, slice, len(expected), "response_status_codes length")
	for i, exp := range expected {
		var actual string
		switch v := slice[i].(type) {
		case string:
			actual = v
		case float64:
			actual = fmt.Sprintf("%.0f", v)
		case int:
			actual = fmt.Sprintf("%d", v)
		default:
			actual = fmt.Sprintf("%v", slice[i])
		}
		assert.Equal(t, exp, actual, "response_status_codes[%d]", i)
	}
}

// generateTimestamp returns a timestamp string in the format YYYYMMDDHHMMSS plus microseconds
// This is used for creating unique test resource names
func generateTimestamp() string {
	now := time.Now()
	// Format: YYYYMMDDHHMMSS plus last 6 digits of Unix nano for uniqueness
	return fmt.Sprintf("%s%d", now.Format("20060102150405"), now.UnixNano()%1000000)
}

// Connection represents a Hookdeck connection for testing
type Connection struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"source"`
	Destination struct {
		ID     string      `json:"id"`
		Name   string      `json:"name"`
		Type   string      `json:"type"`
		Config interface{} `json:"config"`
	} `json:"destination"`
	Rules []map[string]interface{} `json:"rules"`
}

// ConnectionListResponse wraps the list response with pagination.
type ConnectionListResponse struct {
	Models     []Connection           `json:"models"`
	Pagination map[string]interface{} `json:"pagination"`
}

// Source represents a Hookdeck source for testing
type Source struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	URL  string `json:"url"`
}

// Destination represents a Hookdeck destination for testing
type Destination struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Type   string      `json:"type"`
	Config interface{} `json:"config"`
}

// Transformation represents a Hookdeck transformation for testing
type Transformation struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Code string `json:"code"`
}

// Event represents a Hookdeck event for testing
type Event struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	WebhookID string `json:"webhook_id"`
}

// Request represents a Hookdeck request for testing
type Request struct {
	ID string `json:"id"`
	// EventsCount is how many events the request produced. The count filters
	// are checked against it, since "produced no events" is the query that
	// explains a webhook that appears to have gone missing.
	EventsCount int `json:"events_count"`
}

// Attempt represents a Hookdeck attempt for testing
type Attempt struct {
	ID            string `json:"id"`
	EventID       string `json:"event_id"`
	AttemptNumber int    `json:"attempt_number"`
	Status        string `json:"status"`
}

// createTestConnection creates a basic test connection and returns its ID
// The connection uses a WEBHOOK source and CLI destination
func createTestConnection(t *testing.T, cli *CLIRunner) string {
	t.Helper()

	timestamp := generateTimestamp()
	connName := fmt.Sprintf("test-conn-%s", timestamp)
	sourceName := fmt.Sprintf("test-src-%s", timestamp)
	destName := fmt.Sprintf("test-dst-%s", timestamp)

	var conn Connection
	err := cli.RunJSON(&conn,
		"gateway", "connection", "create",
		"--name", connName,
		"--source-name", sourceName,
		"--source-type", "WEBHOOK",
		"--destination-name", destName,
		"--destination-type", "CLI",
		"--destination-cli-path", "/webhooks",
	)
	require.NoError(t, err, "Failed to create test connection")
	require.NotEmpty(t, conn.ID, "Connection ID should not be empty")

	t.Logf("Created test connection: %s (ID: %s)", connName, conn.ID)

	return conn.ID
}

// createTestConnectionWithMockDestination creates a test connection with a MOCK_API destination.
// Events and attempts are generated by the backend without needing a live CLI. Use this for
// inspection tests (event/request/attempt) that need to trigger and then list/get events.
func createTestConnectionWithMockDestination(t *testing.T, cli *CLIRunner) string {
	t.Helper()

	timestamp := generateTimestamp()
	connName := fmt.Sprintf("test-conn-%s", timestamp)
	sourceName := fmt.Sprintf("test-src-%s", timestamp)
	destName := fmt.Sprintf("test-dst-%s", timestamp)

	var conn Connection
	err := cli.RunJSON(&conn,
		"gateway", "connection", "create",
		"--name", connName,
		"--source-name", sourceName,
		"--source-type", "WEBHOOK",
		"--destination-name", destName,
		"--destination-type", "MOCK_API",
	)
	require.NoError(t, err, "Failed to create test connection with mock destination")
	require.NotEmpty(t, conn.ID, "Connection ID should not be empty")

	t.Logf("Created test connection (mock dest): %s (ID: %s)", connName, conn.ID)

	return conn.ID
}

// deleteConnection deletes a connection by ID using the --force flag
// This is safe to use in cleanup functions and won't prompt for confirmation.
// It deletes the connection only; the source and destination created with it are
// deleted by the runner's sweep when the test ends (see resource_cleanup.go).
func deleteConnection(t *testing.T, cli *CLIRunner, id string) {
	t.Helper()

	stdout, stderr, err := cli.Run("gateway", "connection", "delete", id, "--force")
	if err != nil {
		// Log but don't fail the test on cleanup errors
		t.Logf("Warning: Failed to delete connection %s: %v\nstdout: %s\nstderr: %s",
			id, err, stdout, stderr)
		return
	}

	t.Logf("Deleted connection: %s", id)
}

// createTestSource creates a WEBHOOK source and returns its ID
func createTestSource(t *testing.T, cli *CLIRunner) string {
	t.Helper()

	timestamp := generateTimestamp()
	name := fmt.Sprintf("test-src-%s", timestamp)

	var src Source
	err := cli.RunJSON(&src,
		"gateway", "source", "create",
		"--name", name,
		"--type", "WEBHOOK",
	)
	require.NoError(t, err, "Failed to create test source")
	require.NotEmpty(t, src.ID, "Source ID should not be empty")

	t.Logf("Created test source: %s (ID: %s)", name, src.ID)
	return src.ID
}

// deleteSource deletes a source by ID using the --force flag
func deleteSource(t *testing.T, cli *CLIRunner, id string) {
	t.Helper()

	stdout, stderr, err := cli.Run("gateway", "source", "delete", id, "--force")
	if err != nil {
		t.Logf("Warning: Failed to delete source %s: %v\nstdout: %s\nstderr: %s",
			id, err, stdout, stderr)
		return
	}
	t.Logf("Deleted source: %s", id)
}

// createTestDestination creates an HTTP destination with a test URL and returns its ID
func createTestDestination(t *testing.T, cli *CLIRunner) string {
	t.Helper()

	timestamp := generateTimestamp()
	name := fmt.Sprintf("test-dst-%s", timestamp)

	var dst Destination
	err := cli.RunJSON(&dst,
		"gateway", "destination", "create",
		"--name", name,
		"--type", "HTTP",
		"--url", "https://example.com/webhooks",
	)
	require.NoError(t, err, "Failed to create test destination")
	require.NotEmpty(t, dst.ID, "Destination ID should not be empty")

	t.Logf("Created test destination: %s (ID: %s)", name, dst.ID)
	return dst.ID
}

// deleteDestination deletes a destination by ID using the --force flag
func deleteDestination(t *testing.T, cli *CLIRunner, id string) {
	t.Helper()

	stdout, stderr, err := cli.Run("gateway", "destination", "delete", id, "--force")
	if err != nil {
		t.Logf("Warning: Failed to delete destination %s: %v\nstdout: %s\nstderr: %s",
			id, err, stdout, stderr)
		return
	}
	t.Logf("Deleted destination: %s", id)
}

// createTestTransformation creates a transformation with minimal code and returns its ID
func createTestTransformation(t *testing.T, cli *CLIRunner) string {
	t.Helper()

	timestamp := generateTimestamp()
	name := fmt.Sprintf("test-trn-%s", timestamp)
	code := `addHandler("transform", (request, context) => { return request; });`

	var trn Transformation
	err := cli.RunJSON(&trn,
		"gateway", "transformation", "create",
		"--name", name,
		"--code", code,
	)
	require.NoError(t, err, "Failed to create test transformation")
	require.NotEmpty(t, trn.ID, "Transformation ID should not be empty")

	t.Logf("Created test transformation: %s (ID: %s)", name, trn.ID)
	return trn.ID
}

// deleteTransformation deletes a transformation by ID using the --force flag
func deleteTransformation(t *testing.T, cli *CLIRunner, id string) {
	t.Helper()

	stdout, stderr, err := cli.Run("gateway", "transformation", "delete", id, "--force")
	if err != nil {
		t.Logf("Warning: Failed to delete transformation %s: %v\nstdout: %s\nstderr: %s",
			id, err, stdout, stderr)
		return
	}
	t.Logf("Deleted transformation: %s", id)
}

// triggerTestEvent sends a POST request to the given source URL to create a request and event.
// Use after creating a connection; then list events with --connection-id to find the new event.
func triggerTestEvent(t *testing.T, sourceURL string) {
	t.Helper()

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Post(sourceURL, "application/json", strings.NewReader(`{"test":true}`))
	require.NoError(t, err, "POST to source URL failed")
	defer resp.Body.Close()
	require.True(t, resp.StatusCode >= 200 && resp.StatusCode < 300,
		"POST to source URL returned %d", resp.StatusCode)
}

// propagationAttempts and propagationInterval bound every "wait for the API to
// catch up" poll below.
//
// Sixty seconds, not twenty. Twenty was set from a quiet machine and held until
// it did not: TestEventMute waited the whole window out in CI while its two
// neighbours, calling this same helper seconds earlier, returned in about seven.
// The same assumption has now been wrong three times on this branch — a derived
// counter read immediately after its event existed, and a tenant portal that
// took 195 seconds against a 90-second window.
//
// Widening costs nothing on the happy path: every loop below returns as soon as
// the record appears, so a test that took 7 seconds still takes 7. What it buys
// is that 48 call sites stop resting on a 20-second guess.
//
// If one of these starts timing out consistently, that is a real change in the
// API's behaviour and wants measuring, not another doubling.
const (
	propagationAttempts = 30
	propagationInterval = 2 * time.Second
)

// createConnectionAndTriggerEvent creates a test connection with a MOCK_API destination (so events
// are generated without a live CLI), triggers one request via the source URL, then polls for the
// event to appear. Returns connection ID and event ID. Caller should cleanup with deleteConnection(t, cli, connID).
func createConnectionAndTriggerEvent(t *testing.T, cli *CLIRunner) (connID, eventID string) {
	t.Helper()

	connID = createTestConnectionWithMockDestination(t, cli)
	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", connID))
	require.NotEmpty(t, conn.Source.ID, "connection source ID")

	var src Source
	require.NoError(t, cli.RunJSON(&src, "gateway", "source", "get", conn.Source.ID))
	require.NotEmpty(t, src.URL, "source URL")

	triggerTestEvent(t, src.URL)

	// Poll for event to appear (API may take a few seconds)
	type EventListResponse struct {
		Models []Event `json:"models"`
	}
	for i := 0; i < propagationAttempts; i++ {
		time.Sleep(propagationInterval)
		var resp EventListResponse
		require.NoError(t, cli.RunJSON(&resp, "gateway", "event", "list", "--connection-id", connID, "--limit", "1"))
		if len(resp.Models) > 0 {
			return connID, resp.Models[0].ID
		}
	}
	require.Failf(t, "no event appeared",
		"expected at least one event after trigger; polled %d times over %s and saw none",
		propagationAttempts, propagationAttempts*propagationInterval)
	return "", ""
}

// pollForRequestsBySourceID polls gateway request list by source ID until at least one request
// appears or the timeout (10 attempts × 2s) is reached. Use after triggering an event when the test
// requires at least one request; fails the test if none appear (no skip).
func pollForRequestsBySourceID(t *testing.T, cli *CLIRunner, sourceID string) []Request {
	t.Helper()
	type RequestListResponse struct {
		Models []Request `json:"models"`
	}
	for i := 0; i < propagationAttempts; i++ {
		time.Sleep(propagationInterval)
		var resp RequestListResponse
		require.NoError(t, cli.RunJSON(&resp, "gateway", "request", "list", "--source-id", sourceID, "--limit", "5"))
		if len(resp.Models) > 0 {
			return resp.Models
		}
	}
	require.Failf(t, "no request appeared",
		"expected at least one request after trigger; polled %d times over %s and saw none",
		propagationAttempts, propagationAttempts*propagationInterval)
	return nil
}

// pollForAttemptsByEventID polls gateway attempt list by event ID until at least one attempt
// appears or the timeout (10 attempts × 2s) is reached. Use after createConnectionAndTriggerEvent
// when the test requires attempts; attempt creation may lag behind event creation.
func pollForAttemptsByEventID(t *testing.T, cli *CLIRunner, eventID string) []Attempt {
	t.Helper()
	type AttemptListResponse struct {
		Models []Attempt `json:"models"`
	}
	for i := 0; i < propagationAttempts; i++ {
		time.Sleep(propagationInterval)
		var resp AttemptListResponse
		require.NoError(t, cli.RunJSON(&resp, "gateway", "attempt", "list", "--event-id", eventID, "--limit", "5"))
		if len(resp.Models) > 0 {
			return resp.Models
		}
	}
	require.Failf(t, "no attempt appeared",
		"expected at least one attempt after trigger; polled %d times over %s and saw none",
		propagationAttempts, propagationAttempts*propagationInterval)
	return nil
}

// Issue is a minimal issue model for acceptance tests.
type Issue struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Type   string `json:"type"`
}

// createConnectionWithFailingTransformationAndIssue creates a connection with a
// transformation that throws, triggers an event, and polls until a transformation
// issue appears. Returns connID and issueID. Caller must cleanup with
// deleteConnection(t, cli, connID). Fails the test if no issue appears within ~40s.
func createConnectionWithFailingTransformationAndIssue(t *testing.T, cli *CLIRunner) (connID, issueID string) {
	t.Helper()

	timestamp := generateTimestamp()
	connName := fmt.Sprintf("test-issue-conn-%s", timestamp)
	sourceName := fmt.Sprintf("test-issue-src-%s", timestamp)
	destName := fmt.Sprintf("test-issue-dst-%s", timestamp)
	// Transformation that throws with a unique message so each run produces a distinct issue
	// (avoids backend deduplication when multiple tests run in sequence).
	transformCode := fmt.Sprintf(`addHandler("transform", (request, context) => { throw new Error("acceptance test %s"); });`, timestamp)

	var conn Connection
	err := cli.RunJSON(&conn,
		"gateway", "connection", "create",
		"--name", connName,
		"--source-name", sourceName,
		"--source-type", "WEBHOOK",
		"--destination-name", destName,
		"--destination-type", "MOCK_API",
		"--rule-transform-name", "fail-transform",
		"--rule-transform-code", transformCode,
	)
	require.NoError(t, err, "Failed to create connection with failing transformation")
	require.NotEmpty(t, conn.ID, "Connection ID should not be empty")

	var getConn Connection
	require.NoError(t, cli.RunJSON(&getConn, "gateway", "connection", "get", conn.ID))
	require.NotEmpty(t, getConn.Source.ID, "connection source ID")

	var src Source
	require.NoError(t, cli.RunJSON(&src, "gateway", "source", "get", getConn.Source.ID))
	require.NotEmpty(t, src.URL, "source URL")

	triggerTestEvent(t, src.URL)

	type issueListResp struct {
		Models []Issue `json:"models"`
	}
	// After a previous issue is dismissed/resolved, the backend creates a new issue for
	// a new occurrence; allow enough time for that when running as second test in suite.
	for i := 0; i < 45; i++ {
		time.Sleep(2 * time.Second)
		var resp issueListResp
		require.NoError(t, cli.RunJSON(&resp, "gateway", "issue", "list", "--type", "transformation", "--status", "OPENED", "--limit", "5", "--order-by", "last_seen_at", "--dir", "desc"))
		if len(resp.Models) > 0 {
			return conn.ID, resp.Models[0].ID
		}
	}
	require.Fail(t, "expected at least one transformation issue after trigger (waited ~90s)")
	return "", ""
}

// dismissIssue dismisses (deletes) an issue so the slot is freed for the next test.
// Use in test cleanup after every test that creates an issue.
func dismissIssue(t *testing.T, cli *CLIRunner, issueID string) {
	t.Helper()
	stdout, stderr, err := cli.Run("gateway", "issue", "dismiss", issueID, "--force")
	if err != nil {
		t.Logf("Warning: Failed to dismiss issue %s: %v\nstdout: %s\nstderr: %s", issueID, err, stdout, stderr)
		return
	}
	t.Logf("Dismissed issue: %s", issueID)
}

// assertContains checks if a string contains a substring
func assertContains(t *testing.T, s, substr, msgAndArgs string) {
	t.Helper()
	if !strings.Contains(s, substr) {
		t.Errorf("Expected string to contain %q but it didn't: %s\nActual: %s", substr, msgAndArgs, s)
	}
}

// RequireCLIAuthentication forces fresh CLI authentication for tests that need human interaction.
// This helper:
// 1. Clears any existing authentication
// 2. Runs `hookdeck login` for the user
// 3. Prompts user to complete browser authentication
// 4. Waits for user confirmation (Enter key)
// 5. Verifies authentication succeeded via `hookdeck whoami`
// 6. Fails the test if authentication doesn't succeed
//
// This ensures tests always run with fresh human-interactive CLI login.
func RequireCLIAuthentication(t *testing.T) string {
	t.Helper()

	// Get project root for running commands
	projectRoot, err := filepath.Abs("../..")
	require.NoError(t, err, "Failed to get project root path")

	mainGoPath := filepath.Join(projectRoot, "main.go")

	fmt.Println("\n🔐 Fresh Authentication Required")
	fmt.Println("=================================")
	fmt.Println("These tests require fresh CLI authentication with project access.")
	fmt.Println()

	// Open /dev/tty before clearing anything. The login below needs a
	// terminal, and clearing first meant a run without one (an agent or a
	// script) deleted the developer's login and then failed.
	tty, err := os.Open("/dev/tty")
	require.NoError(t, err, "Failed to open /dev/tty - tests must be run in an interactive terminal")
	defer tty.Close()

	// Step 1: Clear existing authentication
	fmt.Println("Step 1: Clearing existing authentication...")

	// Run logout command to clear authentication
	logoutCmd := exec.Command("go", "run", mainGoPath, "logout")
	logoutCmd.Dir = projectRoot
	logoutCmd.Stdout = os.Stdout
	logoutCmd.Stderr = os.Stderr
	_ = logoutCmd.Run() // Ignore errors - logout might fail if not logged in

	// Also delete config file directly to ensure clean state
	homeDir, err := os.UserHomeDir()
	if err == nil {
		configPath := filepath.Join(homeDir, ".config", "hookdeck", "config.toml")
		_ = os.Remove(configPath) // Ignore errors - file might not exist
	}

	fmt.Println("✅ Authentication cleared")
	fmt.Println()

	// Step 2: Start login process
	fmt.Println("Step 2: Starting login process...")
	fmt.Println()
	fmt.Println("Running: hookdeck login")
	fmt.Println("(The login command will prompt you to press Enter before opening the browser)")
	fmt.Println()

	// Run login command interactively - user will see project selection
	// CRITICAL: Connect directly to /dev/tty for full interactivity
	loginCmd := exec.Command("go", "run", mainGoPath, "login")
	loginCmd.Dir = projectRoot
	loginCmd.Stdout = os.Stdout
	loginCmd.Stderr = os.Stderr
	loginCmd.Stdin = tty // Use the actual terminal device, not os.Stdin

	// Run the command and let it inherit the terminal completely
	err = loginCmd.Run()
	require.NoError(t, err, "Login command failed - please ensure you completed browser authentication and project selection")

	fmt.Println()

	// Step 3: Verify authentication
	fmt.Println("Verifying authentication...")

	whoamiCmd := exec.Command("go", "run", mainGoPath, "whoami")
	whoamiCmd.Dir = projectRoot
	var whoamiOut bytes.Buffer
	whoamiCmd.Stdout = &whoamiOut
	whoamiCmd.Stderr = &whoamiOut

	err = whoamiCmd.Run()
	require.NoError(t, err, "Authentication verification failed. Please ensure you completed the login process.\nOutput: %s", whoamiOut.String())

	whoamiOutput := whoamiOut.String()
	require.Contains(t, whoamiOutput, "Logged in as", "whoami output should contain 'Logged in as'")

	// Extract and display user info from whoami output
	lines := strings.Split(whoamiOutput, "\n")
	for _, line := range lines {
		if strings.Contains(line, "Logged in as") {
			fmt.Printf("✅ Authenticated successfully: %s\n", strings.TrimSpace(line))
			break
		}
	}
	fmt.Println()

	// Step 4: Let user select project to use for testing (safety measure)
	fmt.Println("⚠️  Project Selection for Testing")
	fmt.Println("====================================")
	fmt.Println("To avoid accidentally running tests against a production project,")
	fmt.Println("please select which project to use for these tests.")
	fmt.Println()
	fmt.Println("Running: hookdeck project use")
	fmt.Println()

	// Run project use interactively to let user select test project
	projectUseCmd := exec.Command("go", "run", mainGoPath, "project", "use")
	projectUseCmd.Dir = projectRoot
	projectUseCmd.Stdout = os.Stdout
	projectUseCmd.Stderr = os.Stderr
	projectUseCmd.Stdin = tty

	err = projectUseCmd.Run()
	require.NoError(t, err, "Failed to select project")

	fmt.Println()

	// Get the selected project via whoami again
	whoamiCmd2 := exec.Command("go", "run", mainGoPath, "whoami")
	whoamiCmd2.Dir = projectRoot
	var whoamiOut2 bytes.Buffer
	whoamiCmd2.Stdout = &whoamiOut2
	whoamiCmd2.Stderr = &whoamiOut2

	err = whoamiCmd2.Run()
	require.NoError(t, err, "Failed to verify project selection")

	selectedWhoami := whoamiOut2.String()
	fmt.Println("✅ Tests will run against:")
	for _, line := range strings.Split(selectedWhoami, "\n") {
		if strings.Contains(line, "on project") {
			fmt.Printf("   %s\n", strings.TrimSpace(line))
			break
		}
	}
	fmt.Println()

	// Return the final whoami output so tests can parse org/project if needed
	return selectedWhoami
}

// ParseOrgAndProjectFromWhoami extracts organization and project names from whoami output.
// Expected format: "Logged in as ... on project PROJECT_NAME in organization ORG_NAME"
func ParseOrgAndProjectFromWhoami(t *testing.T, whoamiOutput string) (org, project string) {
	t.Helper()

	lines := strings.Split(whoamiOutput, "\n")
	for _, line := range lines {
		if strings.Contains(line, "on project") && strings.Contains(line, "in organization") {
			// Extract project name (between "on project " and " in organization")
			projectStart := strings.Index(line, "on project ") + len("on project ")
			projectEnd := strings.Index(line, " in organization")
			if projectStart > 0 && projectEnd > projectStart {
				project = strings.TrimSpace(line[projectStart:projectEnd])
			}

			// Extract org name (after "in organization ")
			orgStart := strings.Index(line, "in organization ") + len("in organization ")
			if orgStart > 0 && orgStart < len(line) {
				org = strings.TrimSpace(line[orgStart:])
			}

			break
		}
	}

	require.NotEmpty(t, org, "Failed to parse organization from whoami output: %s", whoamiOutput)
	require.NotEmpty(t, project, "Failed to parse project from whoami output: %s", whoamiOutput)

	return org, project
}

// GetCurrentOrgAndProject returns the current organization and project from whoami.
// This is useful for tests that need to know which project they're working with.
func GetCurrentOrgAndProject(t *testing.T) (org, project string) {
	t.Helper()

	// Get project root for running commands
	projectRoot, err := filepath.Abs("../..")
	require.NoError(t, err, "Failed to get project root path")

	mainGoPath := filepath.Join(projectRoot, "main.go")

	whoamiCmd := exec.Command("go", "run", mainGoPath, "whoami")
	whoamiCmd.Dir = projectRoot
	var whoamiOut bytes.Buffer
	whoamiCmd.Stdout = &whoamiOut
	whoamiCmd.Stderr = &whoamiOut

	err = whoamiCmd.Run()
	require.NoError(t, err, "Failed to run whoami: %s", whoamiOut.String())

	return ParseOrgAndProjectFromWhoami(t, whoamiOut.String())
}

// RequireCLIAuthenticationOnce calls RequireCLIAuthentication only once per test run.
// Use this when running multiple manual tests to avoid repeated authentication.
var authenticationDone = false
var cachedWhoamiOutput string

func RequireCLIAuthenticationOnce(t *testing.T) string {
	t.Helper()

	if !authenticationDone {
		cachedWhoamiOutput = RequireCLIAuthentication(t)
		authenticationDone = true
	} else {
		fmt.Println("✅ Already authenticated (from previous test)")
		fmt.Println()
	}

	return cachedWhoamiOutput
}

// ruleOrderTransformCode is a pass-through transformation for rule order tests.
const ruleOrderTransformCode = `addHandler("transform", (request, context) => request);`

// getConnectionRuleTypes fetches a connection and returns its rule types in stored order.
func getConnectionRuleTypes(t *testing.T, cli *CLIRunner, id string) []string {
	t.Helper()

	var conn Connection
	require.NoError(t, cli.RunJSON(&conn, "gateway", "connection", "get", id), "Should get connection %s", id)
	types := make([]string, 0, len(conn.Rules))
	for _, rule := range conn.Rules {
		ruleType, _ := rule["type"].(string)
		types = append(types, ruleType)
	}
	return types
}
