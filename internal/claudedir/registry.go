// Package claudedir writes the registry of plugins of a Claude-shaped folder, which hooks look into.
package claudedir

import (
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/valksor/beech/internal/catalog"
)

// timeForm is how Claude Code writes a time.
const timeForm = "2006-01-02T15:04:05.000Z07:00"

var gitHub = regexp.MustCompile(`^(?:https://github\.com/|ssh://git@github\.com/|git@github\.com:)([^/]+/[^/]+?)(?:\.git)?/?$`)

// Plugin is one entry of installed_plugins.json.
type Plugin struct {
	Market, Name, Version string
	// Folder is where the link in plugins/cache leads.
	Folder string
	// Installed and Updated are times as Claude Code writes them, and Commit can be empty.
	Installed, Updated, Commit string
}

// Market is one entry of known_marketplaces.json.
type Market struct {
	// Folder is where the link in plugins/marketplaces leads, or empty without one.
	Folder string
	// Members are those of the entry, without "installLocation", which the folder gives.
	Members map[string]any
}

// Registry is what a Claude-shaped folder lists, by "<plugin>@<market>" and by marketplace.
type Registry struct {
	Plugins map[string]Plugin
	Markets map[string]Market
}

// Build is the registry of the packages of Beech and of the native plugins. With the same plugin or the same
// marketplace name, the entry of Beech wins.
func Build(listed []catalog.Listed, native Registry) Registry {
	result := Registry{Plugins: map[string]Plugin{}, Markets: map[string]Market{}}
	for _, pkg := range listed {
		result.Plugins[pkg.Name+"@"+pkg.Marketplace] = Plugin{
			Market: pkg.Marketplace, Name: pkg.Name, Version: pkg.Version, Folder: pkg.Root,
			Installed: stamp(pkg.Approved), Updated: stamp(pkg.Checked), Commit: pkg.Commit,
		}
		members := map[string]any{"source": sourceOf(pkg.Source), "lastUpdated": stamp(pkg.Checked)}
		if pkg.Follow {
			members["autoUpdate"] = true
		}
		result.Markets[pkg.Marketplace] = Market{Folder: pkg.Market, Members: members}
	}
	for key, plugin := range native.Plugins {
		if _, ok := result.Plugins[key]; !ok {
			result.Plugins[key] = plugin
		}
	}
	for name, market := range native.Markets {
		if _, ok := result.Markets[name]; !ok {
			result.Markets[name] = market
		}
	}
	return result
}

func stamp(at time.Time) string { return at.UTC().Format(timeForm) }

// sourceOf writes the address of a marketplace as Claude Code does.
func sourceOf(address string) map[string]string {
	if strings.HasPrefix(address, "/") {
		return map[string]string{"source": "directory", "path": address}
	}
	if found := gitHub.FindStringSubmatch(address); found != nil {
		return map[string]string{"source": "github", "repo": found[1]}
	}
	return map[string]string{"source": "git", "url": address}
}

// The links of a plugin and of a marketplace, below the folder.
func cacheLink(p Plugin) string {
	return filepath.Join("plugins", "cache", p.Market, p.Name, p.Version)
}
func marketLink(name string) string { return filepath.Join("plugins", "marketplaces", name) }
