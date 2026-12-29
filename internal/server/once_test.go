package server

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// Beech ends its own server with a cancel. A program that did not end must still be named.
func TestWithoutCancel(t *testing.T) {
	left := errors.New("a program is left")
	stopped := fmt.Errorf("serve: %w", context.Canceled)
	for name, test := range map[string]struct {
		err  error
		left bool
	}{
		"nothing":         {nil, false},
		"a cancel":        {stopped, false},
		"a joined cancel": {errors.Join(stopped, context.Canceled), false},
		"both":            {errors.Join(stopped, left), true},
		"another":         {left, true},
	} {
		if got := withoutCancel(test.err); (got != nil) != test.left || errors.Is(got, context.Canceled) {
			t.Errorf("%s: %v", name, got)
		}
	}
}
