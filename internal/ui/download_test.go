package ui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Half a gigabyte takes a while: it has to say so, but not a line per read.
func TestDownloadProgress(t *testing.T) {
	var out bytes.Buffer
	p := &Download{R: strings.NewReader(strings.Repeat("x", 1000)), Out: &out, Name: "alpine", Total: 1000}
	for buf := make([]byte, 10); ; {
		if _, err := p.Read(buf); err != nil {
			break
		}
	}
	assert.Equal(t, 6, strings.Count(out.String(), "\n"), out.String())
	assert.Contains(t, out.String(), "100%")
}

// On a terminal the download is one line that fills up and ends as a
// "Downloaded" line, like docker pull's, not a line per step: each redraw
// has to go back up to the line it drew, and end its line again so the
// spinner below keeps its own.
func TestDownloadProgressBar(t *testing.T) {
	var out bytes.Buffer
	p := &Download{R: strings.NewReader(strings.Repeat("x", 1000)), Out: &out, Name: "alpine", Total: 1000, Bar: true}
	for buf := make([]byte, 250); ; {
		if _, err := p.Read(buf); err != nil {
			break
		}
	}
	draws := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	require.Len(t, draws, 4, out.String())
	assert.False(t, strings.HasPrefix(draws[0], "\033[1A"), "the first draw has no line of its own to go back to")
	assert.Contains(t, draws[0], strings.Repeat("█", 6)+"\033[2m"+strings.Repeat("░", 18))
	assert.Contains(t, draws[0], " 25%")
	for _, d := range draws[1:] {
		assert.True(t, strings.HasPrefix(d, "\033[1A\r\033[K"), "%q doesn't redraw the line above", d)
	}
	assert.Contains(t, draws[3], "Downloaded alpine")
	assert.NotContains(t, draws[3], "░")
}

// A size is said the way the catalog's listing says it.
func TestFormatMiB(t *testing.T) {
	assert.Equal(t, "4.0 GiB", FormatMiB(4<<30))
	assert.Equal(t, "512 MiB", FormatMiB(512<<20))
}

// A download of unknown size can't be a share of anything: it says nothing
// rather than divide by zero or draw a bar that never moves.
func TestDownloadOfUnknownSize(t *testing.T) {
	var out bytes.Buffer
	p := &Download{R: strings.NewReader("data"), Out: &out, Name: "x", Total: -1, Bar: true}
	b := make([]byte, 8)
	n, err := p.Read(b)
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	assert.Empty(t, out.String())
}
