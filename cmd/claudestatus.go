package cmd

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/cdalar/onctl/internal/ui"
	"github.com/cdalar/onctl/pkg/boxesapi"
	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/spf13/cobra"
)

var claudeStatusWait bool

// openRunningBox opens the box whose run is read; tests replace it.
var openRunningBox = openBox

var claudeStatusCmd = &cobra.Command{
	Use:   "status <box>",
	Short: "Show how a --task run on a box is going, without connecting to it",
	Long: `Prints the box's state, how its task is going, when that last changed,
its branch and its pull request -- from what the box reports to the
boxes service, so it works on a paused box too. Another provider's VM is
asked over ssh, so it has to be running.

--wait waits for the task to finish, then exits 0 if it's done and 1 if
it failed, so a script can wait for a run:

  onctl agent status --wait goal-web-fix-login-a1b2 && echo done`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeVMName,
	RunE: func(cmd *cobra.Command, args []string) error {
		if !onBoxes() {
			vm := &taskVMs{name: args[0]}
			defer vm.close()
			return taskStatus(cmd.Context(), vm.list, args[0], claudeStatusWait)
		}
		c, err := requireBoxes("claude status")
		if err != nil {
			return err
		}
		list := func(ctx context.Context) ([]boxesapi.VM, error) { return c.List(ctx) }
		return taskStatus(cmd.Context(), list, args[0], claudeStatusWait)
	},
}

func init() {
	claudeStatusCmd.Flags().BoolVar(&claudeStatusWait, "wait", false, "wait for the task to finish; exit 1 if it failed")
	claudeCmd.AddCommand(claudeStatusCmd)
}

// claudeStatusPoll is how often status --wait lists the boxes again. A
// box reports within a second of a change.
var claudeStatusPoll = 5 * time.Second

// taskVMs is claude status's box on a provider other than boxes, as the
// service would list it: the status is the one the run keeps on the VM.
type taskVMs struct {
	name string
	ssh  *boxSSH
}

// list is the VM, if it's there, with its run's status when it's running:
// opening a paused one would resume it.
func (v *taskVMs) list(ctx context.Context) ([]boxesapi.VM, error) {
	vms, err := listClaudeVMs(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(vms, func(vm claudeVM) bool { return vm.name == v.name })
	if i < 0 {
		return nil, nil
	}
	if vms[i].state != "running" {
		return nil, fmt.Errorf("%s is %s, and its run's status is on it: resume it first", v.name, vms[i].state)
	}
	if v.ssh == nil {
		if v.ssh, err = openRunningBox(ctx, v.name); err != nil {
			return nil, err
		}
	}
	out, err := v.ssh.Output(ctx, "cat "+boxrun.TasksDir+"/latest/status.json 2>/dev/null || true")
	if err != nil {
		return nil, err
	}
	return []boxesapi.VM{{Name: v.name, State: vms[i].state, RunStatus: out,
		Labels: map[string]string{boxrun.LabelRepo: boxrun.ReadRegistry()[v.name]}}}, nil
}

func (v *taskVMs) close() {
	if v.ssh != nil {
		v.ssh.Close()
	}
}

// taskStatus prints the status box name's unattended run reported, as
// list has it. Waiting, it lists the boxes again until the run has
// finished, and a failed run is an error.
func taskStatus(ctx context.Context, list func(context.Context) ([]boxesapi.VM, error), name string, wait bool) error {
	var sp *ui.Spinner
	stop := func() {
		if sp != nil {
			sp.Stop()
			sp = nil
		}
	}
	defer stop()
	for {
		vms, err := list(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(vms, func(vm boxesapi.VM) bool { return vm.Name == name })
		if i < 0 {
			return fmt.Errorf("no box %s", name)
		}
		vm := vms[i]
		st, err := boxrun.ParseReportedStatus(vm.RunStatus)
		switch {
		case err != nil:
			return fmt.Errorf("%s: reading the run's status: %w", name, err)
		case st == nil && !taskBox(vm):
			return fmt.Errorf("%s isn't running a task", name)
		case !wait || (st != nil && taskFinished(st)):
			stop()
			printTaskStatus(vm, st)
			if st != nil && taskFinished(st) {
				auditBox(ctx, name, false)
			}
			if wait && st.Status == "failed" {
				if st.Error != "" {
					return fmt.Errorf("%s's task failed: %s", name, st.Error)
				}
				return fmt.Errorf("%s's task failed", name)
			}
			return nil
		case vm.State != "running" && vm.State != "provisioning":
			// Nothing on a box that isn't running will finish the task.
			stop()
			printTaskStatus(vm, st)
			return fmt.Errorf("%s is %s with its task unfinished", name, vm.State)
		case st == nil:
			return fmt.Errorf("%s reports no run status\nonctl agent logs -f %s follows it on the box", name, name)
		}
		msg := fmt.Sprintf(" Waiting for %s's task (%s)", name, st.Status)
		if sp == nil {
			sp = ui.New()
			sp.Suffix = msg
			sp.Start()
		} else {
			sp.SetSuffix(msg)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(claudeStatusPoll):
		}
	}
}

// taskBox reports whether vm holds an unattended run: its run label is a
// kind of its own (code, change, ...), not one of an attended run's.
func taskBox(vm boxesapi.VM) bool {
	switch vm.Labels[boxrun.LabelRun] {
	case "", boxrun.RunSession, boxrun.RunBox, boxrun.RunRepo:
		return false
	}
	return true
}

func taskFinished(st *boxrun.ReportedStatus) bool {
	return st.Status == "done" || st.Status == "failed"
}

// printTaskStatus is claude status's report on one run box, from its
// labels and the status it reported (nil for none): "-" where there's
// nothing to show, status "?" when the box reported none.
func printTaskStatus(vm boxesapi.VM, st *boxrun.ReportedStatus) {
	run := vm.Labels[boxrun.LabelRun]
	if run == "" {
		run = "-"
	} else if a := vm.Labels[boxrun.LabelAgent]; a != "" {
		run = a + " " + run
	}
	status, branch, pr := "?", "-", "-"
	if b := vm.Labels[boxrun.LabelBranch]; b != "" {
		branch = b
	}
	if st != nil {
		if st.Status != "" {
			status = st.Status
		}
		if t, err := time.Parse(time.RFC3339, st.Updated); err == nil {
			status += " (" + sinceText(t) + ")"
		}
		if st.Branch != "" {
			branch = st.Branch
		}
		if boxrun.IsPRURL(st.PRURL, vm.Labels[boxrun.LabelRepo]) {
			pr = st.PRURL
		}
		if n := len(st.PRURLs); n > 1 {
			pr += fmt.Sprintf(" (+%d more)", n-1)
		}
	}
	fmt.Printf("Box:     %s (%s)\nRun:     %s\nStatus:  %s\nModel:   %s\nBranch:  %s\nPR:      %s\n", vm.Name, vm.State, run, status, modelText(vm.Labels), branch, pr)
	if st != nil && st.Error != "" {
		fmt.Printf("Error:   %s\n", st.Error)
	}
}

// sinceText is how long ago t was, in the largest unit that fits.
func sinceText(t time.Time) string {
	d := time.Since(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}
