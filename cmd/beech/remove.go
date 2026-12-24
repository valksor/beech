package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

func removeSource(ctx context.Context, name string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	source, err := home.Source(name)
	if err != nil {
		return err
	}
	sources, err := home.Sources()
	if err != nil {
		return err
	}
	line(os.Stdout, "Marketplace %s, source %s", name, source.Address)
	// A damaged snapshot must not keep the source.
	if snapshot, err := home.Snapshot(name, source); err != nil {
		line(os.Stdout, "problem: its packages cannot be listed: %v", err)
	} else {
		for _, pkg := range snapshot.Marketplace.Packages {
			line(os.Stdout, "  package %s@%s", pkg.Name, name)
		}
	}
	data, err := home.DataFolders(name)
	if err != nil {
		line(os.Stdout, "problem: %v", err)
	}
	printData(os.Stdout, data)
	values, err := goneValues(home, sources, name, "")
	if err != nil {
		line(os.Stdout, "problem: its stored values cannot be listed, and they stay: %v", err)
	}
	printValues(os.Stdout, values)
	lists := savedFiles(os.Stdout, home, func(ref config.Ref) bool { return ref.Marketplace == name })
	printLists(os.Stdout, lists)
	settings, before, err := config.Read(home.Dir())
	if err != nil {
		line(os.Stdout, "problem: config.json cannot be read, so the programs that you declared stay: %v", err)
	}
	programs := declaredPrograms(settings, func(ref config.Ref) bool { return ref.Marketplace == name })
	printPrograms(os.Stdout, programs)
	options := optionPackages(settings, func(ref config.Ref) bool { return ref.Marketplace == name })
	printOptions(os.Stdout, options)
	for _, mention := range configured(os.Stdout, home).Mentions(func(ref config.Ref) bool { return ref.Marketplace == name }) {
		line(os.Stdout, "  %s names %s", mention.Where(), strings.Join(mention.Refs, ", "))
	}
	for _, other := range slices.Sorted(maps.Keys(sources)) {
		if other == name {
			continue
		}
		snapshot, err := home.Snapshot(other, sources[other])
		if err != nil {
			line(os.Stdout, "problem: %v", err)
			continue
		}
		for _, pkg := range snapshot.Marketplace.Packages {
			for _, dependency := range pkg.Dependencies {
				if dependency.Marketplace == name {
					line(os.Stdout, "  %s@%s needs %s", pkg.Name, other, dependencyName(dependency))
				}
			}
		}
	}
	line(os.Stdout, "The rules and roles stay. They apply again if a marketplace with the name %s is added.", name)
	if approved := approvedServers(configured(io.Discard, home), func(ref config.Ref) bool {
		return ref.Marketplace == name
	}); len(approved) > 0 {
		line(os.Stdout, "The approved read-only marks of its servers stay too, and count only for the source %s.", source.Address)
	}
	question := "Type yes to remove the marketplace, its snapshots and its data: "
	if len(values) > 0 {
		question = "Type yes to remove the marketplace, its snapshots, its data and its stored values: "
	}
	if err := confirm(ctx, question); err != nil {
		return err
	}
	// Before the source, so that no declaration comes back if the same source is added again.
	if len(programs)+len(options) > 0 {
		next := settings
		next.Programs, next.Options = maps.Clone(next.Programs), maps.Clone(next.Options)
		for _, program := range programs {
			delete(next.Programs, program)
		}
		for _, key := range options {
			delete(next.Options, key)
		}
		if err := config.Write(ctx, home, before, next); err != nil {
			return err
		}
	}
	err = home.RemoveSource(ctx, name, source)
	err = errors.Join(err, dropValues(ctx, home, name, values, lists))
	// Also after a failure, because it removes only what state.json does not name.
	cleanup(ctx, home)
	if err != nil {
		return err
	}
	line(os.Stdout, "Removed the marketplace %s.", name)
	return nil
}

// savedFiles finds the saved tool lists of the servers that fit, by file.
func savedFiles(out io.Writer, home store.Store, fits func(config.Ref) bool) map[string]string {
	files, err := upstream.SavedFiles(home.Dir(), func(server string) bool {
		ref, err := config.ParseRef(server)
		return err == nil && fits(ref)
	})
	if err != nil {
		line(out, "problem: %v", err)
	}
	return files
}

func printLists(out io.Writer, lists map[string]string) {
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
	if err := removeValues(ctx, home, values); err != nil {
		return fmt.Errorf("the marketplace is removed, but its stored values are not: %w", err)
	}
	return nil
}

func runPackage(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "remove" {
		return errors.New("unknown command\n" + usage)
	}
	flags := flag.NewFlagSet("package remove", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	values, err := parseWant(flags, args[1:], 1)
	if err != nil {
		return err
	}
	return removePackage(ctx, values[0])
}

// approvedServers is the references of the servers that have approved marks and that fit.
func approvedServers(settings config.Config, fits func(config.Ref) bool) []string {
	var found []string
	for _, server := range slices.Sorted(maps.Keys(settings.Servers)) {
		if ref, err := config.ParseRef(server); err == nil && fits(ref) {
			found = append(found, server)
		}
	}
	return found
}

func printApproved(out io.Writer, servers []string) {
	for _, server := range servers {
		line(out, "  the approved read-only marks of %s", server)
	}
}

// optionPackages are the packages with stored option values that fit.
func optionPackages(settings config.Config, fits func(config.Ref) bool) []string {
	var found []string
	for _, key := range slices.Sorted(maps.Keys(settings.Options)) {
		if ref, err := config.ParseRef(key); err == nil && fits(ref) {
			found = append(found, key)
		}
	}
	return found
}

func printOptions(out io.Writer, packages []string) {
	for _, key := range packages {
		line(out, "  the option values of %s", key)
	}
}

// removePackage takes a package out of each rule and role and removes its data. It stays in the snapshot.
func removePackage(ctx context.Context, key string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	ref, err := config.ParseRef(key)
	if err != nil || ref.Kind != "" {
		return fmt.Errorf("%q is not <package>@<marketplace>", key)
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	installed, err := isInstalled(home, ref)
	if err != nil {
		return err
	}
	settings, before, err := config.Read(home.Dir())
	if err != nil {
		return err
	}
	fits := func(other config.Ref) bool { return other.PackageRef() == key }
	mentions := settings.Mentions(fits)
	data, err := home.DataFolders(ref.Marketplace)
	if err != nil {
		line(os.Stdout, "problem: %v", err)
	}
	data = slices.DeleteFunc(data, func(folder store.DataFolder) bool { return folder.Package != ref.Package })
	sources, err := home.Sources()
	if err != nil {
		return err
	}
	values, err := goneValues(home, sources, ref.Marketplace, ref.Package)
	if err != nil {
		line(os.Stdout, "problem: its stored values cannot be listed, and they stay: %v", err)
	}
	approved := approvedServers(settings, fits)
	programs := declaredPrograms(settings, fits)
	options := optionPackages(settings, fits)
	lists := savedFiles(os.Stdout, home, fits)
	_, granted := settings.Grants[key]
	if !granted && len(mentions)+len(data)+len(values)+len(approved)+len(lists)+len(programs)+len(options) == 0 {
		if !installed {
			return fmt.Errorf("no package %q is installed, and no rule, role, program, data folder or stored value has it",
				key)
		}
		line(os.Stdout, "No rule, role, program, data folder or stored value has %s: there is nothing to remove.", key)
		return nil
	}
	// The check is on the new rules: an "off" of this package goes with it.
	next := settings.Without(fits)
	needing, err := catalog.Needing(home, next, key)
	if err != nil {
		return fmt.Errorf("find the packages that need %s: %w", key, err)
	}
	if len(needing) > 0 {
		return fmt.Errorf("cannot remove %s: %s", key, strings.Join(needing, "; "))
	}

	line(os.Stdout, "Package %s", key)
	for _, mention := range mentions {
		line(os.Stdout, "  %s loses %s", mention.Where(), strings.Join(mention.Refs, ", "))
	}
	printApproved(os.Stdout, approved)
	printPrograms(os.Stdout, programs)
	if granted {
		line(os.Stdout, "  its grant of the sandbox")
	}
	printOptions(os.Stdout, options)
	printData(os.Stdout, data)
	printValues(os.Stdout, values)
	printLists(os.Stdout, lists)
	if installed {
		line(os.Stdout, "The package stays in the snapshot, because a source updates as a whole.")
	}
	question := "Type yes to remove it from the rules and roles, and to remove its data: "
	if len(values) > 0 {
		question = "Type yes to remove it from the rules and roles, and to remove its data and stored values: "
	}
	if err := confirm(ctx, question); err != nil {
		return err
	}
	if granted || len(mentions)+len(approved)+len(programs)+len(options) > 0 {
		if err := config.Write(ctx, home, before, next); err != nil {
			return err
		}
	}
	var removal error
	if len(data) > 0 {
		removal = home.RemoveData(ctx, ref.Marketplace, ref.Package)
	}
	cleanup(ctx, home)
	if err := upstream.RemoveFiles(lists); err != nil {
		return fmt.Errorf("the rules and roles are changed, but the saved tool lists are not removed: %w", err)
	}
	if removal != nil {
		return fmt.Errorf("the rules and roles are changed, but the data is not removed: %w", removal)
	}
	if err := removeValues(ctx, home, values); err != nil {
		return fmt.Errorf("the package is removed, but its stored values are not: %w", err)
	}
	line(os.Stdout, "Removed %s.", key)
	return nil
}

// isInstalled refuses another spelling of a package, which some file systems would take for its data folder.
func isInstalled(home store.Store, ref config.Ref) (bool, error) {
	sources, err := home.Sources()
	if err != nil {
		return false, err
	}
	for market, source := range sources {
		if !strings.EqualFold(market, ref.Marketplace) {
			continue
		}
		snapshot, err := home.Snapshot(market, source)
		if err != nil {
			return false, err
		}
		for _, pkg := range snapshot.Marketplace.Packages {
			if !strings.EqualFold(pkg.Name, ref.Package) {
				continue
			}
			if pkg.Name != ref.Package || market != ref.Marketplace {
				return false, fmt.Errorf("%q is written %s@%s", ref.PackageRef(), pkg.Name, market)
			}
			return true, nil
		}
	}
	return false, nil
}

func printData(out io.Writer, data []store.DataFolder) {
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
