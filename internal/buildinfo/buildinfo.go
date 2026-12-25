// Package buildinfo says which build of Beech this is.
package buildinfo

import "runtime/debug"

// Version is set by scripts/build.sh.
var Version = "development"

// Commit is the commit that Beech is built from, or "unknown" for a build without Git, such as a test.
func Commit() string {
	info, _ := debug.ReadBuildInfo()
	return commit(info)
}

func commit(info *debug.BuildInfo) string {
	if info == nil {
		return "unknown"
	}
	settings := map[string]string{}
	for _, setting := range info.Settings {
		settings[setting.Key] = setting.Value
	}
	switch revision := settings["vcs.revision"]; {
	case revision == "":
		return "unknown"
	case settings["vcs.modified"] == "true":
		return revision + " with local changes"
	default:
		return revision
	}
}
