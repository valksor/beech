//go:build !linux

package sandbox

func protectRelay() error { return nil } // Only Bubblewrap starts the relay.
