package cmd

import (
	"context"
	"io"
	"os"

	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var claudeLogsFollow, claudeLogsRaw bool

// claudeLogsOpenBox opens the box whose log is read; tests replace it.
var claudeLogsOpenBox = openBox

var claudeLogsCmd = &cobra.Command{
	Use:   "logs <box>",
	Short: "Show the log of a --task run on a box",
	Long: `Prints the status of the box's latest --task run (running, done or failed,
and the pull request's URL), then its log: what Claude said and did, one
step per line (--raw for Claude's JSON lines).
-f keeps following it until the run ends.`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeVMName,
	RunE: func(cmd *cobra.Command, args []string) error {
		box, err := claudeLogsOpenBox(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		defer box.Close()
		color := os.Getenv("NO_COLOR") == "" && term.IsTerminal(int(os.Stdout.Fd()))
		return taskLogs(cmd.Context(), box, claudeLogsFollow, claudeLogsRaw, color, os.Stdout)
	},
}

func init() {
	claudeLogsCmd.Flags().BoolVarP(&claudeLogsFollow, "follow", "f", false, "keep following the log until the run ends")
	claudeLogsCmd.Flags().BoolVar(&claudeLogsRaw, "raw", false, "print the log as the agent's JSON lines")
	claudeCmd.AddCommand(claudeLogsCmd)
}

// taskLogs streams the box's latest unattended run's status and log to
// w: as readable text, or raw as the box has it.
func taskLogs(ctx context.Context, box *boxSSH, follow, raw, color bool, w io.Writer) error {
	if raw {
		return box.StreamTo(ctx, logsScript(follow), w)
	}
	fm := &logFormatter{w: w, color: color}
	err := box.StreamTo(ctx, logsScript(follow), fm)
	if ferr := fm.Flush(); err == nil {
		err = ferr
	}
	return err
}

// logsScript prints the latest unattended run's status and log.
// Following, it stops once the run has ended, with the status it ended
// with.
func logsScript(follow bool) string {
	d := boxrun.TasksDir + "/latest"
	s := `[ -d ` + d + ` ] || { echo "no --task run on this box" >&2; exit 1; }
cat ` + d + `/status.json 2>/dev/null
`
	if !follow {
		return s + `exec tail -n 200 ` + d + `/claude.log`
	}
	return s + `tail -n 200 -f ` + d + `/claude.log & t=$!
while [ ! -f ` + d + `/status.json ] || grep -q '"status":"running"' ` + d + `/status.json; do sleep 5; done
sleep 1; kill $t 2>/dev/null; wait $t 2>/dev/null
echo; cat ` + d + `/status.json`
}
