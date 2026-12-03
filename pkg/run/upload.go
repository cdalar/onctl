package run

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"
)

// Upload counts what's sent to the box as it's written, for a progress
// display; Finish ends it, ok when the upload went through.
type Upload interface {
	io.Writer
	Finish(ok bool)
}

// Uploads makes the Upload for sending total bytes under label; nil, or a
// nil Upload, shows nothing.
type Uploads func(label string, total int64) Upload

// TerminalUploads is a progress bar on w when it's a terminal (where \r
// redraws the line), else nothing.
func TerminalUploads(w *os.File) Uploads {
	if !term.IsTerminal(int(w.Fd())) {
		return nil
	}
	return func(label string, total int64) Upload { return &bar{w: w, label: label, total: total} }
}

type bar struct {
	w         io.Writer
	label     string
	total     int64
	done      int64
	lastPrint time.Time
}

func (p *bar) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if time.Since(p.lastPrint) >= 200*time.Millisecond {
		_, _ = fmt.Fprint(p.w, "\r\033[K"+p.line())
		p.lastPrint = time.Now()
	}
	return len(b), nil
}

// Finish draws the bar a last time, full when the upload succeeded, and
// ends its line so what's printed next doesn't land on it.
func (p *bar) Finish(ok bool) {
	if ok {
		p.done = p.total
	}
	_, _ = fmt.Fprintln(p.w, "\r\033[K"+p.line())
}

// line is the bar: label, [####----], bytes sent of total, percentage.
// done counts tar headers too, so it can pass total a little: capped.
func (p *bar) line() string {
	const width = 24
	done := min(p.done, p.total)
	frac := 1.0
	if p.total > 0 {
		frac = float64(done) / float64(p.total)
	}
	filled := int(frac * width)
	return fmt.Sprintf("%s [%s%s] %s / %s %3.0f%%", p.label,
		strings.Repeat("#", filled), strings.Repeat("-", width-filled),
		FormatBytes(done), FormatBytes(p.total), frac*100)
}

// FormatBytes is n bytes as people read them, in powers of 1024: 512 B,
// 2.1 MB, 1.0 GB.
func FormatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
