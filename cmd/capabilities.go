package cmd

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/cobra"
)

var capabilitiesMarkdown bool

var capabilitiesCmd = &cobra.Command{
	Use:     "capabilities [provider]",
	Aliases: []string{"caps"},
	Short:   "Show what each provider can do",
	Long: `Shows each provider's declared capabilities: what pause does, where a
paused VM is listed, how ssh readiness is known, whether a VM can be dead,
whether it needs an onctl.yaml, where --size and --image go, and which
optional features (images, sizes, restart, snapshot delete, tunnel, adding
a key) it has.

A value marked ? is declared from the provider's code but not yet proven
by the contract suite (go test -tags contract ./pkg/cloud/).

With a provider name, lists that provider's capabilities one per line.`,
	Example: `  onctl capabilities
  onctl capabilities hetzner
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
		if capabilitiesMarkdown {
			writeCapabilitiesMarkdown(out, cloud.Matrix())
			return nil
		}
		writeCapabilitiesTable(out, cloud.Matrix())
		return nil
	},
}

func init() {
	capabilitiesCmd.Flags().BoolVar(&capabilitiesMarkdown, "markdown", false, "print the table as markdown (for the docs)")
	rootCmd.AddCommand(capabilitiesCmd)
}

func providerIDs() []string {
	var ids []string
	for _, c := range cloud.Matrix() {
		ids = append(ids, c.Provider)
	}
	return ids
}

// capabilityColumns are the table's columns: a heading and the cell it
// shows. Paused statuses are left to the per-provider view, where a list
// fits.
var capabilityColumns = []struct{ heading, cell string }{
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

// capabilityValue is a cell's value in words, with ? when the contract
// suite doesn't prove it yet.
func capabilityValue(c cloud.NamedCell) string {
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

// capabilityRows is the table: a heading row, then one row per provider.
func capabilityRows(matrix []cloud.Capabilities) [][]string {
	head := []string{"PROVIDER"}
	for _, col := range capabilityColumns {
		head = append(head, col.heading)
	}
	rows := [][]string{head}
	for _, c := range matrix {
		row := []string{c.Provider}
		for _, col := range capabilityColumns {
			cell, _ := c.Cell(col.cell)
			row = append(row, capabilityValue(cell))
		}
		rows = append(rows, row)
	}
	return rows
}

const capabilitiesLegend = "? = declared from the provider's code, not yet proven by the contract suite"

func writeCapabilitiesTable(w io.Writer, matrix []cloud.Capabilities) {
	tw := tabwriter.NewWriter(w, 2, 2, 3, ' ', 0)
	for _, row := range capabilityRows(matrix) {
		_, _ = fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintln(w, "\n"+capabilitiesLegend)
}

// markdownCell is a table value as the docs show it: a check for yes and
// a dash for none.
var markdownCell = strings.NewReplacer("yes", "✅", "-", "—")

func writeCapabilitiesMarkdown(w io.Writer, matrix []cloud.Capabilities) {
	rows := capabilityRows(matrix)
	for i, row := range rows {
		if i > 0 {
			for j := 1; j < len(row); j++ {
				if !strings.HasPrefix(row[j], "via ") {
					row[j] = markdownCell.Replace(row[j])
				}
			}
		}
		_, _ = fmt.Fprintln(w, "| "+strings.Join(row, " | ")+" |")
		if i == 0 {
			_, _ = fmt.Fprintln(w, "|"+strings.Repeat(" --- |", len(row)))
		}
	}
	_, _ = fmt.Fprintln(w, "\n"+capabilitiesLegend+".")
}

// writeProviderCapabilities lists one provider's capabilities, one per
// line under the table's headings, with its paused statuses too.
func writeProviderCapabilities(w io.Writer, c cloud.Capabilities) {
	tw := tabwriter.NewWriter(w, 2, 2, 3, ' ', 0)
	_, _ = fmt.Fprintf(tw, "%s\t\n", c.Provider)
	for _, col := range capabilityColumns {
		cell, _ := c.Cell(col.cell)
		_, _ = fmt.Fprintf(tw, "  %s\t%s\n", col.heading, capabilityValue(cell))
		if col.cell == "stopped-in" {
			statuses, _ := c.Cell("paused-statuses")
			_, _ = fmt.Fprintf(tw, "  %s\t%s\n", "PAUSED STATUS", capabilityValue(statuses))
		}
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintln(w, "\n"+capabilitiesLegend)
}
