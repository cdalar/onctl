package cmd

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/cobra"
)

var (
	capabilitiesMarkdown bool
	capabilitiesAll      bool
)

var capabilitiesCmd = &cobra.Command{
	Use:     "capabilities [provider]",
	Aliases: []string{"caps"},
	Short:   "Show what each provider can do",
	Long: `Shows what each provider can do: what onctl pause does there, whether
it needs an onctl.yaml, whether create takes --size and --image, and which
extra commands (images, sizes, restart) work with it.

With a provider name, shows that provider alone, and the implementation
details below it. --all shows those details for every provider: how a
paused VM is listed, how ssh readiness is known, and so on. There, a value
marked ? is declared from the provider's code but not yet proven by the
contract suite (go test -tags contract ./pkg/cloud/).`,
	Example: `  onctl capabilities
  onctl capabilities hetzner
  onctl capabilities --all
  onctl capabilities --markdown`,
	Args:      cobra.MaximumNArgs(1),
	ValidArgs: providerIDs(),
	RunE: func(cmd *cobra.Command, args []string) error {
		out := cmd.OutOrStdout()
		if len(args) == 1 {
			c, err := cloud.CapabilitiesOf(args[0])
			if err != nil {
				return fmt.Errorf("unknown provider %q: one of %s", args[0], strings.Join(providerIDs(), ", "))
			}
			writeProviderCapabilities(out, c)
			return nil
		}
		switch {
		case capabilitiesMarkdown:
			writeCapabilitiesMarkdown(out, cloud.Matrix())
		case capabilitiesAll:
			writeDetailsTable(out, cloud.Matrix())
		default:
			writeCapabilitiesTable(out, cloud.Matrix())
		}
		return nil
	},
}

func init() {
	capabilitiesCmd.Flags().BoolVar(&capabilitiesMarkdown, "markdown", false, "print the table as markdown (for the docs)")
	capabilitiesCmd.Flags().BoolVar(&capabilitiesAll, "all", false, "show every provider's implementation details")
	rootCmd.AddCommand(capabilitiesCmd)
}

func providerIDs() []string {
	var ids []string
	for _, c := range cloud.Matrix() {
		ids = append(ids, c.Provider)
	}
	return ids
}

// summaryHeadings are the columns of the table a user reads to pick a
// provider; summaryRow fills them.
var summaryHeadings = []string{"PROVIDER", "PAUSE", "NEEDS ONCTL.YAML", "--size", "--image", "EXTRA COMMANDS"}

// markdownHeadings are summaryHeadings as the docs show them.
var markdownHeadings = []string{"Provider", "`onctl pause`", "Needs `onctl.yaml`", "`--size`", "`--image`", "Extra commands"}

// summaryRow is one provider's row in words a user acts on: what pause
// does, whether create works without an onctl.yaml, whether --size and
// --image are taken (or the config key to set instead), and the optional
// commands it supports.
func summaryRow(c cloud.Capabilities) []string {
	var extra []string
	for _, e := range []struct {
		has  bool
		name string
	}{
		{c.ListImages.Value, "images"},
		{c.ListSizes.Value, "sizes"},
		{c.Restart.Value, "restart"},
	} {
		if e.has {
			extra = append(extra, e.name)
		}
	}
	return []string{
		c.Provider,
		pauseInWords(c.Pause.Value),
		wordYesNo(!c.ConfigOptional.Value),
		sourceInWords(c.Size.Value),
		sourceInWords(c.Image.Value),
		orNone(strings.Join(extra, ", ")),
	}
}

func pauseInWords(p cloud.PauseKind) string {
	switch p {
	case cloud.PauseStop:
		return "stops the VM"
	case cloud.PauseSnapshotMemory:
		return "snapshots memory"
	case cloud.PauseSnapshotDelete:
		return "snapshots, deletes server"
	default:
		return "no"
	}
}

func sourceInWords(s cloud.Source) string {
	switch s.Kind {
	case cloud.FromRequest:
		return "yes"
	case cloud.FromConfig:
		return "no, set " + s.Key
	default:
		return "no"
	}
}

func wordYesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func summaryRows(matrix []cloud.Capabilities) [][]string {
	rows := [][]string{summaryHeadings}
	for _, c := range matrix {
		rows = append(rows, summaryRow(c))
	}
	return rows
}

const capabilitiesFooter = "onctl capabilities <provider> or --all shows the implementation details."

func writeCapabilitiesTable(w io.Writer, matrix []cloud.Capabilities) {
	writeTabbed(w, summaryRows(matrix), "")
	_, _ = fmt.Fprintln(w, "\n"+capabilitiesFooter)
}

func writeCapabilitiesMarkdown(w io.Writer, matrix []cloud.Capabilities) {
	rows := summaryRows(matrix)
	rows[0] = markdownHeadings
	for i, row := range rows {
		_, _ = fmt.Fprintln(w, "| "+strings.Join(row, " | ")+" |")
		if i == 0 {
			_, _ = fmt.Fprintln(w, "|"+strings.Repeat(" --- |", len(row)))
		}
	}
}

func writeTabbed(w io.Writer, rows [][]string, indent string) {
	tw := tabwriter.NewWriter(w, 2, 2, 3, ' ', 0)
	for _, row := range rows {
		_, _ = fmt.Fprintln(tw, indent+strings.Join(row, "\t"))
	}
	_ = tw.Flush()
}

// detailColumns are the implementation details --all shows: a heading
// and the matrix cell under it.
var detailColumns = []struct{ heading, cell string }{
	{"PAUSE", "pause"},
	{"PAUSED IN", "stopped-in"},
	{"SSH READY", "ssh-ready"},
	{"DEAD", "reports-dead"},
	{"NO CONFIG", "config-optional"},
	{"--SIZE", "size"},
	{"--IMAGE", "image"},
	{"IMAGES", "list-images"},
	{"SIZES", "list-sizes"},
	{"RESTART", "restart"},
	{"SNAPSHOT RM", "destroy-snapshot"},
	{"TUNNEL", "dial"},
	{"ADD KEY", "authorize-key"},
}

// detailValue is a cell's value as the matrix declares it, with ? when
// the contract suite doesn't prove it yet.
func detailValue(c cloud.NamedCell) string {
	var s string
	switch v := c.Value.(type) {
	case bool:
		s = "-"
		if v {
			s = "yes"
		}
	case cloud.PauseKind:
		s = map[cloud.PauseKind]string{
			cloud.PauseStop:           "stop",
			cloud.PauseSnapshotDelete: "snapshot, delete",
			cloud.PauseSnapshotMemory: "snapshot memory",
			cloud.PauseUnsupported:    "-",
		}[v]
	case cloud.Listing:
		s = map[cloud.Listing]string{
			cloud.InList:       "List",
			cloud.InListPaused: "ListPaused",
			cloud.InBoth:       "both",
			cloud.InNeither:    "-",
		}[v]
	case cloud.Readiness:
		s = string(v)
	case cloud.Source:
		switch v.Kind {
		case cloud.FromRequest:
			s = "yes"
		case cloud.FromConfig:
			s = "via " + v.Key
		default:
			s = "-"
		}
	case []string:
		s = strings.Join(v, ", ")
		if s == "" {
			s = "-"
		}
	default:
		s = fmt.Sprint(v)
	}
	if !c.Proven {
		s += " ?"
	}
	return s
}

// detailRows is the --all table: a heading row, then one row per provider.
func detailRows(matrix []cloud.Capabilities) [][]string {
	head := []string{"PROVIDER"}
	for _, col := range detailColumns {
		head = append(head, col.heading)
	}
	rows := [][]string{head}
	for _, c := range matrix {
		row := []string{c.Provider}
		for _, col := range detailColumns {
			cell, _ := c.Cell(col.cell)
			row = append(row, detailValue(cell))
		}
		rows = append(rows, row)
	}
	return rows
}

const detailsLegend = "? = declared from the provider's code, not yet proven by the contract suite"

func writeDetailsTable(w io.Writer, matrix []cloud.Capabilities) {
	writeTabbed(w, detailRows(matrix), "")
	_, _ = fmt.Fprintln(w, "\n"+detailsLegend)
}

// writeProviderCapabilities shows one provider: its summary, then its
// implementation details, paused statuses included.
func writeProviderCapabilities(w io.Writer, c cloud.Capabilities) {
	_, _ = fmt.Fprintln(w, c.Provider)
	row := summaryRow(c)
	var summary [][]string
	for i := 1; i < len(row); i++ {
		summary = append(summary, []string{summaryHeadings[i], row[i]})
	}
	writeTabbed(w, summary, "  ")

	_, _ = fmt.Fprintln(w, "\nDetails")
	var details [][]string
	for _, col := range detailColumns {
		cell, _ := c.Cell(col.cell)
		details = append(details, []string{col.heading, detailValue(cell)})
		if col.cell == "stopped-in" {
			statuses, _ := c.Cell("paused-statuses")
			details = append(details, []string{"PAUSED STATUS", detailValue(statuses)})
		}
	}
	writeTabbed(w, details, "  ")
	_, _ = fmt.Fprintln(w, "\n"+detailsLegend)
}
