package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A table wider than the screen must give up width in its widest column,
// not push the last columns off the right edge.
func TestShrinkColumnsKeepsLastColumns(t *testing.T) {
	widths := []int{10, 6, 60, 8}
	shrinkColumns(widths, 50, 2)
	assert.Equal(t, 50, widths[0]+widths[1]+widths[2]+widths[3]+2*3)
	assert.Equal(t, 8, widths[3])
	assert.Equal(t, "abcd…", ellipsize("abcdefgh", 5))
}

func TestShortImageDropsRegistryAndPath(t *testing.T) {
	assert.Equal(t, "dev:latest", shortImage("ghcr.io/org/dev:latest"))
	assert.Equal(t, "ubuntu-24", shortImage("ubuntu-24"))
}
