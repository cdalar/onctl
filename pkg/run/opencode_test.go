package run

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenCodePackage(t *testing.T) {
	// -musl: Alpine's libc can't run the other build, so the box's own
	// install has to be able to pick it.
	for _, m := range []string{"x86_64", "aarch64", "x86_64-musl", "aarch64-musl"} {
		url, sum, ok := OpenCodePackage(m)
		require.True(t, ok, m)
		assert.Contains(t, url, OpenCodeVersion+".tgz")
		assert.Regexp(t, "^[0-9a-f]{128}$", sum)
		assert.Contains(t, OpenCode.Install, url)
		assert.Contains(t, OpenCode.Install, sum)
	}
	glibc, _, _ := OpenCodePackage("aarch64")
	musl, _, _ := OpenCodePackage("aarch64-musl")
	assert.NotEqual(t, glibc, musl)
	assert.Contains(t, musl, "cli-linux-arm64-musl")
	_, _, ok := OpenCodePackage("riscv64")
	assert.False(t, ok)
}
