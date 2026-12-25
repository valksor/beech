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
