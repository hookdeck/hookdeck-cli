/*
Copyright © 2020 NAME HERE <EMAIL ADDRESS>

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/
package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/term"

	"github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/mcpcore"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
	"github.com/hookdeck/hookdeck-cli/pkg/version"
	"github.com/spf13/cobra"
)

var Config config.Config

var rootCmd = &cobra.Command{
	Use:           "hookdeck",
	SilenceUsage:  true,
	SilenceErrors: true,
	Version:       version.Version,
	Short:         "A CLI to forward events received on Hookdeck to your local server.",
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		initTelemetry(cmd)
	},
}

// initTelemetry populates the process-wide telemetry singleton before any
// command runs. Commands that override PersistentPreRun (e.g. connection)
// must call this explicitly — Cobra does not chain PersistentPreRun.
func initTelemetry(cmd *cobra.Command) {
	tel := hookdeck.GetTelemetryInstance()
	tel.SetDisabled(Config.TelemetryDisabled)
	tel.SetSource("cli")
	tel.SetEnvironment(hookdeck.DetectEnvironment())
	tel.SetCommandContext(cmd)
	tel.SetCommandFlagsFromCobra(cmd)
	tel.SetDeviceName(Config.DeviceName)
	if tel.InvocationID == "" {
		tel.SetInvocationID(hookdeck.NewInvocationID())
	}
}

// RootCmd returns the root command for use by tools (e.g. generate-reference).
func RootCmd() *cobra.Command {
	return rootCmd
}

// addConnectionCmdTo registers the connection command tree on a parent so that
// "connection" (and alias "connections") is available there. Call twice to expose
// the same subcommands under both gateway and root (backward compat).
// Command definitions live only in newConnectionCmd(); this just registers the result.
func addConnectionCmdTo(parent *cobra.Command) {
	parent.AddCommand(newConnectionCmd().cmd)
}

// actionableError carries recovery guidance specific to how a command failed,
// and must be shown instead of Execute's generic recovery text.
//
// Without it, a wrapped API error loses its context: IsUnauthorizedError matches
// through errors.As *and* through a "status code: 401" substring check, so any
// 401 — however specific the cause — is rewritten as the generic "your API key
// is invalid or expired" message. That is exactly wrong for a case like a
// Project API key rejected from HOOKDECK_API_KEY, where the useful part is which
// kind of key belongs in which flag.
type actionableError struct {
	err error
}

func (e *actionableError) Error() string { return e.err.Error() }

// Unwrap keeps the underlying API error inspectable. Execute checks for
// actionableError before its 401 handling, so exposing the cause here does not
// let the generic message win.
func (e *actionableError) Unwrap() error { return e.err }

// alreadyReportedError marks an error whose message the command has already
// written to stderr itself. Execute exits non-zero without printing it again.
//
// This exists for commands producing machine-readable output: Execute's default
// branch prints errors to stdout, which for `--output json` would append prose
// to the JSON and stop the whole stream parsing. The command writes the reason
// to stderr, keeps stdout pure, and returns this so the exit code still says it
// failed.
type alreadyReportedError struct {
	err error
}

func (e *alreadyReportedError) Error() string { return e.err.Error() }

func (e *alreadyReportedError) Unwrap() error { return e.err }

// newAlreadyReportedError marks an error as already written to stderr.
func newAlreadyReportedError(err error) error {
	return &alreadyReportedError{err: err}
}

// newActionableError marks an error as carrying its own recovery guidance.
func newActionableError(err error) error {
	return &actionableError{err: err}
}

// stdinIsTerminal reports whether stdin is attached to a terminal.
// Declared as a variable so tests can substitute it.
var stdinIsTerminal = func() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// authFallback describes what to do when a command fails because no credentials
// are configured.
type authFallback int

const (
	// authFallbackMCP reports the problem on stderr; stdout carries JSON-RPC.
	authFallbackMCP authFallback = iota
	// authFallbackNonInteractive reports how to authenticate without a terminal.
	authFallbackNonInteractive
	// authFallbackRunLogin drops into interactive browser sign-in.
	authFallbackRunLogin
)

// resolveAuthFallback picks the recovery path for a missing-credentials failure.
// Interactive sign-in is only viable with a terminal: it blocks on Enter, opens a
// browser, and polls for ~4 minutes, so choosing it in CI, Docker or an agent
// turns a fast, fixable error into a hang.
func resolveAuthFallback(isMCP, interactiveStdin bool) authFallback {
	switch {
	case isMCP:
		return authFallbackMCP
	case !interactiveStdin:
		return authFallbackNonInteractive
	default:
		return authFallbackRunLogin
	}
}

// nonInteractiveAuthHelp lists the ways to authenticate without a terminal. It is
// shown instead of dropping into browser sign-in, which cannot complete without
// one.
const nonInteractiveAuthHelp = `No terminal is attached, so browser sign-in cannot run.

Authenticate without a terminal using one of:
  hookdeck ci --api-key <project-api-key>   (or set HOOKDECK_API_KEY)
  hookdeck login --cli-key <cli-key>

Or run ` + "`hookdeck login`" + ` in an interactive terminal.`

// Execute adds all child commands to the root command and sets flags appropriately.
// This is called by main.main(). It only needs to happen once to the rootCmd.
func Execute() {
	mcpGroup := argvMCPGroup(os.Args)
	isMCP := mcpGroup != ""
	mcpLoginTool := mcpLoginToolName()
	// ExecuteC, not Execute, for the command that actually failed: an unknown
	// subcommand of a group is rejected by the group, and the message has to
	// name that group rather than the root. See unknownCommandMessage.
	failed, err := rootCmd.ExecuteC()
	if err != nil {
		errString := err.Error()
		isLoginRequiredError := errString == validators.ErrAPIKeyNotConfigured.Error() || errString == validators.ErrDeviceNameNotConfigured.Error()

		switch {
		case isLoginRequiredError:
			errRunes := []rune(errString)
			errRunes[0] = unicode.ToUpper(errRunes[0])
			capitalized := string(errRunes)

			switch resolveAuthFallback(isMCP, stdinIsTerminal()) {
			case authFallbackMCP:
				// MCP uses JSON-RPC on stdout; do not run interactive login or print recovery text there.
				fmt.Fprintf(os.Stderr, "%s. Use %s in the MCP session (or run `hookdeck login` in a terminal).\n", capitalized, mcpLoginTool)
				os.Exit(1)
			case authFallbackNonInteractive:
				if argvWantsJSON(os.Args) {
					printCLIError(os.Stdout, capitalized+".\n\n"+nonInteractiveAuthHelp, true)
				} else {
					fmt.Fprintf(os.Stderr, "%s.\n\n%s\n", capitalized, nonInteractiveAuthHelp)
				}
				os.Exit(1)
			}

			fmt.Printf("%s. Running `hookdeck login`...\n", capitalized)
			loginCommand, _, err := rootCmd.Find([]string{"login"})

			if err != nil {
				fmt.Println(err)
			}

			err = loginCommand.RunE(&cobra.Command{}, []string{})

			if err != nil {
				fmt.Println(err)
			}

		case strings.Contains(errString, "unknown command"):
			msg := unknownCommandMessage(failed, errString)
			if isMCP {
				fmt.Fprintln(os.Stderr, msg)
			} else {
				printCLIError(os.Stdout, msg, argvWantsJSON(os.Args))
			}

		case errors.As(err, new(*alreadyReportedError)):
			// The command already wrote the reason to stderr; printing it here
			// would duplicate it, and on stdout would corrupt --output json.

		case errors.As(err, new(*actionableError)):
			// The command already explained what to do; do not replace it with
			// the generic recovery text below.
			if isMCP {
				fmt.Fprintln(os.Stderr, err)
			} else {
				printCLIError(os.Stdout, err.Error(), argvWantsJSON(os.Args))
			}

		default:
			if hookdeck.IsUnauthorizedError(err) {
				// Lead with whatever the API said. The generic text is a guess:
				// a bare 401 cannot tell an expired key from a wrong-type one.
				msg := "Authentication failed: your API key is invalid or expired.\n\n"
				if serverMsg := unauthorizedServerMessage(err); serverMsg != "" {
					msg = "Authentication failed: " + serverMsg + "\n\n"
				}
				msg += "Sign in again: run `hookdeck login` (browser sign-in), or `hookdeck login -i` / `hookdeck --api-key <key> login`."
				if isMCP {
					// Only an MCP session can act on this; in a terminal it is
					// advice about a tool the reader has no way to call. The
					// tool name is derived rather than hardcoded so it follows
					// the login tool wherever it is registered.
					fmt.Fprintln(os.Stderr, msg+"\n\nMCP: use "+mcpLoginTool+" with reauth: true.")
				} else {
					printCLIError(os.Stdout, msg, argvWantsJSON(os.Args))
				}
			} else if isMCP {
				fmt.Fprintln(os.Stderr, withMFASetupLink(err, Config.DashboardBaseURL))
			} else {
				printCLIError(os.Stdout, withMFASetupLink(err, Config.DashboardBaseURL), argvWantsJSON(os.Args))
			}
		}

		os.Exit(1)
	}
}

// argvWantsJSON reports whether argv asks for machine-readable output with
// `--output json` or `--output=json`.
func argvWantsJSON(argv []string) bool {
	for i, a := range argv {
		if a == "--output" && i+1 < len(argv) && strings.TrimSpace(argv[i+1]) == "json" {
			return true
		}
		if strings.HasPrefix(a, "--output=") && strings.TrimSpace(strings.TrimPrefix(a, "--output=")) == "json" {
			return true
		}
	}
	return false
}

// printCLIError writes a failure message to w. With --output json it writes
// {"error":{"message":...}} instead of prose, so a caller that parses stdout as
// JSON gets one shape for success and failure.
func printCLIError(w io.Writer, msg string, asJSON bool) {
	if asJSON {
		if b, err := json.Marshal(map[string]map[string]string{"error": {"message": msg}}); err == nil {
			fmt.Fprintln(w, string(b))
			return
		}
	}
	fmt.Fprintln(w, msg)
}

// mcpCommandGroups are the command groups that have an `mcp` subcommand. Every
// one of them speaks JSON-RPC on stdout, so they share the stdout hygiene and
// authentication fallback rules.
var mcpCommandGroups = []string{"gateway", "outpost"}

// argvContainsMCP reports whether argv invokes a `<group> mcp` command.
func argvContainsMCP(argv []string) bool {
	return argvMCPGroup(argv) != ""
}

// argvMCPGroup returns the command group of a `<group> mcp` invocation, or "".
// It ignores global flags and flag values (e.g. --profile name, -p name) so
// detection stays accurate.
func argvMCPGroup(argv []string) string {
	if len(argv) < 3 {
		return ""
	}
	pos := globalPositionalArgs(argv[1:])
	for i := 0; i < len(pos)-1; i++ {
		if pos[i+1] != "mcp" {
			continue
		}
		for _, group := range mcpCommandGroups {
			if pos[i] == group {
				return group
			}
		}
	}
	return ""
}

// mcpLoginToolName returns the login tool exposed by every group's MCP server,
// so pre-startup errors point at a tool that exists in that session.
//
// It takes no group because there is nothing to vary. Signing in is a platform
// operation rather than a product one, so each server registers it under the
// platform prefix whatever its own tool prefix is — see
// mcpcore.Server.platformToolName. Deriving the name from the group instead
// produced outpost_login, which no server registers, so the one message whose
// job is to say what to do next named a tool the agent could not call.
func mcpLoginToolName() string {
	return mcpcore.DefaultPlatformPrefix + "_login"
}

// flagNeedsNextArg lists global flags that consume the next argv token as their value.
// Keep in sync with the PersistentFlags registered in init() below.
var flagNeedsNextArg = map[string]bool{
	"profile":          true,
	"p":                true,
	"cli-key":          true,
	"api-key":          true,
	"hookdeck-config":  true,
	"device-name":      true,
	"log-level":        true,
	"color":            true,
	"api-base":         true,
	"outpost-api-base": true,
	"dashboard-base":   true,
	"console-base":     true,
	"inspect-base":     true,
	"ws-base":          true,
}

// globalPositionalArgs returns argv arguments that are not global flags or flag values,
// stopping at `--` (which ends flag parsing; remaining tokens are positional).
func globalPositionalArgs(args []string) []string {
	var out []string
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			return append(out, args[i+1:]...)
		}
		if !strings.HasPrefix(a, "-") {
			return append(out, args[i:]...)
		}
		if strings.HasPrefix(a, "--") {
			body := strings.TrimPrefix(a, "--")
			name := body
			hasEq := false
			if j := strings.IndexByte(body, '='); j >= 0 {
				name = body[:j]
				hasEq = true
			}
			i++
			if flagNeedsNextArg[name] && !hasEq {
				if i < len(args) && !strings.HasPrefix(args[i], "-") {
					i++
				}
			}
			continue
		}
		// Short flags: support -p <profile> only; other shorts consume one token.
		if a == "-p" {
			i++
			if i < len(args) && !strings.HasPrefix(args[i], "-") {
				i++
			}
			continue
		}
		i++
	}
	return out
}

func init() {
	cobra.OnInitialize(Config.InitConfig)

	rootCmd.PersistentFlags().StringVarP(&Config.Profile.Name, "profile", "p", "", fmt.Sprintf("profile name (default \"%s\")", hookdeck.DefaultProfileName))

	rootCmd.PersistentFlags().StringVar(&Config.Profile.APIKey, "cli-key", "", "Hookdeck CLI key (e.g. from dashboard onboarding or hookdeck login)")
	// Hidden for the same reason as --api-key below: authentication is a
	// command-specific flag (`hookdeck login --cli-key`, `hookdeck listen
	// --cli-key`, `hookdeck ci --api-key`), not a global one — see README
	// "CLI authentication keys" and AGENTS.md. The flag keeps working for
	// existing callers; it just stops being advertised as a global option in
	// generated help and REFERENCE.md.
	rootCmd.PersistentFlags().MarkHidden("cli-key")

	rootCmd.PersistentFlags().StringVar(&Config.Profile.APIKey, "api-key", "", "Your API key to use for the command")
	rootCmd.PersistentFlags().MarkHidden("api-key")

	rootCmd.PersistentFlags().StringVar(&Config.Color, "color", "", "turn on/off color output (on, off, auto)")

	rootCmd.PersistentFlags().StringVar(&Config.ConfigFileFlag, "hookdeck-config", "", "path to the CLI config file to read and write. Overrides config discovery: without it the CLI uses ./.hookdeck/config.toml when that exists, otherwise $HOME/.config/hookdeck/config.toml")

	rootCmd.PersistentFlags().StringVar(&Config.DeviceName, "device-name", "", "device name")

	rootCmd.PersistentFlags().StringVar(&Config.LogLevel, "log-level", "info", "log level (debug, info, warn, error)")

	rootCmd.PersistentFlags().BoolVar(&Config.Insecure, "insecure", false, "Allow invalid TLS certificates")

	// Hidden configuration flags, useful for dev/debugging
	rootCmd.PersistentFlags().StringVar(&Config.APIBaseURL, "api-base", "", fmt.Sprintf("Sets the API base URL (default \"%s\")", hookdeck.DefaultAPIBaseURL))
	rootCmd.PersistentFlags().MarkHidden("api-base")

	rootCmd.PersistentFlags().StringVar(&Config.OutpostAPIBaseURL, "outpost-api-base", "", fmt.Sprintf("Sets the Outpost API base URL (default \"%s\")", hookdeck.DefaultOutpostAPIBaseURL))
	rootCmd.PersistentFlags().MarkHidden("outpost-api-base")

	rootCmd.PersistentFlags().StringVar(&Config.DashboardBaseURL, "dashboard-base", "", fmt.Sprintf("Sets the web dashboard base URL (default \"%s\")", hookdeck.DefaultDashboardBaseURL))
	rootCmd.PersistentFlags().MarkHidden("dashboard-base")

	rootCmd.PersistentFlags().StringVar(&Config.ConsoleBaseURL, "console-base", "", fmt.Sprintf("Sets the web console base URL (default \"%s\")", hookdeck.DefaultConsoleBaseURL))
	// Nothing reads it since guest links moved to Hookdeck Inspect. Kept so existing
	// scripts don't fail on an unknown flag; cobra hides it and prints a warning.
	rootCmd.PersistentFlags().MarkDeprecated("console-base", "guest links now open Hookdeck Inspect; use --inspect-base instead")

	rootCmd.PersistentFlags().StringVar(&Config.InspectBaseURL, "inspect-base", "", fmt.Sprintf("Sets the Hookdeck Inspect base URL, used for guest links (default \"%s\")", hookdeck.DefaultInspectBaseURL))
	rootCmd.PersistentFlags().MarkHidden("inspect-base")

	rootCmd.PersistentFlags().StringVar(&Config.WSBaseURL, "ws-base", "", fmt.Sprintf("Sets the Websocket base URL (default \"%s\")", hookdeck.DefaultWebsocektURL))
	rootCmd.PersistentFlags().MarkHidden("ws-base")

	rootCmd.Flags().BoolP("version", "v", false, "Get the version of the Hookdeck CLI")

	rootCmd.AddCommand(newCICmd().cmd)
	rootCmd.AddCommand(newLoginCmd().cmd)
	rootCmd.AddCommand(newLogoutCmd().cmd)
	rootCmd.AddCommand(newListenCmd().cmd)
	rootCmd.AddCommand(newCompletionCmd().cmd)
	rootCmd.AddCommand(newWhoamiCmd().cmd)
	rootCmd.AddCommand(newProjectCmd().cmd)
	rootCmd.AddCommand(newGatewayCmd().cmd)
	addOutpostCmdTo(rootCmd)
	rootCmd.AddCommand(newTelemetryCmd().cmd)
	// Backward compat: same connection command tree also at root (single definition in newConnectionCmd)
	addConnectionCmdTo(rootCmd)

	// Must stay last: it walks the assembled tree. See markGroupCommands.
	markGroupCommands(rootCmd)
}

// unknownCommandPattern matches the wording cobra uses for an unknown
// subcommand, from legacyArgs at the root and from cobra.NoArgs on a group
// command. Capturing the two names from the message rather than from os.Args is
// what makes the message correct at any depth: os.Args[1] is the *group* when
// the unknown word is a subcommand of one, so `hookdeck project create` used to
// report `Unknown command "project" for "hookdeck". Did you mean "project"?`.
var unknownCommandPattern = regexp.MustCompile(`unknown command "([^"]*)" for "([^"]*)"`)

// unknownCommandMessage renders the recovery text for an unknown (sub)command.
// failed is the command that rejected it, used only for spelling suggestions.
func unknownCommandMessage(failed *cobra.Command, errString string) string {
	name, parent := "", rootCmd.CommandPath()
	if m := unknownCommandPattern.FindStringSubmatch(errString); m != nil {
		name, parent = m[1], m[2]
	} else if len(os.Args) > 1 {
		name = os.Args[1]
	}

	suggStr := "\nS"
	if failed != nil {
		// cobra only defaults this inside findSuggestions, which cobra.NoArgs
		// does not call — so without it a group command offers no spelling
		// suggestions at all, while the root (which goes through legacyArgs)
		// does.
		if failed.SuggestionsMinimumDistance <= 0 {
			failed.SuggestionsMinimumDistance = 2
		}
		if best := closestSuggestion(name, failed.SuggestionsFor(name)); best != "" {
			suggStr = fmt.Sprintf(" Did you mean \"%s\"?\nIf not, s", best)
		}
	}

	return fmt.Sprintf("Unknown command \"%s\" for \"%s\".%s"+
		"ee \"%s --help\" for a list of available commands.",
		name, parent, suggStr, parent)
}

// closestSuggestion picks the likeliest of cobra's candidates.
//
// SuggestionsFor returns them in registration order, not in order of
// similarity, and the message only has room for one. Taking the first gave
// `hookdeck outpost tenant lst` → `Did you mean "get"?` while "list" was in the
// same list, because "get" happened to be registered earlier and is also two
// edits away. A prefix match wins outright; otherwise the fewest edits does.
func closestSuggestion(typed string, candidates []string) string {
	best, bestScore := "", 0
	for _, candidate := range candidates {
		score := editDistance(typed, candidate)
		if strings.HasPrefix(strings.ToLower(candidate), strings.ToLower(typed)) {
			score = -1
		}
		if best == "" || score < bestScore {
			best, bestScore = candidate, score
		}
	}
	return best
}

// editDistance is the Levenshtein distance between two strings, case-folded.
// cobra computes this internally but does not expose it.
func editDistance(a, b string) int {
	ar, br := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	prev := make([]int, len(br)+1)
	curr := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		curr[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, min(curr[j-1]+1, prev[j-1]+cost))
		}
		prev, curr = curr, prev
	}
	return prev[len(br)]
}

// unauthorizedServerMessage returns the API's own explanation for a 401, if it
// gave one. These endpoints currently answer with a bare "Unauthorized", so it
// usually returns empty and the caller falls back to generic guidance.
func unauthorizedServerMessage(err error) string {
	var apiErr *hookdeck.APIError
	if !errors.As(err, &apiErr) {
		return ""
	}
	msg := strings.TrimSpace(apiErr.Message)
	// APIError.Message is not always the server's words: for a non-JSON body
	// checkAndPrintError synthesizes "unexpected http status code: ..." and
	// stores it here. Printing that back is worse than the generic guidance.
	if msg == "" || strings.HasPrefix(msg, "unexpected http status code:") {
		return ""
	}
	// The bare status word says nothing the status code did not.
	if strings.EqualFold(msg, "unauthorized") {
		return ""
	}
	return msg
}
