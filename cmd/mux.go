package cmd

import (
	"fmt"
	"os"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

const (
	muxEnv     = "ONCTL_MUX"
	muxDefault = "herdr"
)

var (
	// mux is the running command's multiplexer: --mux, or the box's.
	mux multiplexer = boxrun.Tmux{}
	// muxArg is --mux; muxExplicit says it was given, so it beats the
	// box's marker.
	muxArg      string
	muxExplicit bool
)

type multiplexer = boxrun.Multiplexer

// muxNamed is the multiplexer --mux names.
func muxNamed(name string) (multiplexer, error) {
	m, err := boxrun.MuxNamed(name)
	if err != nil {
		return nil, fmt.Errorf("--mux: %w", err)
	}
	return m, nil
}

// defaultMux is --mux's default: ONCTL_MUX, else herdr.
func defaultMux() string {
	if v := os.Getenv(muxEnv); v != "" {
		return v
	}
	return muxDefault
}
