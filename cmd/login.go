package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/cdalar/onctl/internal/providerboxes"
	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// boxesDashboardURL is where personal tokens are made.
const boxesDashboardURL = "https://boxctl.io"

var (
	loginAPIURL    string
	loginNoBrowser bool
	loginPaste     bool
)

// stdinIsTerminal reports whether a person is typing at standard input,
// swappable in tests.
var stdinIsTerminal = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

var loginCmd = &cobra.Command{
	Use:   "login",
	Short: "Log in to hosted boxes (-p boxes) through your browser, or with a personal token",
	Long: `Saves a personal token for the hosted boxes service to ~/.onctl/boxes.json
(readable only by you).

On a terminal, login opens your browser: sign in, click Approve, and this
computer is logged in. Over ssh, or with --no-browser, it prints a link to
open on any computer instead and waits for the approval.

A token made in the dashboard at ` + boxesDashboardURL + ` works too: it is
read from stdin when piped, or from a hidden prompt with --paste. It's
checked against the service before it's saved. $` + providerboxes.TokenEnv + `
overrides the saved token without logging in, for CI.`,
	Example: `  # Browser: sign in and click Approve
  onctl login

  # The browser is on another computer: open the printed link there
  onctl login --no-browser

  # A token from the dashboard instead
  onctl login --paste
  pbpaste | onctl login`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		apiURL := loginAPIURL
		if apiURL == "" {
			apiURL = providerboxes.DefaultAPIURL
		}
		token, email, err := obtainBoxesToken(cmd.Context(), apiURL)
		if err != nil {
			return err
		}
		if _, err := boxesapi.New(apiURL, token).List(cmd.Context()); err != nil {
			return fmt.Errorf("that token didn't work against %s: %w", apiURL, err)
		}
		if err := providerboxes.SaveCredentials(&providerboxes.Credentials{APIURL: apiURL, Token: token}); err != nil {
			return fmt.Errorf("saving the token: %w", err)
		}
		if email != "" {
			fmt.Printf("Logged in as %s. Try: onctl ls -p boxes\n", email)
		} else {
			fmt.Println("Logged in. Try: onctl ls -p boxes")
		}
		return nil
	},
}

// obtainBoxesToken is where the token comes from: piped stdin or the
// --paste prompt give a token the user already has; otherwise the browser
// login mints one, and may say whose it is. A service without browser
// login falls back to the prompt.
func obtainBoxesToken(ctx context.Context, apiURL string) (token, email string, err error) {
	if !loginPaste && stdinIsTerminal() {
		ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
		st, err := newBrowserLogin(boxesapi.New(apiURL, ""), loginNoBrowser).run(ctx)
		if err == nil {
			return st.Token, st.Email, nil
		}
		if !errors.Is(err, boxesapi.ErrNoBrowserLogin) {
			return "", "", err
		}
		fmt.Fprintf(os.Stderr, "%s has no browser login; paste a token instead.\n", apiURL)
	}
	token, err = readBoxesToken(os.Stdin)
	return token, "", err
}

var logoutCmd = &cobra.Command{
	Use:   "logout",
	Short: "Forget the saved boxes token",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := providerboxes.ClearCredentials(); err != nil {
			return err
		}
		fmt.Println("Logged out.")
		return nil
	},
}

// readBoxesToken reads the token from a hidden prompt on a terminal, or
// the first line of piped stdin.
func readBoxesToken(in *os.File) (string, error) {
	var raw string
	if term.IsTerminal(int(in.Fd())) {
		fmt.Fprintf(os.Stderr, "Paste your boxes token (input hidden; create one at %s): ", boxesDashboardURL)
		b, err := term.ReadPassword(int(in.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", fmt.Errorf("reading token: %w", err)
		}
		raw = string(b)
	} else {
		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("reading token from stdin: %w", err)
		}
		raw = line
	}
	token := strings.TrimSpace(raw)
	if token == "" {
		return "", errors.New("no token given: paste it at the prompt, or pipe it in (pbpaste | onctl login)")
	}
	return token, nil
}

func init() {
	loginCmd.Flags().StringVar(&loginAPIURL, "api-url", "", "boxes service URL (default "+providerboxes.DefaultAPIURL+")")
	loginCmd.Flags().BoolVar(&loginNoBrowser, "no-browser", false, "don't open a browser or listen for it: print the link to open on any computer")
	loginCmd.Flags().BoolVar(&loginPaste, "paste", false, "paste a token from "+boxesDashboardURL+" at a hidden prompt instead of logging in through the browser")
	rootCmd.AddCommand(loginCmd)
	rootCmd.AddCommand(logoutCmd)
	// What the boxes service's errors tell you to run, in onctl's words.
	boxesapi.Commands.Login, boxesapi.Commands.Destroy = "onctl login", "onctl destroy"
	boxesapi.Commands.PortForward, boxesapi.Commands.SSHDetached = "onctl port-forward", ""
}
