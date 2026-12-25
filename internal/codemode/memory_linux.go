package codemode

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// addressRoom is what the runtime of Go reserves beyond what it holds.
const addressRoom = 512 << 20

// limitAddressSpace makes the system refuse memory beyond the limit, because a large allocation can be faster than the
// watch of the parent.
func limitAddressSpace(memory int64) error {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return fmt.Errorf("read the size of this process: %w", err)
	}
	first, _, _ := strings.Cut(string(data), " ")
	pages, err := strconv.ParseInt(first, 10, 64)
	if err != nil {
		return fmt.Errorf("read the size of this process: %w", err)
	}
	limit := uint64(pages*int64(os.Getpagesize()) + memory + addressRoom)
	return syscall.Setrlimit(syscall.RLIMIT_AS, &syscall.Rlimit{Cur: limit, Max: limit})
}
