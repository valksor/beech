package main

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/buildinfo"
)

func TestVersion(t *testing.T) {
	shown := func() string {
		var out strings.Builder
		if err := runVersion(&out, nil); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	rest := ", commit " + buildinfo.Commit() + ", " + runtime.GOOS + "/" + runtime.GOARCH + "\n"
	if got := shown(); got != "beech development"+rest {
		t.Errorf("without a set version: %q", got)
	}
	old := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = old })
	buildinfo.Version = "9.8.7"
	if got := shown(); got != "beech 9.8.7"+rest {
		t.Errorf("with a set version: %q", got)
	}
	if err := run(context.Background(), []string{"version", "extra"}); err == nil {
		t.Error("an argument must be refused")
	}
}
