package main

import (
	"fmt"

	"github.com/valksor/beech/internal/codemode"
)

// runExecuteWorker runs the one program that "beech mcp" gives it on standard input.
func runExecuteWorker(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%s takes no argument: only Beech starts it", codemode.WorkerCommand)
	}
	return codemode.RunWorker()
}
