package launch

import (
	"fmt"
	"syscall"
	"unsafe"
)

const (
	procInfoUsage = 9 // PROC_INFO_CALL_PIDRUSAGE
	usageV0       = 0 // RUSAGE_INFO_V0
	residentAt    = 8
	footprintAt   = 9
)

// Memory is what the worker holds: the larger of its resident size and its footprint, which also counts the pages
// that the system compressed.
func (w *Worker) Memory() (int64, error) {
	// struct rusage_info_v0 of the system is twelve numbers of this size.
	var usage [12]uint64
	_, _, failed := syscall.Syscall6(syscall.SYS_PROC_INFO, procInfoUsage, uintptr(w.process.Process.Pid), usageV0, 0,
		uintptr(unsafe.Pointer(&usage[0])), unsafe.Sizeof(usage))
	if failed != 0 {
		return 0, fmt.Errorf("read the size of the worker: %w", failed)
	}
	return int64(max(usage[residentAt], usage[footprintAt])), nil
}
