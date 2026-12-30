package sandbox

import "golang.org/x/sys/unix"

func protectRelay() error {
	// Close-on-exec handles descriptor inheritance. Make the relay's
	// descriptors private to the relay through /proc as well.
	return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0)
}
