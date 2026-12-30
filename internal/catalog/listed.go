package catalog

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/store"
)

// Listed is one package of the registry of a Claude-shaped folder.
type Listed struct {
	Name, Marketplace, Version, Commit string
	// Root is the copy of the package, and Market the folder of its marketplace in the same snapshot.
	Root, Market string
	// Source is the address of the marketplace, and Follow means that a check applies its new commits.
	Source string
	Follow bool
	// Approved is when the active snapshot was approved, and Checked the last good check, or else Approved.
	Approved, Checked time.Time
}

// Listed are the installed packages that the rules turn on as a whole or through an item, with their dependencies. The
// role has no effect.
func (v View) Listed() []Listed {
	if v.resolved == nil {
		return nil
	}
	r := v.resolved
	var result []Listed
	for _, key := range slices.Sorted(maps.Keys(v.packages)) {
		entry := v.packages[key]
		if entry.pkg.Unavailable != "" || r.off[key] != "" || !r.on[key] && !r.someItem(key) || r.broken(key) != "" {
			continue
		}
		found := Listed{
			Name: entry.pkg.Name, Marketplace: entry.market, Version: entry.pkg.Version, Commit: entry.revision,
			Root:   store.PackageDir(entry.dir, entry.market, entry.pkg.Name, entry.pkg.Version),
			Market: filepath.Join(entry.dir, "marketplaces", entry.market),
			Source: entry.source, Follow: entry.use.Follow && !entry.use.Paused,
		}
		if applied := entry.use.Applied; len(applied) > 0 {
			found.Approved = applied[len(applied)-1].Time
		} else if info, err := os.Stat(entry.dir); err == nil { // reason: a source of an older Beech has no record
			found.Approved = info.ModTime()
		}
		found.Checked = found.Approved
		if entry.use.LastError == "" && entry.use.LastCheck.After(found.Approved) {
			found.Checked = entry.use.LastCheck
		}
		result = append(result, found)
	}
	return result
}

// someItem reports whether a rule turns on an item of the package, also as a required hook.
func (r *resolution) someItem(key string) bool {
	for ref := range r.required {
		if strings.HasPrefix(ref, key+"/") {
			return true
		}
	}
	for ref := range r.items {
		if !strings.HasPrefix(ref, key+"/") {
			continue
		}
		parsed, err := config.ParseRef(ref)
		if err == nil && parsed.Kind == config.KindHook && r.wantsItem(parsed) {
			return true
		}
		if err == nil && parsed.Kind != config.KindHook && r.off[ref] == "" {
			return true
		}
	}
	return false
}
