package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

func removeSource(ctx context.Context, name string) error {
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) { return m.RemoveSource(ctx, name) })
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
