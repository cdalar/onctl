package cmd

import (
	"os/exec"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The crumbs line has room for one line, the latest: a line ends at a
// newline, or at the carriage return a redrawn download line starts
// with, less the terminal's control sequences and a log's timestamp; a
// line that came in pieces is one line, and an empty one is nothing new.
func TestLatestLineKeepsTheLastFullLine(t *testing.T) {
	w := &latestLine{changed: make(chan struct{}, 1)}
	_, _ = w.Write([]byte("Creat"))
	_, fresh, _, _ := w.take()
	assert.False(t, fresh, "no full line yet")

	_, _ = w.Write([]byte("ing r-x on fc (debian-12, small)...\nDownloading debian (300 MiB): 20%\r"))
	line, fresh, _, finished := w.take()
	assert.True(t, fresh)
	assert.False(t, finished)
	assert.Equal(t, "Downloading debian (300 MiB): 20%", line, "the latest of the two")
	_, fresh, _, _ = w.take()
	assert.False(t, fresh, "taken once")

	_, _ = w.Write([]byte("\033[KDownloading debian (300 MiB): 40%\n\n   \n"))
	line, fresh, _, _ = w.take()
	assert.True(t, fresh)
	assert.Equal(t, "Downloading debian (300 MiB): 40%", line, "the clear-to-end stripped; blank lines are nothing")

	w.finish(assert.AnError)
	line, fresh, exit, finished := w.take()
	assert.True(t, finished)
	assert.Equal(t, assert.AnError, exit)
	assert.False(t, fresh, "no last words")
	assert.Equal(t, "Downloading debian (300 MiB): 40%", line)

	w = &latestLine{changed: make(chan struct{}, 1)}
	_, _ = w.Write([]byte("2026/12/19 06:05:59 no quota left"))
	w.finish(nil)
	line, fresh, _, _ = w.take()
	assert.True(t, fresh, "a last line with no newline counts")
	assert.Equal(t, "no quota left", line)
}

// A detached start runs behind the screen: what it prints arrives as
// lines, the last of them always, and then how it ended, with its stderr
// kept -- so a failed start can still say why.
func TestChildInBackground(t *testing.T) {
	tail := &tailBuffer{max: 4096}
	c := exec.Command("sh", "-c", `printf 'Creating r-x on fc...\nCloning o/r on r-x...\r\033[KOn branch onctl/r-x.\n' >&2; exit 3`)
	c.Stderr = tail
	cmd := childInBackground(c, "#1", func(err error) tea.Msg {
		return tuiClaudeDoneMsg{repo: "#1", item: 1, err: err, stderr: tail.String()}
	})

	var lines []string
	var done tuiClaudeDoneMsg
	for i := 0; i < 10; i++ {
		switch msg := cmd().(type) {
		case tuiChildLineMsg:
			assert.Equal(t, "#1", msg.name)
			lines = append(lines, msg.line)
			cmd = msg.next
			continue
		case tuiClaudeDoneMsg:
			done = msg
		default:
			t.Fatalf("got %#v", msg)
		}
		break
	}
	require.NotEmpty(t, lines, "nothing it printed was seen")
	assert.Equal(t, "On branch onctl/r-x.", lines[len(lines)-1], "the last line is never skipped for the end")
	for _, l := range lines {
		assert.NotContains(t, l, "\033", l)
	}
	require.Error(t, done.err)
	assert.Equal(t, "exit status 3", done.err.Error())
	assert.Contains(t, done.stderr, "Creating r-x on fc...", "the whole of stderr is kept for the failure's reason")
}

// A child that can't start ends at once, with why.
func TestChildInBackgroundNoSuchCommand(t *testing.T) {
	c := exec.Command("/nonexistent/onctl", "agent")
	cmd := childInBackground(c, "#1", func(err error) tea.Msg { return tuiClaudeDoneMsg{item: 1, err: err} })
	msg, ok := cmd().(tuiClaudeDoneMsg)
	require.True(t, ok, "got %#v", cmd())
	assert.Error(t, msg.err)
}
