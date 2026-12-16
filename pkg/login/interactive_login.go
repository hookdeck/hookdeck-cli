package login

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/term"

	"github.com/hookdeck/hookdeck-cli/pkg/ansi"
	configpkg "github.com/hookdeck/hookdeck-cli/pkg/config"
	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/validators"
)

// ErrInteractiveLoginNoTerminal is returned when hookdeck login -i is run with
// no terminal. The key prompt reads without echoing, which needs terminal
// control; without a terminal term.GetState fails and the raw termios error
// ("operation not supported by device") reached the caller, printed after a
// prompt they could never answer and saying nothing about what to do instead.
var ErrInteractiveLoginNoTerminal = errors.New(
	"interactive sign-in needs an interactive terminal to read the key without echoing it; " +
		"use hookdeck login --cli-key with a CLI key, " +
		"hookdeck ci --api-key with a project API key, " +
		"or set HOOKDECK_API_KEY to a project API key",
)

// InteractiveLogin lets the user set configuration on the command line
func InteractiveLogin(config *configpkg.Config) error {
	if err := config.CheckLoginReplacement(); err != nil {
		return err
	}
	// Refuse before printing the prompt: securePrompt reads os.Stdin with echo
	// disabled, so there is nothing this flow can do without a terminal.
	if !stdinIsTerminal() {
		return ErrInteractiveLoginNoTerminal
	}

	apiKey, err := getConfigureAPIKey(os.Stdin)
	if err != nil {
		return err
	}

	config.DeviceName = getConfigureDeviceName(os.Stdin)

	s := ansi.StartNewSpinner("Waiting for confirmation...", os.Stdout)

	parsedBaseURL, err := url.Parse(config.APIBaseURL)
	if err != nil {
		return err
	}

	client := &hookdeck.Client{
		BaseURL:           parsedBaseURL,
		TelemetryDisabled: config.TelemetryDisabled,
	}

	response, err := client.PollForAPIKeyWithKey(apiKey, 0, 0)
	if err != nil {
		return err
	}

	// Update client with the new API key to make the UpdateClient call
	client.APIKey = response.APIKey

	err = client.UpdateClient(response.ClientID, hookdeck.UpdateClientInput{
		DeviceName: config.DeviceName,
	})
	if err != nil {
		return err
	}

	if err := config.CheckLoginReplacement(); err != nil {
		ansi.StopSpinner(s, "", os.Stdout)
		return err
	}
	config.Profile.ApplyPollAPIKeyResponse(response, "")

	if err = config.Profile.SaveProfile(); err != nil {
		ansi.StopSpinner(s, "", os.Stdout)
		return err
	}
	if err = config.Profile.UseProfile(); err != nil {
		ansi.StopSpinner(s, "", os.Stdout)
		return err
	}

	message := SuccessMessage(response.UserName, response.UserEmail, response.OrganizationName, response.ProjectName, configpkg.IsConsoleProject(response.ProjectType, response.ProjectMode))

	ansi.StopSpinner(s, message, os.Stdout)

	return nil
}

func getConfigureAPIKey(input io.Reader) (string, error) {
	fmt.Print("Enter your CLI API key: ")

	apiKey, err := securePrompt(input)
	if err != nil {
		return "", err
	}

	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return "", errors.New("CLI API key is required, please provide your CLI API key")
	}

	err = validators.APIKey(apiKey)
	if err != nil {
		return "", err
	}

	fmt.Printf("Your API key is: %s\n", redactAPIKey(apiKey))

	return apiKey, nil
}

func getConfigureDeviceName(input io.Reader) string {
	hostName, _ := os.Hostname()
	reader := bufio.NewReader(input)

	color := ansi.Color(os.Stdout)
	fmt.Printf("How would you like to identify this device in the Hookdeck Dashboard? [default: %s] ", color.Bold(color.Cyan(hostName)))

	deviceName, _ := reader.ReadString('\n')
	if strings.TrimSpace(deviceName) == "" {
		deviceName = hostName
	}

	return deviceName
}

// redactAPIKey returns a redacted version of API keys. The first 8 and last 4
// characters are not redacted, everything else is replaced by "*" characters.
//
// It panics if the provided string has less than 12 characters.
func redactAPIKey(apiKey string) string {
	var b strings.Builder

	b.WriteString(apiKey[0:8])                         // #nosec G104 (gosec bug: https://github.com/securego/gosec/issues/267)
	b.WriteString(strings.Repeat("*", len(apiKey)-12)) // #nosec G104 (gosec bug: https://github.com/securego/gosec/issues/267)
	b.WriteString(apiKey[len(apiKey)-4:])              // #nosec G104 (gosec bug: https://github.com/securego/gosec/issues/267)

	return b.String()
}

func securePrompt(input io.Reader) (string, error) {
	if input == os.Stdin {
		// terminal.ReadPassword does not reset terminal state on ctrl-c interrupts,
		// this results in the terminal input staying hidden after program exit.
		// We need to manually catch the interrupt and restore terminal state before exiting.
		signalChan, err := protectTerminalState()
		if err != nil {
			return "", err
		}

		buf, err := term.ReadPassword(int(syscall.Stdin)) //nolint:unconvert
		if err != nil {
			return "", err
		}

		signal.Stop(signalChan)

		fmt.Print("\n")

		return string(buf), nil
	}

	reader := bufio.NewReader(input)

	return reader.ReadString('\n')
}

func protectTerminalState() (chan os.Signal, error) {
	originalTerminalState, err := term.GetState(int(syscall.Stdin)) //nolint:unconvert
	if err != nil {
		return nil, err
	}

	// Buffered by one: signal.Notify never blocks, so it drops signals sent
	// while nobody is receiving. The goroutine below is started immediately
	// after, but a Ctrl-C in that window would be discarded and the terminal
	// left in the raw state the prompt put it in.
	signalChan := make(chan os.Signal, 1)
	signal.Notify(signalChan, os.Interrupt)

	go func() {
		<-signalChan
		term.Restore(int(syscall.Stdin), originalTerminalState) //nolint:unconvert
		os.Exit(1)
	}()

	return signalChan, nil
}
