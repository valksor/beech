package manage

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

// SavedFiles finds the saved tool lists of the servers that fit, by file.
func SavedFiles(out *Lines, home store.Store, fits func(config.Ref) bool) map[string]string {
	files, err := upstream.SavedFiles(home.Dir(), func(server string) bool {
		ref, err := config.ParseRef(server)
		return err == nil && fits(ref)
	})
	if err != nil {
		line(out, "problem: %v", err)
	}
	return files
}

func PrintLists(out *Lines, lists map[string]string) {
	for _, server := range slices.Sorted(maps.Values(lists)) {
		line(out, "  saved tool list of %s", server)
	}
}

// dropValues also runs after a later step failed, because a gone source must leave no value and no tool list.
func dropValues(
	ctx context.Context, home store.Store, name string, values []secrets.Entry, lists map[string]string,
) error {
	left, err := home.Sources()
	if err != nil {
		return err
	}
	if _, kept := left[name]; kept {
		return nil
	}
	if err := upstream.RemoveFiles(lists); err != nil {
		return fmt.Errorf("the marketplace is removed, but its saved tool lists are not: %w", err)
	}
	if err := RemoveValues(ctx, home, values); err != nil {
		return fmt.Errorf("the marketplace is removed, but its stored values are not: %w", err)
	}
	return nil
}

// ApprovedServers is the references of the servers that have approved marks and that fit.
func ApprovedServers(settings config.Config, fits func(config.Ref) bool) []string {
	var found []string
	for _, server := range slices.Sorted(maps.Keys(settings.Servers)) {
		if ref, err := config.ParseRef(server); err == nil && fits(ref) {
			found = append(found, server)
		}
	}
	return found
}

func PrintApproved(out *Lines, servers []string) {
	for _, server := range servers {
		line(out, "  the approved read-only marks of %s", server)
	}
}

// OptionPackages are the packages with stored option values that fit.
func OptionPackages(settings config.Config, fits func(config.Ref) bool) []string {
	var found []string
	for _, key := range slices.Sorted(maps.Keys(settings.Options)) {
		if ref, err := config.ParseRef(key); err == nil && fits(ref) {
			found = append(found, key)
		}
	}
	return found
}

func PrintOptions(out *Lines, packages []string) {
	for _, key := range packages {
		line(out, "  the option values of %s", key)
	}
}

func PrintData(out *Lines, data []store.DataFolder) {
	for _, folder := range data {
		line(out, "  data folder %s, %s", folder.Path, sizeText(folder.Size))
	}
}

func sizeText(size int64) string {
	switch {
	case size < 1<<10:
		return fmt.Sprintf("%d bytes", size)
	case size < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(size)/(1<<10))
	}
	return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
}

// DeclaredPrograms are the names of the declared programs whose reference fits.
func DeclaredPrograms(settings config.Config, fits func(config.Ref) bool) []string {
	var found []string
	for _, name := range slices.Sorted(maps.Keys(settings.Programs)) {
		if ref, err := config.ParseRef(settings.Programs[name].Ref(name)); err == nil && fits(ref) {
			found = append(found, name)
		}
	}
	return found
}

func PrintPrograms(out *Lines, names []string) {
	for _, name := range names {
		line(out, "  the program %s that you declared", name)
	}
}
