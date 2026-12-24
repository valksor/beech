package main

import (
	"context"
	"testing"

	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/testrepo"
)

func TestCallerFrom(t *testing.T) {
	full := "full"
	t.Setenv(scope.RoleEnv, "limited")
	if got := callerFrom(nil); got.Role != "limited" || got.RoleErr != nil || got.Dir == "" {
		t.Errorf("environment only: %+v", got)
	}
	if got := callerFrom(&full); got.Role != "" || got.RoleErr == nil {
		t.Errorf("two different roles must give nothing: %+v", got)
	}
	t.Setenv(scope.RoleEnv, "")
	if got := callerFrom(nil); got.RoleErr == nil {
		t.Errorf("an empty role must not become the default role: %+v", got)
	}
}

func TestRunRefusesUnknownInput(t *testing.T) {
	testrepo.Isolate(t)
	for _, args := range [][]string{
		nil, {"other"}, {"mcp", "extra"}, {"mcp", "--other"}, {"mcp", "--role"},
		{"source"}, {"source", "other"}, {"source", "add"}, {"source", "add", "a", "b"}, {"source", "add", "a", "--json"},
		{"source", "list", "a"}, {"source", "show"}, {"source", "show", "a", "--ref", "b"},
		{"source", "update"}, {"source", "update", "a", "b"}, {"source", "rollback"}, {"source", "remove", "a", "--ref", "b"},
		{"source", "follow"}, {"source", "unfollow", "a", "b"}, {"source", "follow", "a", "--json"},
		{"package"}, {"package", "other"}, {"package", "remove"}, {"package", "remove", "a", "b"},
		{"rule"}, {"rule", "other"}, {"rule", "list", "a"}, {"rule", "set"}, {"rule", "remove"}, {"rule", "remove", "a", "b"},
		{"role"}, {"role", "other"}, {"role", "list", "a"}, {"role", "set"}, {"role", "set", "a", "--global"},
		{"show", "a", "b"}, {"show", "--other"}, {"show", ""},
		{"run"}, {"run", "a"}, {"run", "a", "--"}, {"run", "--", "c"}, {"run", "a", "b", "--", "c"}, {"run", "a", "c"},
		{"run", "--other", "a", "--", "c"}, {"run", "a", "--", ""},
		{"runtime"}, {"runtime", "other"}, {"runtime", "list", "a"}, {"runtime", "set", "a"}, {"runtime", "remove"},
	} {
		if err := run(context.Background(), args); err == nil {
			t.Errorf("%q must be refused", args)
		}
	}
}
