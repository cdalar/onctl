package ui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// StderrForwardedEnv is set, to anything, for a child whose stderr is a
// pipe that its parent copies to the terminal as it comes: the tui's
// children, whose stderr it also keeps to say why one failed.
const StderrForwardedEnv = "ONCTL_STDERR_FORWARDED"

// barCells is how wide the bar is; a line with it fits in barMinColumns.
const (
	barCells      = 24
	barMinColumns = 70
)

// ProgressBar reports whether what is written to stderr lands on a
// terminal a progress bar's line fits on without wrapping, which redrawing
// it in place depends on. Under the tui stderr is a pipe to that terminal,
// whose width stdout knows.
func ProgressBar() bool {
	f := os.Stderr
	if !term.IsTerminal(int(f.Fd())) {
		if os.Getenv(StderrForwardedEnv) == "" {
			return false
		}
		f = os.Stdout
	}
	if !term.IsTerminal(int(f.Fd())) {
		return false
	}
	width, _, err := term.GetSize(int(f.Fd()))
	return err == nil && width >= barMinColumns
}

// Download reports a download on stderr as it is read. On a terminal it is
// one line with a bar, redrawn in place and replaced by a "Downloaded" line
// at the end. Elsewhere (a log, a pipe) it is the start and every fifth of
// it, a line each. Every write ends its line: a Spinner may be running on
// the line below, and redraws itself there.
type Download struct {
	R     io.Reader
	Out   io.Writer
	Name  string
	Total int64 // 0 when the size isn't known: nothing is reported
	Bar   bool  // Out is a terminal wide enough for the bar

	read  int64
	next  int64 // the percentage to report next
	drawn bool  // the bar's line is there, above the cursor
}

// NewDownload reports the download of total bytes read from r, called
// name, on stderr.
func NewDownload(r io.Reader, name string, total int64) *Download {
	return &Download{R: r, Out: os.Stderr, Name: name, Total: total, Bar: ProgressBar()}
}

func (p *Download) Read(b []byte) (int, error) {
	n, err := p.R.Read(b)
	p.read += int64(n)
	if p.Total <= 0 || p.read*100/p.Total < p.next {
		return n, err
	}
	pct := p.read * 100 / p.Total
	if !p.Bar {
		_, _ = fmt.Fprintf(p.Out, "\r\033[KDownloading %s (%s): %d%%\n", p.Name, FormatMiB(p.Total), pct)
		p.next = pct - pct%20 + 20
		return n, err
	}
	// The first line takes the spinner's; later ones go back up to it.
	up := ""
	if p.drawn {
		up = "\033[1A"
	}
	p.drawn, p.next = true, pct+1
	line := fmt.Sprintf("\033[32m✔\033[0m Downloaded %s (%s)", p.Name, FormatMiB(p.Total))
	if pct < 100 {
		filled := int(pct) * barCells / 100
		line = fmt.Sprintf("  Downloading %s \033[32m%s\033[2m%s\033[0m %3d%%  %s of %s", p.Name,
			strings.Repeat("█", filled), strings.Repeat("░", barCells-filled), pct, FormatMiB(p.read), FormatMiB(p.Total))
	}
	_, _ = fmt.Fprintf(p.Out, "%s\r\033[K%s\n", up, line)
	return n, err
}

// FormatMiB is a size in bytes the way an image's definition states it:
// whole MiB, or GiB to one decimal from 1 GiB up.
func FormatMiB(bytes int64) string {
	const mib, gib = 1 << 20, 1 << 30
	if bytes >= gib {
		return fmt.Sprintf("%.1f GiB", float64(bytes)/gib)
	}
	return fmt.Sprintf("%d MiB", bytes/mib)
}
