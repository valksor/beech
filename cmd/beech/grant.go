package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"io"
	"maps"
	"os"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/store"
)

func runGrant(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	flags := flag.NewFlagSet("grant "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var grant config.Grant
	var network []string
	var asJSON bool
	want := 1
	switch args[0] {
	case "list":
		flags.BoolVar(&asJSON, "json", false, "")
		want = 0
	case "set":
		grantFlags(flags, &grant, &network)
	case "remove":
	default:
		return errors.New("unknown command\n" + usage)
	}
	values, err := parseWant(flags, args[1:], want)
	if err != nil {
		return err
	}
	if args[0] == "list" {
		return listGrants(os.Stdout, asJSON)
	}
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) {
		if args[0] == "remove" {
			return m.RemoveGrant(ctx, values[0])
		}
		return m.SetGrant(ctx, values[0], grant, network)
	})
}

// grantFlags are the flags that say what a grant gives.
func grantFlags(flags *flag.FlagSet, grant *config.Grant, network *[]string) {
	flags.BoolVar(&grant.Git, "git", false, "")
	repeated(flags, "read", &grant.Read)
	repeated(flags, "write", &grant.Write)
	repeated(flags, "program", &grant.Programs)
	repeated(flags, "network", network)
	flags.BoolVar(&grant.Decide, "decide", false, "")
	flags.BoolVar(&grant.HereDocuments, "here-documents", false, "")
}

const otherSource = " (for another source of the marketplace, so it does not count)"

func listGrants(out io.Writer, asJSON bool) error {
	settings, err := current()
	if err != nil {
		return err
	}
	if asJSON {
		grants := settings.Grants
		if grants == nil {
			grants = map[string]config.Grant{}
		}
		return printJSON(out, grants)
	}
	if len(settings.Grants) == 0 {
		line(out, "There is no grant.")
		return nil
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	sources, err := home.Sources()
	if err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(settings.Grants)) {
		grant, note := settings.Grants[key], ""
		if forOtherSource(sources, key, grant) {
			note = otherSource
		}
		line(out, "%s  %s%s", key, cmp.Or(grant.Flags(), "nothing"), note)
	}
	return nil
}

// forOtherSource reports a grant that was given to the package of another source, so it does not count.
func forOtherSource(sources map[string]store.Source, key string, grant config.Grant) bool {
	ref, err := config.ParseRef(key)
	return err == nil && sources[ref.Marketplace].Address != grant.Source
}
