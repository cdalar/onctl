//go:build !darwin && !linux

package vm

func readDetails() Machine { return Machine{} }
