//go:build !darwin && !linux

package vm

// No microVMs are made on this system.
func readHost() host { return host{} }
