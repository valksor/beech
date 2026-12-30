package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestUpdateArguments(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := runUpdate(t.Context(), &out, []string{"--help"}); err != nil || !strings.Contains(out.String(), "--prerelease") {
		t.Errorf("update help: %q, %v", out.String(), err)
	}
	var invalid usageError
	if err := runUpdate(t.Context(), &out, []string{"unexpected"}); !errors.As(err, &invalid) {
		t.Errorf("unexpected update argument: %v", err)
	}
}
