package launch

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Memory is the resident size of the worker and of what is below it: the sandbox starts the worker as a grandchild.
func (w *Worker) Memory() (int64, error) {
	return resident(w.process.Process.Pid, 3)
}

func resident(pid, depth int) (int64, error) {
	folder := "/proc/" + strconv.Itoa(pid)
	data, err := os.ReadFile(folder + "/statm")
	if err != nil {
		return 0, fmt.Errorf("read the size of the worker: %w", err)
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return 0, fmt.Errorf("read the size of the worker: %q has no resident size", folder)
	}
	pages, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("read the size of the worker: %w", err)
	}
	total := pages * int64(os.Getpagesize())
	if depth == 0 {
		return total, nil
	}
	// Each thread has its own list, and the sandbox starts its child from the first.
	below, err := os.ReadFile(folder + "/task/" + strconv.Itoa(pid) + "/children")
	if err != nil {
		return total, nil // reason: a process that ends has no list
	}
	for _, field := range strings.Fields(string(below)) {
		child, err := strconv.Atoi(field)
		if err != nil {
			return 0, fmt.Errorf("read the children of the worker: %w", err)
		}
		if size, err := resident(child, depth-1); err == nil { // reason: a child that has ended holds nothing
			total += size
		}
	}
	return total, nil
}
