package cmd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/spf13/cobra"
)

var (
	execImage   string
	execSize    string
	execTimeout time.Duration
)

// execExit ends the process with the command's exit code. A var for tests.
var execExit = os.Exit

// execReadyTimeout bounds how long onctl exec waits for the box it just
// created to become reachable, separate from execTimeout, which bounds
// the command itself once the box is ready.
const execReadyTimeout = 60 * time.Second

var execCmd = &cobra.Command{
	Use:   "exec <command>",
	Short: "Run a command in a fresh, disposable box and print the result as JSON",
	Long: `Creates a new box, waits for it to become reachable, runs command in
it over SSH (no pty -- exit code, stdout, and stderr come back
separately), then destroys the box regardless of how the command went.
Needs the boxes service: use -p boxes.

Prints exactly one JSON object to stdout:

  {"exit_code":0,"stdout":"...","stderr":"...","error":""}

"error" is only set for a transport-level failure (couldn't reach the
box at all, or the command timed out) -- a normal nonzero exit from the
command itself is NOT an error, it's exit_code alone.

Meant for driving from a script or an AI agent: progress goes to
stderr, stdout is always exactly one JSON object, and the process exits
with the command's own exit code (or 1 on a transport-level failure) --
so both "parse stdout as JSON" and "check $?" work.

-T/--timeout bounds the command (default 30s, whole seconds, at most 5m --
the server's limit; a longer value is refused before any box is created,
never silently shortened). For a command that needs longer, start it on a
long-lived box with "onctl ssh <box> -- command".

command is a single shell string, e.g.:

  onctl exec -p boxes "ls -la | grep foo"`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := boxesapi.ValidateExecTimeout(execTimeout); err != nil {
			return err
		}
		c, err := requireBoxes("exec")
		if err != nil {
			return err
		}
		// Ctrl-C stops the command and still destroys the box: main
		// exits on it unless told the command answers it.
		interruptHandled.Store(true)
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		code := runExec(ctx, c, args[0])
		stop()
		interruptHandled.Store(false)
		execExit(code)
		return nil
	},
}

func init() {
	execCmd.Flags().StringVarP(&execImage, "image", "i", "debian-slim", "boot image to use (list them with onctl images)")
	execCmd.Flags().StringVarP(&execSize, "size", "s", "", "box size: small, medium or large (list them with onctl sizes; default small)")
	_ = execCmd.RegisterFlagCompletionFunc("size", completeSizes)
	execCmd.Flags().DurationVarP(&execTimeout, "timeout", "T", 30*time.Second, "how long to let the command run before it's killed (whole seconds, max 5m)")
	rootCmd.AddCommand(execCmd)
}

// runExec runs command in a box of its own and prints the result as one
// JSON object. It returns the exit code for the process: the command's,
// or 1 when the box could not be reached or the command timed out. The
// box is destroyed before it returns.
func runExec(ctx context.Context, c *boxesapi.Client, command string) int {
	result, err := execInFreshBox(ctx, c, command)
	if err != nil {
		result = &boxesapi.ExecResult{ExitCode: 1, Error: err.Error()}
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if result.Error != "" {
		return 1
	}
	return result.ExitCode
}

func execInFreshBox(ctx context.Context, c *boxesapi.Client, command string) (*boxesapi.ExecResult, error) {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	name := "agent-exec-" + hex.EncodeToString(b)

	fmt.Fprintf(os.Stderr, "Creating %s...\n", name)
	if _, err := c.Create(ctx, name, "", execImage, execSize, nil); err != nil {
		return nil, fmt.Errorf("creating %s: %w", name, err)
	}
	defer func() {
		fmt.Fprintf(os.Stderr, "Destroying %s...\n", name)
		if err := c.Destroy(context.Background(), name); err != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to destroy %s: %v\n", name, err)
		}
	}()

	if _, err := c.WaitReady(ctx, name, execReadyTimeout); err != nil {
		return nil, fmt.Errorf("waiting for %s to become ready: %w", name, err)
	}
	result, err := c.Exec(ctx, name, command, execTimeout)
	if err != nil {
		return nil, fmt.Errorf("running command on %s: %w", name, err)
	}
	return result, nil
}
