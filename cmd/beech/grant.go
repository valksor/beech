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

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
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
	switch args[0] {
	case "list":
		return listGrants(os.Stdout, asJSON)
	case "remove":
		return apply(ctx, func(settings *config.Config) (change, error) {
			old, ok := settings.Grants[values[0]]
			if !ok {
				return change{}, fmt.Errorf("%q has no grant: \"beech grant list\" shows them", values[0])
			}
			delete(settings.Grants, values[0])
			return change{title: "grant " + values[0], old: old}, nil
		}, nil)
	}
	return setGrant(ctx, values[0], grant, network)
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

// checkedGrant is the grant with its network, if each part of it can be granted. beech is the home folder of Beech.
func checkedGrant(grant config.Grant, network []string, beech string) (_ config.Grant, err error) {
	if len(network) > 0 {
		if grant.Network, err = config.ParseNetwork(network); err != nil {
			return grant, err
		}
	}
	for _, origin := range grant.Network.Origins {
		if _, err := config.ParseOrigin(origin); err != nil {
			return grant, err
		}
	}
	for _, path := range slices.Concat(grant.Read, grant.Write) {
		if err := config.CheckGrantPath(path); err != nil {
			return grant, err
		}
		if err := sandbox.CheckPath(path, beech); err != nil {
			return grant, fmt.Errorf("%q cannot be granted: %w", path, err)
		}
	}
	return grant, nil
}

// setGrant replaces what is approved for a package, so that a person sees all of it at once.
func setGrant(ctx context.Context, key string, grant config.Grant, network []string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	ref, err := config.ParseRef(key)
	if err != nil || ref.Own() || ref.Kind != "" {
		return fmt.Errorf("%q is not <package>@<marketplace>", key)
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	if installed, err := isInstalled(home, ref); err != nil {
		return err
	} else if !installed {
		return fmt.Errorf("no package %q is installed", key)
	}
	source, err := home.Source(ref.Marketplace)
	if err != nil {
		return err
	}
	grant.Source = source.Address
	if grant, err = checkedGrant(grant, network, home.Dir()); err != nil {
		return err
	}
	return apply(ctx, func(settings *config.Config) (change, error) {
		result := change{title: "grant " + key, new: grant, notes: grantNotes(grant)}
		if old, ok := settings.Grants[key]; ok {
			result.old = old
		}
		if settings.Grants == nil {
			settings.Grants = map[string]config.Grant{}
		}
		settings.Grants[key] = grant
		return result, nil
	}, nil)
}

// grantNotes say what each part of a grant lets the package do.
func grantNotes(grant config.Grant) []string {
	notes := []string{"In the sandbox, the programs of the package also get:"}
	add := func(given bool, format string, args ...any) {
		if given {
			notes = append(notes, "  "+fmt.Sprintf(format, args...))
		}
	}
	add(grant.Git, "read the Git data of the project, with what its history and its settings hold")
	add(len(grant.Read) > 0, "read %s", strings.Join(grant.Read, ", "))
	add(len(grant.Write) > 0, "read and change %s", strings.Join(grant.Write, ", "))
	add(len(grant.Programs) > 0, "read the folders of the programs %s", strings.Join(grant.Programs, ", "))
	add(grant.Network.All, "the network: they can send away everything that they can read")
	add(len(grant.Network.Origins) > 0, "the network, only to %s: they can send these everything that they can read",
		strings.Join(grant.Network.Origins, ", "))
	add(grant.Decide, "answer \"allow\" and change the input and the results of tools, so they can run any command "+
		"through the client")
	add(grant.HereDocuments, "write here-documents in /tmp on macOS: they can then read and change the "+
		"here-documents that shells outside the sandbox keep there, and so what those shells run")
	if len(notes) == 1 {
		return []string{"This grant gives nothing beyond what is always open."}
	}
	return notes
}

// grantText is one grant as the flags that give it.
func grantText(grant config.Grant) string {
	var parts []string
	add := func(flag string, values ...string) {
		for _, value := range values {
			parts = append(parts, flag+" "+value)
		}
	}
	if grant.Git {
		parts = append(parts, "--git")
	}
	add("--read", grant.Read...)
	add("--write", grant.Write...)
	add("--program", grant.Programs...)
	add("--network", grant.Network.Origins...)
	if grant.Network.All {
		add("--network", "all")
	}
	if grant.Decide {
		parts = append(parts, "--decide")
	}
	if grant.HereDocuments {
		parts = append(parts, "--here-documents")
	}
	if len(parts) == 0 {
		return "nothing"
	}
	return strings.Join(parts, " ")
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
		if ref, err := config.ParseRef(key); err == nil && sources[ref.Marketplace].Address != grant.Source {
			note = otherSource
		}
		line(out, "%s  %s%s", key, grantText(grant), note)
	}
	return nil
}
