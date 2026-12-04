package cmd

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPrintJSONEmptyListingIsAnArray: a script parsing `-o json` must get
// an array whether or not anything is listed, never `null`.
func TestPrintJSONEmptyListingIsAnArray(t *testing.T) {
	var none []string
	out := captureStdout(t, func() { require.NoError(t, printJSON(none)) })
	assert.Equal(t, "[]\n", out)

	out = captureStdout(t, func() { require.NoError(t, printJSON([]string{"a"})) })
	assert.Equal(t, "[\n  \"a\"\n]\n", out)
}

// TestOutputFlagRejectsUnknownFormat: a mistyped format fails before any
// work is done, and json is only on when asked for.
func TestOutputFlagRejectsUnknownFormat(t *testing.T) {
	cmd := &cobra.Command{Use: "x"}
	addOutputFlag(cmd)

	json, err := wantJSON(cmd)
	require.NoError(t, err)
	assert.False(t, json, "table is the default")

	require.NoError(t, cmd.Flags().Set("output", "json"))
	json, err = wantJSON(cmd)
	require.NoError(t, err)
	assert.True(t, json)

	require.NoError(t, cmd.Flags().Set("output", "yaml"))
	_, err = wantJSON(cmd)
	assert.ErrorContains(t, err, `unknown output format "yaml"`)

	wide := &cobra.Command{Use: "y"}
	addOutputFlag(wide, "wide")
	require.NoError(t, wide.Flags().Set("output", "wide"))
	f, err := outputFormat(wide)
	require.NoError(t, err)
	assert.Equal(t, "wide", f)
}
