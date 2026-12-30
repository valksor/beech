package launch

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func exitBySignal(ended syscall.Signal) {
	if ended == syscall.SIGKILL {
		_ = unix.Kill(os.Getpid(), ended)
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// The Go runtime handles some fatal signals itself. Install the kernel default,
	// represented by a zero action on both supported Linux architectures.
	var action [4]uint64
	const maskSize = 8
	if _, _, err := unix.RawSyscall6(unix.SYS_RT_SIGACTION, uintptr(ended),
		uintptr(unsafe.Pointer(&action)), 0, maskSize, 0, 0); err != 0 {
		return
	}
	const unblock = 1
	mask := uint64(1) << (uint(ended) - 1)
	if _, _, err := unix.RawSyscall6(unix.SYS_RT_SIGPROCMASK, unblock,
		uintptr(unsafe.Pointer(&mask)), 0, maskSize, 0, 0); err != 0 {
		return
	}
	// Target the thread with the unblocked signal, so there is no race with the fallback exit.
	_ = unix.Tgkill(os.Getpid(), unix.Gettid(), ended)
}
