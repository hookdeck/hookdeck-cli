package cmd

import (
	"context"
	"fmt"
	"os"

	"github.com/hookdeck/hookdeck-cli/pkg/ansi"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/login"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
	"github.com/spf13/cobra"
)

type claimCmd struct {
	cmd    *cobra.Command
	noWait bool
	poll   bool
	local  bool
	output string
}

func newClaimCmd() *claimCmd {
	cc := &claimCmd{}

	cc.cmd = &cobra.Command{
		Use:   "claim",
		Args:  validators.NoArgs,
		Short: "Claim Event Gateway or finish a pending agent connection",
		Long: `Claim an anonymous Event Gateway project or finish an AI agent registration (auth.md).
Choose Read and write to keep forwarding in Gateway. Inspect needs no claim and keeps its own key.

By default, generates a fresh claim link and 6-digit code for the active profile's agent
registration and waits until a person approves it in the Hookdeck dashboard, then replaces the
saved key with the claimed login.

Use --no-wait to print the link and code and exit immediately, then run 'hookdeck claim --poll'
within ten minutes of approval. If you miss that window, the project still belongs to you.
` + login.ProjectSignInHelp,
		Example: `  $ hookdeck claim
  $ hookdeck claim --no-wait --output json
  $ hookdeck claim --poll
  $ hookdeck claim --poll --no-wait --output json`,
		RunE: cc.runClaimCmd,
	}
	cc.cmd.Flags().BoolVar(&cc.noWait, "no-wait", false, "Print the claim URL and code (or check once with --poll) and exit without waiting")
	cc.cmd.Flags().BoolVar(&cc.poll, "poll", false, "Poll an already-started claim attempt instead of starting a new one")
	cc.cmd.Flags().BoolVar(&cc.local, "local", false, "Save credentials to ./.hookdeck/config.toml in the current directory. Cannot be combined with --hookdeck-config.")
	cc.cmd.Flags().Var(newOutputFormatValue(&cc.output), "output", "Output format (json)")

	return cc
}

func (cc *claimCmd) runClaimCmd(cmd *cobra.Command, args []string) error {
	isJSON := cc.output == "json"
	if cc.local && Config.ConfigFileFlag != "" {
		err := fmt.Errorf("--local and --hookdeck-config flags cannot be used together\n  --local creates config at: .hookdeck/config.toml\n  --hookdeck-config uses custom path: %s", Config.ConfigFileFlag)
		if isJSON {
			return reportAgentCommandError(err, true)
		}
		return err
	}

	Config.SetLocalOnly(cc.local)

	var localConfigPath string
	var localConfigExisted bool
	if cc.local {
		var pathErr error
		localConfigPath, pathErr = Config.TargetConfigPath()
		if pathErr != nil {
			return reportAgentCommandError(pathErr, isJSON)
		}
		localConfigExisted, _ = Config.FileExists(localConfigPath)
	}

	var ctx context.Context
	if cmd != nil {
		ctx = cmd.Context()
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var res *login.AgentLoginResult
	var err error

	if cc.poll {
		var spinStop func()
		if !isJSON && !cc.noWait {
			s := ansi.StartNewSpinner("Waiting for claim approval...", os.Stdout)
			spinStop = func() { ansi.StopSpinner(s, "", os.Stdout) }
		}
		res, err = login.AgentPollClaim(ctx, &Config, cc.noWait)
		if spinStop != nil {
			spinStop()
		}
	} else {
		var spinStop func()
		onReady := func(claim *hookdeck.AgentClaimBlock) {
			if isJSON {
				if !cc.noWait {
					printAgentClaimPrompt(os.Stderr, claim)
				}
				return
			}
			printAgentClaimPrompt(os.Stdout, claim)
			if !cc.noWait {
				s := ansi.StartNewSpinner("Waiting for claim approval...", os.Stdout)
				spinStop = func() { ansi.StopSpinner(s, "", os.Stdout) }
			}
		}
		res, err = login.AgentStartClaim(ctx, &Config, cc.noWait, onReady)
		if spinStop != nil {
			spinStop()
		}
	}

	if err != nil {
		return reportAgentCommandError(err, isJSON)
	}

	if cc.local && res.Status == "claimed" {
		target := os.Stdout
		if isJSON {
			target = os.Stderr
		}
		printLocalConfigSaved(target, localConfigPath, !localConfigExisted)
	}

	return printAgentLoginResult(os.Stdout, res, isJSON)
}
