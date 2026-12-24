package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/store"
)

func chooseSource(ctx context.Context, name string, add, remove []string) error {
	if len(add)+len(remove) == 0 {
		return fmt.Errorf("choose needs --add or --remove\n%s", usage)
	}
	return switchSource(ctx, name, func(ctx context.Context, home store.Store) (*store.Candidate, error) {
		return home.PrepareChoice(ctx, name, add, remove)
	})
}

// reading shows on standard error how far the reading of other repositories is, when a person watches.
func reading(ctx context.Context) context.Context {
	if !term.IsTerminal(int(os.Stderr.Fd())) {
		return ctx
	}
	return store.WithProgress(ctx, func(done, total int) {
		// reason: a progress line that cannot be written changes nothing
		if done == total {
			_, _ = fmt.Fprintln(os.Stderr)
			return
		}
		_, _ = fmt.Fprintf(os.Stderr, "\rReading repository %d of %d", done+1, total)
	})
}

// printChoosable lists, before a source is added, the packages that were not read and how to choose them.
func printChoosable(out io.Writer, snapshot store.Snapshot, tooMany bool) {
	names := snapshot.NotChosen()
	if len(names) == 0 {
		return
	}
	line(out, "")
	if tooMany {
		addresses := map[string]bool{}
		for _, pkg := range snapshot.Marketplace.Packages {
			if pkg.NotChosen {
				addresses[pkg.Origin.Address] = true
			}
		}
		line(out, "This marketplace names %d other repositories, more than 10, so none of them was read.", len(addresses))
	} else {
		line(out, "The repositories of these packages were not read, because you did not choose them.")
	}
	line(out, "Their packages: %s", strings.Join(names, ", "))
	line(out, "To choose, add \"--package <name>\" to this command, once for each. "+
		"After a yes, you can also run: beech source choose %s --add <name>", snapshot.Marketplace.Name)
}

// printUnchosenDependencies says which chosen packages need one that is not chosen, and the command that adds it.
func printUnchosenDependencies(out io.Writer, snapshot store.Snapshot) {
	market := snapshot.Marketplace.Name
	unchosen := snapshot.NotChosen()
	for _, pkg := range snapshot.Marketplace.Packages {
		if pkg.Unavailable != "" {
			continue
		}
		for _, dependency := range pkg.Dependencies {
			if dependency.Marketplace == market && slices.Contains(unchosen, dependency.Name) {
				line(out, "%s@%s depends on %s, which is not chosen. To choose it, run: beech source choose %s --add %s",
					pkg.Name, market, dependencyName(dependency), market, dependency.Name)
			}
		}
	}
}

type shownNotChosen struct {
	Package string `json:"package"`
	Reason  string `json:"reason"`
}

func notChosen(view catalog.View) []shownNotChosen {
	result := []shownNotChosen{}
	all := view.NotChosen()
	for _, market := range slices.Sorted(maps.Keys(all)) {
		for _, name := range all[market] {
			result = append(result, shownNotChosen{name + "@" + market,
				fmt.Sprintf("not chosen: run \"beech source choose %s --add %s\"", market, name)})
		}
	}
	return result
}

// printShownNotChosen is one line for each marketplace: a big one has hundreds of such packages.
func printShownNotChosen(out io.Writer, packages []shownNotChosen) {
	names := map[string][]string{}
	for _, one := range packages {
		name, market, _ := strings.Cut(one.Package, "@")
		names[market] = append(names[market], name)
	}
	for _, market := range slices.Sorted(maps.Keys(names)) {
		line(out, "not chosen: run \"beech source choose %s --add <name>\" for one of: %s",
			market, strings.Join(names[market], ", "))
	}
}
