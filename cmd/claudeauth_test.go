package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestProviderHint: a hint someone copies from an error has to name the
// provider the box is on, or it targets the wrong cloud.
func TestProviderHint(t *testing.T) {
	saved := cloudProvider
	t.Cleanup(func() { cloudProvider = saved })
	cloudProvider = "hetzner"

	if got, want := providerHint("onctl destroy x"), "onctl -p hetzner destroy x"; got != want {
		t.Errorf("providerHint = %q, want %q", got, want)
	}
}

// Whoever pastes a token has to see which one arrived and that it came
// whole, without it being readable off the screen or the scrollback.
func TestMaskToken(t *testing.T) {
	token := "sk-ant-oat01-" + strings.Repeat("x", 80) + "AbCd"
	got := maskToken(token)
	assert.Equal(t, "sk-ant-oat01"+strings.Repeat("*", len(token)-16)+"AbCd", got)
	assert.Len(t, got, len(token), "its length shows a paste that was cut short")
	assert.NotContains(t, got, "x")
	// Too short for its ends to be shown without giving most of it away.
	assert.Equal(t, strings.Repeat("*", 20), maskToken(strings.Repeat("a", 20)))
	assert.Empty(t, maskToken(""))
}
