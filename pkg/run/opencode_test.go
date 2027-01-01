package run

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenCodePackage(t *testing.T) {
	for _, m := range []string{"x86_64", "aarch64"} {
		url, sum, ok := OpenCodePackage(m)
		require.True(t, ok, m)
		assert.Contains(t, url, OpenCodeVersion+".tgz")
		assert.Regexp(t, "^[0-9a-f]{128}$", sum)
		assert.Contains(t, OpenCode.Install, url)
		assert.Contains(t, OpenCode.Install, sum)
	}
	_, _, ok := OpenCodePackage("riscv64")
	assert.False(t, ok)
}
