package buildinfo

import (
	"runtime/debug"
	"testing"
)

func TestCommit(t *testing.T) {
	with := func(pairs ...string) *debug.BuildInfo {
		info := &debug.BuildInfo{}
		for i := 0; i < len(pairs); i += 2 {
			info.Settings = append(info.Settings, debug.BuildSetting{Key: pairs[i], Value: pairs[i+1]})
		}
		return info
	}
	for want, info := range map[string]*debug.BuildInfo{
		"unknown":                   with("GOOS", "linux"),
		"abc123":                    with("vcs.revision", "abc123", "vcs.modified", "false"),
		"abc123 with local changes": with("vcs.revision", "abc123", "vcs.modified", "true"),
	} {
		if got := commit(info); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := commit(nil); got != "unknown" {
		t.Errorf("without build information: %q", got)
	}
}
