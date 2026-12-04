package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// `onctl cp` copies files between this machine and a box with the system's
// scp (the sftp protocol), over the same ssh the box is reached with
// everywhere else (openBox). Nothing goes through the one-shot exec path, so
// there is no timeout and no size limit.

var cpRecursive bool

// cpOpenBox opens the box a copy runs against; tests replace it.
var cpOpenBox = openBox

var cpCmd = &cobra.Command{
	Use:               "cp [-r] <box>:<path> <local> | <local> <box>:<path>",
	ValidArgsFunction: completeCpArg,
	Short:             "Copy files between a box and this machine",
	Long: `Copies a file, or with -r a directory, from a box to this machine or the
other way round, over real ssh with scp. There is no size limit short of the
disk, and a terminal shows progress. A paused box is resumed first.

  onctl cp my-box:/root/evidence/shot.png .
  onctl cp -r my-box:/root/out ./out
  onctl cp -r ./site my-box:/srv/

Exactly one side is a box: <box>:<path>. A path with a "/" before its first
":" (./a:b) is local, as is a Windows path like C:\out. Like scp -r, a
directory is copied into the target if that exists; "dir/." copies a
directory's contents.`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		plan, err := parseCp(args[0], args[1], cpRecursive)
		if err != nil {
			return err
		}
		box, err := cpOpenBox(cmd.Context(), plan.box)
		if err != nil {
			if errors.Is(err, boxrun.ErrNoBox) {
				arg := plan.box + ":" + plan.remote
				err = fmt.Errorf("%w (for a local file named %s, write ./%s)", err, arg, arg)
			}
			return err
		}
		defer box.Close()
		return plan.run(cmd.Context(), box)
	},
}

func init() {
	cpCmd.Flags().BoolVarP(&cpRecursive, "recursive", "r", false, "copy a directory and everything in it")
	rootCmd.AddCommand(cpCmd)
}

// cpPlan is one copy: which box, and which way.
type cpPlan struct {
	box       string
	remote    string // path on the box
	local     string
	upload    bool
	recursive bool
}

// isWinDrive reports whether s starts with a Windows drive, "C:" alone or
// followed by a slash or backslash.
func isWinDrive(s string) bool {
	if len(s) < 2 || s[1] != ':' || (s[0]|0x20 < 'a' || s[0]|0x20 > 'z') {
		return false
	}
	return len(s) == 2 || s[2] == '\\' || s[2] == '/'
}

// splitBoxPath splits "box:path". A local path is anything without a
// colon, with a "/" or "\\" before the first one, with an empty side, or
// (on Windows) a drive path.
func splitBoxPath(s string, windows bool) (box, path string, remote bool) {
	i := strings.Index(s, ":")
	if i <= 0 || i == len(s)-1 || strings.ContainsAny(s[:i], `/\`) || (windows && isWinDrive(s)) {
		return "", s, false
	}
	return s[:i], s[i+1:], true
}

func parseCp(src, dst string, recursive bool) (*cpPlan, error) {
	win := runtime.GOOS == "windows"
	sb, sp, sRemote := splitBoxPath(src, win)
	db, dp, dRemote := splitBoxPath(dst, win)
	switch {
	case sRemote && dRemote:
		return nil, errors.New("both sides are on boxes -- copy to this machine first; one side must be local")
	case !sRemote && !dRemote:
		return nil, errors.New("neither side is a box -- name one as <box>:<path>")
	case sRemote:
		return &cpPlan{box: sb, remote: sp, local: dp, recursive: recursive}, nil
	default:
		return &cpPlan{box: db, remote: dp, local: sp, upload: true, recursive: recursive}, nil
	}
}

func completeCpArg(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if strings.Contains(toComplete, ":") {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names, _ := completeVMName(cmd, nil, toComplete)
	for i := range names {
		names[i] += ":"
	}
	return names, cobra.ShellCompDirectiveNoSpace | cobra.ShellCompDirectiveDefault
}

func (p *cpPlan) run(ctx context.Context, box *boxSSH) error {
	if p.upload {
		st, err := os.Stat(strings.TrimSuffix(p.local, "/."))
		if err != nil {
			return err
		}
		if st.IsDir() && !p.recursive {
			return fmt.Errorf("%s is a directory -- use -r", p.local)
		}
	} else if !p.recursive && box.Run(ctx, "test -d "+shQuote(p.remote), nil) == nil {
		return fmt.Errorf("%s:%s is a directory -- use -r", p.box, p.remote)
	}
	return scpCopy(ctx, box, p)
}

// shQuote single-quotes s for the box's shell.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// sshOpts is b's ssh options without the destination, for scp.
func sshOpts(b *boxSSH) []string { a := b.Args(); return a[:len(a)-1] }

// localArg makes a local path safe to hand to scp: one that starts with
// "-" would be an option, and one with a colon before any "/" would be a
// host:path. "./" in front makes either a plain path. (A Windows drive
// letter is how scp there expects a local path, so it stays as is.)
func localArg(s string, windows bool) string {
	if windows && isWinDrive(s) {
		return s
	}
	if strings.HasPrefix(s, "-") {
		return "./" + s
	}
	if i := strings.Index(s, ":"); i >= 0 && !strings.Contains(s[:i], "/") {
		return "./" + s
	}
	return s
}

// scpArgs is the whole argument vector of the scp that does a copy.
func scpArgs(b *boxSSH, p *cpPlan, quiet, windows bool) []string {
	args := append([]string{"-o", "BatchMode=yes"}, sshOpts(b)...)
	if p.recursive {
		args = append(args, "-r")
	}
	if quiet {
		args = append(args, "-q")
	}
	all := b.Args()
	remote := all[len(all)-1] + ":" + p.remote
	local := localArg(p.local, windows)
	if p.upload {
		return append(args, "--", local, remote)
	}
	return append(args, "--", remote, local)
}

func scpCopy(ctx context.Context, b *boxSSH, p *cpPlan) error {
	if _, err := exec.LookPath("scp"); err != nil {
		return errors.New("onctl cp needs scp on this machine")
	}
	quiet := !term.IsTerminal(int(os.Stdout.Fd()))
	cmd := exec.CommandContext(ctx, "scp", scpArgs(b, p, quiet, runtime.GOOS == "windows")...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("copying with scp: %w", err)
	}
	return nil
}
