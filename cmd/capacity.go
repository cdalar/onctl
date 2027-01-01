package cmd

import (
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strings"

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

In the pictures a circle is a box: ● taken, ○ free, ✘ free memory a new box
can't have yet. The gauges show how much is used: green, yellow from 70%,
red from 90%.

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

// capacitySection is a titled group of the board's lines.
type capacitySection struct {
	title string
	rows  []capacityRow
}

// capacityRow is a line of the board: what, and its value. level is the
// status whose colour the value's picture takes, "" for no picture.
type capacityRow struct{ what, value, level string }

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
	add := func(k, v string) { fits.rows = append(fits.rows, capacityRow{what: k, value: v}) }
	// The picture comes first: a circle per box the machine has room for.
	if total > 0 && listErr == nil {
		free := max(m.MemMiB-vm.GivenMiB(running), 0) / boxMiB
		v, level := slots(total, total-free, free-more)
		fits.rows = append(fits.rows, capacityRow{"Slots", v, level})
	}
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
		free := max(m.MemMiB-vm.GivenMiB(running), 0) / (g << 10)
		v := fmt.Sprintf("%d in all, %d more now", total, more)
		level := ""
		switch {
		case m.MemMiB == 0:
			v = "-"
		case listErr != nil:
			v = fmt.Sprintf("%d in all", total)
		case total > 0:
			var picture string
			picture, level = slots(total, total-free, free-more)
			v = picture + "  " + v
		}
		bySize.rows = append(bySize.rows, capacityRow{gib(g << 10), v, level})
	}

	kvm := "no /dev/kvm"
	if m.KVM {
		kvm = "yes"
	}
	swap := ofTotal(m.SwapFreeMiB, m.SwapMiB, "free")
	if m.SwapMiB > 0 && m.SwapFreeMiB == 0 {
		swap = "0 GiB free of " + gib(m.SwapMiB) // full, not unknown
	}
	var load float64
	_, loadErr := fmt.Sscan(m.Load, &load)
	hostRows := []capacityRow{
		{what: "Name", value: orDash(m.Hostname)},
		{what: "System", value: orDash(m.OS)},
		{what: "Kernel", value: orDash(m.Kernel) + " (" + m.Arch + ")"},
		{what: "CPU", value: orDash(m.CPUModel)},
		{what: "CPUs", value: fmt.Sprint(m.CPUs)},
		gauge("Load (1, 5, 15m)", load, float64(m.CPUs), loadErr == nil, orDash(m.Load)),
		gauge("Memory", float64(m.MemMiB-m.MemAvailableMiB), float64(m.MemMiB), m.MemAvailableMiB > 0,
			ofTotal(m.MemAvailableMiB, m.MemMiB, "available")),
		gauge("Swap", float64(m.SwapMiB-m.SwapFreeMiB), float64(m.SwapMiB), true, swap),
		gauge("Disk (home)", float64(m.DiskMiB-m.DiskFreeMiB), float64(m.DiskMiB), m.DiskFreeMiB > 0,
			ofTotal(m.DiskFreeMiB, m.DiskMiB, "free")+", a new box waits for "+gib(vm.MinFreeDiskMiB)),
	}
	if hostOS == "linux" {
		hostRows = append(hostRows, capacityRow{what: "KVM", value: kvm})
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
		row := capacityRow{what: v.Name, value: orDash(v.Type) + ", " + orDash(v.Status)}
		if mem > 0 && m.MemMiB > 0 { // its share of the machine's memory
			row.value, row.level = bar(float64(mem)/float64(m.MemMiB))+"  "+row.value, "running"
		}
		boxes.rows = append(boxes.rows, row)
	}
	boxes.rows = append([]capacityRow{
		{what: "Count", value: fmt.Sprint(len(running))},
		gauge("Memory given", float64(given), float64(m.MemMiB), true, gib(given)+" of "+gib(m.MemMiB)),
		{what: "vCPUs given", value: fmt.Sprintf("%d on %d CPUs (shared)", vcpus, m.CPUs)},
	}, boxes.rows...)
	return append(out, boxes)
}

const (
	// barWidth is a gauge's cells.
	barWidth = 20
	// maxSlots is the most circles drawn one each; more are drawn to scale.
	maxSlots = 32
)

// bar is a gauge filled to part of 1. Anything used shows, and only a
// full one is full: rounding must not hide either.
func bar(part float64) string {
	n := int(math.Round(part * barWidth))
	switch {
	case part <= 0:
		n = 0
	case part >= 1:
		n = barWidth
	default:
		n = min(max(n, 1), barWidth-1)
	}
	return strings.Repeat("━", n) + strings.Repeat("─", barWidth-n)
}

// usedLevel is the colour of a picture this much used: green, yellow from
// 70%, red from 90%.
func usedLevel(part float64) string {
	switch {
	case part >= 0.9:
		return "dead"
	case part >= 0.7:
		return "paused"
	}
	return "running"
}

// gauge is a row showing how much of total is used, before its text; the
// text alone when that isn't known.
func gauge(what string, used, total float64, known bool, text string) capacityRow {
	if !known || total <= 0 {
		return capacityRow{what: what, value: text}
	}
	part := used / total
	return capacityRow{what, fmt.Sprintf("%s %3.0f%%  %s", bar(part), part*100, text), usedLevel(part)}
}

// slots draws total boxes' room: ● taken, ✘ blocked (the memory is free
// but a new box waits, for disk), ○ free.
func slots(total, taken, blocked int64) (picture, level string) {
	level = usedLevel(float64(taken+blocked) / float64(total))
	if total > maxSlots {
		// To scale, the free rounded down: a circle too few, never too many.
		free := (total - taken - blocked) * maxSlots / total
		taken = (taken*maxSlots + total - 1) / total
		blocked, total = maxSlots-taken-free, maxSlots
	}
	return strings.Repeat("●", int(taken)) + strings.Repeat("✘", int(blocked)) +
		strings.Repeat("○", int(total-taken-blocked)), level
}

// pictureFill is the filled part of a row's picture.
var pictureFill = regexp.MustCompile(`[━●✘]+`)

// paintPicture colours it, when the row has a level.
func paintPicture(s, level string) string {
	st, ok := stateStyle(level)
	if !ok {
		return s
	}
	return pictureFill.ReplaceAllStringFunc(s, func(f string) string { return st.Render(f) })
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
			if _, err := fmt.Fprintf(w, "  %-18s %s\n", r.what, paintPicture(r.value, r.level)); err != nil {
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
				shown = append(shown, tableRow{key: s.title + "/" + r.what, cells: []string{r.what, r.value}, picture: r.level})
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
