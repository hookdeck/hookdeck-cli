package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/hookdeck/hookdeck-cli/pkg/ansi"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/login"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

type loginCmd struct {
	cmd         *cobra.Command
	interactive bool
	local       bool
	cli_key     string
	agent       bool
	inspect     bool
	email       string
	noWait      bool
	output      string
}

func newLoginCmd() *loginCmd {
	lc := &loginCmd{}

	lc.cmd = &cobra.Command{
		Use:   "login",
		Args:  validators.NoArgs,
		Short: "Login to your Hookdeck account",
		Long: `Login to your Hookdeck account to setup the CLI.

With an unclaimed Gateway project, this starts the same six-digit approval as 'hookdeck claim'.
Use --no-wait to print the link and code, then run 'hookdeck claim --poll' after approval.
Inspect needs no claim. With only an Inspect sandbox, login opens optional browser sign-up.
Use --inspect to sign up for that sandbox when the profile also has Gateway.
After Gateway approval, login follows the selected project. Inspect sign-up uses the
existing profile and cannot be combined with --local.

Use --cli-key with a claimed CLI client key from the Hookdeck product (for example Event Gateway
onboarding or Console CLI authorization). Use a new --profile name when signing in with a
different key if your current profile holds an Inspect login or a pending claim.

Use --agent for headless AI agent sign-up (auth.md). Without --email, it creates an unclaimed agent
account immediately (claim it later with 'hookdeck claim'). With --email, it requests access to an
existing user's account and waits for approval (or returns immediately with --no-wait).`,
		Example: `  $ hookdeck login
  $ hookdeck login --inspect  # optional sign-up for your existing sandbox
  $ hookdeck login --cli-key <key>
  $ hookdeck login --agent  # headless AI agent account
  $ hookdeck login --agent --email alice@example.com  # request access to an existing account
  $ hookdeck logout && hookdeck login  # existing Platform account
  $ hookdeck login -i  # interactive mode (no browser)
  $ hookdeck login --local  # save credentials to .hookdeck/config.toml`,
		RunE: lc.runLoginCmd,
	}
	lc.cmd.Flags().BoolVarP(&lc.interactive, "interactive", "i", false, "Run interactive configuration mode if you cannot open a browser")
	lc.cmd.Flags().BoolVar(&lc.local, "local", false, "Save credentials to ./.hookdeck/config.toml in the current directory. Cannot be combined with --hookdeck-config, which takes the path to write instead.")
	bindLoginKey(lc.cmd.Flags(), &lc.cli_key, "cli-key", "CLI key from Hookdeck dashboard onboarding")
	lc.cmd.Flags().BoolVar(&lc.agent, "agent", false, "Sign up or connect as an AI agent without a browser or terminal")
	lc.cmd.Flags().BoolVar(&lc.inspect, "inspect", false, "Open optional browser sign-up for your Inspect sandbox without affecting Gateway")
	lc.cmd.Flags().StringVar(&lc.email, "email", "", "Email of an existing Hookdeck user to request access to (requires --agent)")
	lc.cmd.Flags().BoolVar(&lc.noWait, "no-wait", false, "Print the claim URL and code and exit without waiting for approval (Gateway or --agent --email)")
	lc.cmd.Flags().Var(newOutputFormatValue(&lc.output), "output", "Output format (json for anonymous claims and --agent)")

	return lc
}

func (lc *loginCmd) runLoginCmd(cmd *cobra.Command, args []string) error {
	isJSON := lc.output == "json"
	validationErr := func(err error) error {
		if isJSON {
			return reportAgentCommandError(err, true)
		}
		return err
	}

	if lc.local && Config.ConfigFileFlag != "" {
		return validationErr(fmt.Errorf("Error: --local and --hookdeck-config flags cannot be used together\n  --local creates config at: .hookdeck/config.toml\n  --hookdeck-config uses custom path: %s", Config.ConfigFileFlag))
	}

	cli_key := lc.cli_key
	if cli_key == "" && cmd != nil {
		if cli_key_flag := cmd.Root().PersistentFlags().Lookup("cli-key"); cli_key_flag != nil && cli_key_flag.Changed {
			cli_key = Config.Profile.APIKey
		}
	}

	if lc.email != "" && !lc.agent {
		return validationErr(fmt.Errorf("--email can only be used with --agent"))
	}
	if lc.inspect && (lc.agent || cli_key != "" || lc.interactive || lc.noWait || lc.output != "") {
		return validationErr(fmt.Errorf("--inspect uses browser sign-up and cannot be combined with --agent, --cli-key, --interactive, --no-wait or --output"))
	}
	signupInspect := lc.inspect
	if Config.Profile.HasProductLogins() && cli_key == "" && !lc.interactive {
		if lc.agent {
			if Config.Profile.AgentClaimToken == "" {
				return validationErr(fmt.Errorf("this profile is already claimed. Choose another profile with --profile for a separate agent login"))
			}
			return validationErr(fmt.Errorf("this profile already has projects. Choose another profile with --profile for a separate agent login"))
		}
		if err := Config.Profile.CheckProductOrigin(); err != nil {
			return validationErr(err)
		}
		p := &Config.Profile
		// A pending Gateway claim takes precedence over the current selection.
		// After approval, a selected Inspect guest still needs its own browser signup.
		selectedInspect := p.AgentClaimToken == "" && p.ProjectId == p.Products.Inspect.ProjectID
		if p.Products.Inspect.Key != "" && (selectedInspect || p.Products.Gateway.Key == "" || p.GatewayExpired()) && !lc.noWait && lc.output == "" {
			signupInspect = true
		}
		if !signupInspect && p.AgentClaimToken != "" {
			return (&claimCmd{local: lc.local, output: lc.output, noWait: lc.noWait}).runClaimCmd(cmd, args)
		}
	}
	if signupInspect && lc.local {
		return validationErr(fmt.Errorf("Inspect sign-up uses the existing profile. Run 'hookdeck login --inspect' without --local"))
	}
	if lc.noWait && (!lc.agent || lc.email == "") {
		return validationErr(fmt.Errorf("--no-wait can only be used with --agent --email"))
	}
	if lc.output != "" && !lc.agent {
		return validationErr(fmt.Errorf("--output is only supported with --agent"))
	}
	if lc.agent && (lc.interactive || cli_key != "") {
		return validationErr(fmt.Errorf("--agent cannot be used with --interactive or --cli-key"))
	}
	if cli_key != "" && lc.interactive {
		return validationErr(fmt.Errorf("--cli-key cannot be used with --interactive"))
	}

	// --local must redirect the credential write, not add a second one. Set this
	// before any login flow, each of which persists the profile on success.
	Config.SetLocalOnly(lc.local)

	if lc.agent {
		var ctx context.Context
		if cmd != nil {
			ctx = cmd.Context()
		}
		return lc.runAgentLogin(ctx)
	}

	var err error
	if signupInspect {
		err = login.LoginInspect(&Config, os.Stdin)
	} else if cli_key != "" {
		err = login.ConfigureFromClaimedCliKey(&Config, cli_key)
	} else if lc.interactive {
		err = login.InteractiveLogin(&Config)
	} else {
		err = login.Login(&Config, os.Stdin)
	}
	if err != nil {
		return err
	}

	if lc.local {
		return saveLocalConfig()
	}

	return nil
}

func (lc *loginCmd) runAgentLogin(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	isJSON := lc.output == "json"
	var localConfigPath string
	var localConfigExisted bool
	if lc.local {
		var pathErr error
		localConfigPath, pathErr = Config.TargetConfigPath()
		if pathErr != nil {
			return reportAgentCommandError(pathErr, isJSON)
		}
		localConfigExisted, _ = Config.FileExists(localConfigPath)
	}

	var res *login.AgentLoginResult
	var err error

	if lc.email != "" {
		var spinStop func()
		onReady := func(claim *hookdeck.AgentClaimBlock) {
			if isJSON {
				if !lc.noWait {
					printAgentClaimPrompt(os.Stderr, claim)
				}
				return
			}
			printAgentClaimPrompt(os.Stdout, claim)
			if !lc.noWait {
				s := ansi.StartNewSpinner("Waiting for claim approval...", os.Stdout)
				spinStop = func() { ansi.StopSpinner(s, "", os.Stdout) }
			}
		}
		res, err = login.AgentEmailLogin(ctx, &Config, lc.email, lc.noWait, onReady)
		if spinStop != nil {
			spinStop()
		}
	} else {
		res, err = login.AgentAnonymousLogin(ctx, &Config)
	}

	if err != nil {
		return reportAgentCommandError(err, isJSON)
	}

	if lc.local {
		target := os.Stdout
		if isJSON {
			target = os.Stderr
		}
		printLocalConfigSaved(target, localConfigPath, !localConfigExisted)
	}

	return printAgentLoginResult(os.Stdout, res, isJSON)
}

func printAgentClaimPrompt(w io.Writer, claim *hookdeck.AgentClaimBlock) {
	if claim == nil {
		return
	}
	color := ansi.Color(w)
	fmt.Fprintf(w, "\nOpen this link and enter the code, or share both with the person approving access.\n")
	fmt.Fprintf(w, "  URL:  %s\n", color.Bold(claim.VerificationURI))
	fmt.Fprintf(w, "  Code: %s\n\n", color.Bold(claim.UserCode))
}

func printAgentLoginResult(w io.Writer, res *login.AgentLoginResult, isJSON bool) error {
	if isJSON {
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		return enc.Encode(res)
	}

	color := ansi.Color(w)
	switch res.Status {
	case "authenticated":
		fmt.Fprintf(w, "Signed up as an AI agent (registration %s).\n", color.Bold(res.RegistrationID))
		if res.ProjectName != "" {
			fmt.Fprintf(w, "Project: %s (%s)\n", color.Bold(res.ProjectName), res.ProjectID)
		}
		fmt.Fprintf(w, "Run 'hookdeck claim' when ready for a person to claim this account.\n")
	case "pending_claim":
		fmt.Fprintf(w, "Claim pending (registration %s). Run 'hookdeck claim --poll' once approved.\n", color.Bold(res.RegistrationID))
	case "claimed":
		if res.OrganizationName != "" {
			fmt.Fprintf(w, "Claimed! Logged in as %s (%s) on project %s in organization %s.\n",
				color.Bold(res.UserName),
				color.Bold(res.UserEmail),
				color.Bold(res.ProjectName),
				color.Bold(res.OrganizationName),
			)
		} else {
			fmt.Fprintf(w, "Claimed! Logged in as %s (%s) on project %s.\n",
				color.Bold(res.UserName),
				color.Bold(res.UserEmail),
				color.Bold(res.ProjectName),
			)
		}
	}
	return nil
}

func reportAgentCommandError(err error, isJSON bool) error {
	if isJSON {
		fmt.Fprintf(os.Stderr, "Error: %s\n", err.Error())
		return newAlreadyReportedError(err)
	}
	return newActionableError(err)
}

// saveLocalConfig writes the current profile credentials to .hookdeck/config.toml
// and prints a security warning if the file is newly created.
func saveLocalConfig() error {
	return saveLocalConfigTo(os.Stdout)
}

func saveLocalConfigTo(w io.Writer) error {
	// Fall back to the raw mode when the type is unrecognized, so a value this
	// CLI does not understand is carried through rather than dropped.
	projectType := Config.Profile.ResolveProjectType()
	if projectType == "" {
		projectType = Config.Profile.ProjectMode
	}
	isNewConfig, err := Config.UseProjectLocal(Config.Profile.ProjectId, projectType)
	if err != nil {
		return err
	}

	workingDir, err := os.Getwd()
	if err != nil {
		return err
	}
	configPath := filepath.Join(workingDir, ".hookdeck/config.toml")
	printLocalConfigSaved(w, configPath, isNewConfig)
	return nil
}

func printLocalConfigSaved(w io.Writer, configPath string, isNewConfig bool) {
	color := ansi.Color(w)
	if isNewConfig {
		fmt.Fprintf(w, "Created: %s\n", configPath)
		fmt.Fprintf(w, "\n%s\n", color.Yellow("Security:"))
		fmt.Fprintf(w, "  Local config files contain credentials and should NOT be committed to source control.\n")
		fmt.Fprintf(w, "  Add .hookdeck/ to your .gitignore file.\n")
	} else {
		fmt.Fprintf(w, "Updated: %s\n", configPath)
	}
}
