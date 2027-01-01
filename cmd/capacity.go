package cmd

import (
	"fmt"
	"io"
	"slices"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/cdalar/onctl/pkg/run/vm"
	"github.com/spf13/cobra"
)

// onctl capacity and the tui's :capacity: how many boxes, and so agents,
// this machine runs at once, and what it has.

var capacityCmd = &cobra.Command{
	Use:   "capacity",
	Short: "Say how many boxes and agents this machine can run at once, and what it has",
	Long: `Shows this machine's CPU, memory, swap and disk, the boxes running on it,
and how many more agent boxes it has room for. The tui's :capacity is the
same board.

The count is by the rule a new agent's box waits on (-p fc, ch and ac): the
running boxes and the new one together are given no more memory than the
machine has, and there is free disk. vCPUs are shared, so they don't limit
it. Only the selected provider's boxes are counted.`,
	Example: `  onctl capacity -p fc`,
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return writeCapacity(cmd.OutOrStdout(), capacityReport(boxClient()))
	},
}

func init() {
	rootCmd.AddCommand(capacityCmd)
}

// readMachine reads this machine; a variable for tests.
var readMachine = vm.ReadMachine

// capacitySection is a titled group of the board's lines: what, and its
// value.
type capacitySection struct {
	title string
	rows  [][2]string
}

// capacitySizes are the box sizes, in GiB, the board counts beside the
// configured one.
var capacitySizes = []int64{2, 4, 8, 16}

// agentBoxSize is the size of a new agent's box on this machine.
func agentBoxSize() (cpus, mib int64) {
	size := microVMDefaultSize
	if sizedInVCPUs(cloudProvider) {
		if s := boxSize("", false); vcpuSizePattern.MatchString(s) {
			size = s
		}
	}
	_, _ = fmt.Sscanf(size, "%dvcpu-%dmb", &cpus, &mib)
	return cpus, mib
}

// runningBoxes are the boxes that take room on this machine.
func runningBoxes(c *box.Client) ([]cloud.Vm, error) {
	list, _, err := c.List()
	var running []cloud.Vm
	for _, v := range list.List {
		if !c.IsDead(v) {
			running = append(running, v)
		}
	}
	return running, err
}

// capacityReport is the board, for the provider c is of. A listing that
// fails is said on it: the machine's own numbers still stand.
func capacityReport(c *box.Client) []capacitySection {
	m := readMachine()
	local := sizedInVCPUs(cloudProvider)

	cpus, boxMiB := agentBoxSize()

	var running []cloud.Vm
	var listErr error
	if local {
		running, listErr = runningBoxes(c)
	}

	more, total, why := vm.Fit(m, running, boxMiB)
	fits := capacitySection{title: "PARALLEL AGENTS (one box each)"}
	add := func(k, v string) { fits.rows = append(fits.rows, [2]string{k, v}) }
	add("Agent box size", fmt.Sprintf("%d vCPUs, %s", cpus, gib(boxMiB)))
	switch {
	case total == 0 && m.MemMiB == 0:
		add("At once", "unknown: "+why)
	case listErr != nil:
		add("At once", fmt.Sprintf("%d with nothing else running", total))
		add("Right now", "unknown, listing boxes failed: "+listErr.Error())
	default:
		add("At once", fmt.Sprintf("%d with nothing else running", total))
		add("Right now", fmt.Sprintf("%d more", more))
		if why != "" {
			add("A new box waits", why)
		}
	}
	if !local {
		add("Note", cloudProvider+" makes boxes elsewhere: these are for fc, ch or ac here")
	}

	bySize := capacitySection{title: "BY BOX SIZE (memory)"}
	sizes := append([]int64{}, capacitySizes...)
	if boxMiB%1024 == 0 && !slices.Contains(sizes, boxMiB>>10) {
		sizes = append(sizes, boxMiB>>10)
		slices.Sort(sizes)
	}
	for _, g := range sizes {
		more, total, _ := vm.Fit(m, running, g<<10)
		v := fmt.Sprintf("%d in all, %d more now", total, more)
		if m.MemMiB == 0 {
			v = "-"
		} else if listErr != nil {
			v = fmt.Sprintf("%d in all", total)
		}
		bySize.rows = append(bySize.rows, [2]string{gib(g << 10), v})
	}

	kvm := "no /dev/kvm"
	if m.KVM {
		kvm = "yes"
	}
	hostRows := [][2]string{
		{"Name", orDash(m.Hostname)},
		{"System", orDash(m.OS)},
		{"Kernel", orDash(m.Kernel) + " (" + m.Arch + ")"},
		{"CPU", orDash(m.CPUModel)},
		{"CPUs", fmt.Sprint(m.CPUs)},
		{"Load (1, 5, 15m)", orDash(m.Load)},
		{"Memory", ofTotal(m.MemAvailableMiB, m.MemMiB, "available")},
		{"Swap", ofTotal(m.SwapFreeMiB, m.SwapMiB, "free")},
		{"Disk (home)", ofTotal(m.DiskFreeMiB, m.DiskMiB, "free") + ", a new box waits for " + gib(vm.MinFreeDiskMiB)},
	}
	if hostOS == "linux" {
		hostRows = append(hostRows, [2]string{"KVM", kvm})
	}

	out := []capacitySection{fits, bySize, {title: "HOST", rows: hostRows}}
	if !local || listErr != nil {
		return out
	}
	given := vm.GivenMiB(running)
	var vcpus int64
	boxes := capacitySection{title: fmt.Sprintf("RUNNING BOXES (%s)", cloudProvider)}
	for _, v := range running {
		var n, mem int64
		_, _ = fmt.Sscanf(v.Type, "%dvcpu-%dmb", &n, &mem)
		vcpus += n
		boxes.rows = append(boxes.rows, [2]string{v.Name, orDash(v.Type) + ", " + orDash(v.Status)})
	}
	boxes.rows = append([][2]string{
		{"Count", fmt.Sprint(len(running))},
		{"Memory given", gib(given) + " of " + gib(m.MemMiB)},
		{"vCPUs given", fmt.Sprintf("%d on %d CPUs (shared)", vcpus, m.CPUs)},
	}, boxes.rows...)
	return append(out, boxes)
}

// gib is MiB in GiB, to one decimal: a "32 GB" machine has 31.2, which is
// why it takes three 8 GiB boxes and not four.
func gib(mib int64) string {
	if mib%1024 == 0 {
		return fmt.Sprintf("%d GiB", mib>>10)
	}
	return fmt.Sprintf("%.1f GiB", float64(mib)/1024)
}

// ofTotal is "<part> <word> of <total>", for what is known of it.
func ofTotal(part, total int64, word string) string {
	switch {
	case total == 0:
		return "-"
	case part == 0:
		return gib(total)
	}
	return gib(part) + " " + word + " of " + gib(total)
}

func writeCapacity(w io.Writer, sections []capacitySection) error {
	for i, s := range sections {
		if i > 0 {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(w, s.title); err != nil {
			return err
		}
		for _, r := range s.rows {
			if _, err := fmt.Fprintf(w, "  %-18s %s\n", r[0], r[1]); err != nil {
				return err
			}
		}
	}
	return nil
}

// capacityView is the tui's :capacity.
var capacityView = &tableView{
	name:     "capacity",
	title:    "Capacity",
	resource: "capacity",
	columns:  []string{"WHAT", "VALUE"},
	stateCol: -1,
	empty:    "Nothing read yet.",
	rows: func(m *tuiModel) []tableRow {
		var rows []tableRow
		for _, s := range m.capacity {
			shown := make([]tableRow, 0, len(s.rows))
			for _, r := range s.rows {
				shown = append(shown, tableRow{key: s.title + "/" + r[0], cells: []string{r[0], r[1]}})
			}
			if shown = filterRows(shown, m.filter.Value()); len(shown) > 0 {
				rows = append(rows, tableRow{key: "g:" + s.title, heading: true, cells: []string{s.title}})
				rows = append(rows, shown...)
			}
		}
		return rows
	},
	ownFilter: true,
}
