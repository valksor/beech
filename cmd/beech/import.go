package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/transfer"
	"github.com/valksor/beech/internal/upstream"
)

// imported is one import, between the file and the yes of a person.
type imported struct {
	home store.Store
	file transfer.File
	// settings, before and sources are what a person saw here.
	settings config.Config
	before   []byte
	sources  map[string]store.Source
	// next is what config.json gets, and changes are the entries of the file that change it.
	next    config.Config
	changes []transfer.Entry
	left    []string
	// candidates are the fetched sources, and follow says which sources are followed after the import.
	candidates []*store.Candidate
	follow     map[string]bool
}

func runImport(ctx context.Context, args []string) (err error) {
	flags := flag.NewFlagSet("import", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	values, err := parseWant(flags, args, 1)
	if err != nil {
		return err
	}
	if err := requireTerminal(); err != nil {
		return err
	}
	// Before anything is asked or fetched, so that a file that is refused does nothing.
	file, err := transfer.Read(values[0])
	if err != nil {
		return err
	}
	in := &imported{file: file, follow: map[string]bool{}}
	defer func() {
		for _, candidate := range in.candidates {
			err = errors.Join(err, candidate.Close())
		}
	}()
	if err := in.readHere(); err != nil {
		return err
	}
	moved, err := askPaths(ctx, in.file.Missing())
	if err != nil {
		return err
	}
	in.file, in.left = in.file.Relocate(moved)
	if err := in.plan(ctx); err != nil {
		return err
	}
	changed := !sameSettings(in.settings, in.next)
	if !changed && len(in.candidates) == 0 && len(in.follow) == 0 {
		for _, text := range in.left {
			line(os.Stdout, "%s", text)
		}
		line(os.Stdout, "Nothing to change: what the file gives is here already.")
		printImportMissing(os.Stdout, in.home, in.file)
		return nil
	}
	if err := in.show(ctx, os.Stdout); err != nil {
		return err
	}
	if err := in.confirm(ctx); err != nil {
		return err
	}
	if err := in.apply(ctx, changed); err != nil {
		return err
	}
	line(os.Stdout, "Imported %s.", values[0])
	printImportMissing(os.Stdout, in.home, in.file)
	return nil
}

func (in *imported) confirm(ctx context.Context) error {
	started := time.Now()
	err := confirm(ctx, "Type yes to apply all of this: ")
	if len(in.candidates) != 0 {
		outcome := store.ActivityResult(err)
		if errors.Is(err, errNotApproved) {
			outcome = store.ActivityDeclined
		}
		in.home.RecordActivity(store.SourceApproval, outcome, started)
	}
	return err
}

func (in *imported) readHere() error {
	var err error
	if in.home, err = store.Open(); err != nil {
		return err
	}
	if in.settings, in.before, err = config.Read(in.home.Dir()); err != nil {
		return err
	}
	in.sources, err = in.home.Sources()
	return err
}

// askPaths asks where each missing path is here. An empty answer gives "", which leaves out what needs it.
func askPaths(ctx context.Context, missing []transfer.Need) (map[string]string, error) {
	moved := map[string]string{}
	for _, need := range missing {
		line(os.Stdout, "")
		line(os.Stdout, "%s is not on this computer. It is used by: %s", need.Path, strings.Join(need.Users, ", "))
		for {
			answer, err := ask(ctx, "Its path here, or press Enter to leave out what needs it: ")
			if err != nil {
				return nil, err
			}
			if answer == "" {
				line(os.Stdout, "Left out: what needs %s.", need.Path)
				moved[need.Path] = ""
				break
			}
			path, err := filepath.Abs(transfer.Local(answer))
			if err != nil {
				return nil, fmt.Errorf("make %s absolute: %w", answer, err)
			}
			if info, err := os.Stat(path); err != nil || need.Folder && !info.IsDir() {
				line(os.Stdout, "%s is not here.", path)
				continue
			}
			moved[need.Path] = transfer.Portable(path)
			break
		}
	}
	return moved, nil
}

// plan asks about each conflict, fetches what is new, and makes what the import would write.
func (in *imported) plan(ctx context.Context) error {
	addresses, snapshots := map[string]string{}, map[string]store.Snapshot{}
	for _, name := range slices.Sorted(maps.Keys(in.file.Sources)) {
		if err := in.planSource(ctx, name, addresses, snapshots); err != nil {
			return fmt.Errorf("the marketplace %s: %w", name, err)
		}
	}
	in.keepApprovals()
	entries, left := transfer.Entries(in.file, in.settings, addresses, transfer.Packages(snapshots))
	in.left = append(in.left, left...)
	in.next = transfer.Clone(in.settings)
	if err := in.planEntries(ctx, entries); err != nil {
		return err
	}
	if err := in.planRuntimes(ctx); err != nil {
		return err
	}
	if err := in.next.Validate(); err != nil {
		return fmt.Errorf("the file does not fit what is here: %w", err)
	}
	return in.checkNew()
}

func (in *imported) planSource(
	ctx context.Context, name string, addresses map[string]string, snapshots map[string]store.Snapshot,
) error {
	wanted := in.file.Sources[name]
	here, added := in.sources[name]
	for other := range in.sources {
		if !added && strings.EqualFold(other, name) {
			return fmt.Errorf("it is added here as %q", other)
		}
	}
	addresses[name] = transfer.Local(wanted.Address)
	content := false
	var before *store.Source
	if added {
		before = &here
		snapshot, err := in.home.Snapshot(name, here)
		if err != nil {
			return err
		}
		var follow bool
		content, follow = transfer.SameSource(here, snapshot, wanted)
		if content && follow {
			snapshots[name], addresses[name] = snapshot, here.Address
			return nil
		}
		take, err := choose(ctx, "the marketplace "+name, transfer.SourceOf(here, snapshot), wanted)
		if err != nil {
			return err
		}
		if !take {
			snapshots[name], addresses[name] = snapshot, here.Address
			return nil
		}
		if content {
			snapshots[name], in.follow[name] = snapshot, wanted.Follow
			return nil
		}
	}
	pin := store.Pinned{
		Name: name, Address: addresses[name], Ref: wanted.Ref, Digest: wanted.Digest, Chosen: wanted.Chosen,
		Commits: wanted.Commits,
	}
	candidate, err := in.home.PreparePinned(reading(ctx), pin, before)
	if err != nil {
		return err
	}
	in.candidates = append(in.candidates, candidate)
	snapshots[name], in.follow[name] = candidate.Snapshot, wanted.Follow
	return nil
}

func (in *imported) planEntries(ctx context.Context, entries []transfer.Entry) error {
	// The marks of a server that a person added go with its declaration, so the answer for that one counts for them.
	taken := map[string]bool{}
	for _, entry := range entries {
		follows := false
		if entry.Kind == transfer.KindMarks && entry.Server != "" {
			take, decided := taken[entry.Server]
			if decided && !take {
				in.left = append(in.left, "Left out: the read-only marks of "+entry.Name+
					", which are approved for the declaration of the file.")
				continue
			}
			follows = decided
		}
		if entry.Same && !follows {
			continue
		}
		if entry.Here != nil && !follows {
			take, err := choose(ctx, "the "+entry.Kind+" "+entry.Name, entry.Here, entry.File)
			if err != nil {
				return err
			}
			if entry.Kind == transfer.KindServer {
				taken[entry.Name] = take
			}
			if !take {
				continue
			}
		}
		if entry.Kind == transfer.KindServer {
			taken[entry.Name] = true
		}
		entry.Apply(&in.next)
		in.changes = append(in.changes, entry)
	}
	return nil
}

// choose asks which of two things with the same name a person wants. Each other answer stops the import.
func choose(ctx context.Context, what string, here, file any) (takeFile bool, err error) {
	line(os.Stdout, "")
	line(os.Stdout, "Not the same here and in the file: %s.", what)
	if err := printSides(os.Stdout, here, file); err != nil {
		return false, err
	}
	answer, err := ask(ctx, `Type "file" to take that of the file, "here" to keep that here, or anything else to stop: `)
	switch {
	case err != nil:
		return false, err
	case answer == "file":
		return true, nil
	case answer == "here":
		return false, nil
	}
	return false, errNotApproved
}

func printSides(out io.Writer, here, file any) error {
	for _, side := range []struct {
		label string
		value any
	}{{"here", here}, {"file", file}} {
		if side.value == nil {
			continue
		}
		text, err := json.Marshal(side.value, json.Deterministic(true))
		if err != nil {
			return fmt.Errorf("encode what the %s has: %w", side.label, err)
		}
		line(out, "  %s: %s", side.label, text)
	}
	return nil
}

// planRuntimes records the runtimes that the new packages need and that are found here, as an install does.
func (in *imported) planRuntimes(ctx context.Context) error {
	for _, candidate := range in.candidates {
		found, err := newRuntimes(ctx, os.Stdout, in.home, candidate.Snapshot)
		if err != nil {
			return err
		}
		for name, runtime := range found {
			if _, ok := in.next.Runtimes[name]; ok {
				continue
			}
			if in.next.Runtimes == nil {
				in.next.Runtimes = map[string]config.Runtime{}
			}
			runtime.Minimum = in.file.Runtimes[name]
			in.next.Runtimes[name] = runtime
		}
	}
	return nil
}

// checkNew applies the checks that the commands make before they ask.
func (in *imported) checkNew() error {
	for _, entry := range in.changes {
		switch entry.Kind {
		case transfer.KindServer:
			if err := in.home.CheckOwnServer(entry.Name); err != nil {
				return err
			}
		case transfer.KindGrant:
			if err := in.checkPaths(entry.Name, in.next.Grants[entry.Name]); err != nil {
				return err
			}
		case transfer.KindProject:
			project, ok := in.next.Project(transfer.Local(entry.Name), "")
			if ok && project.Grant != nil {
				if err := in.checkPaths("the project hooks of "+entry.Name, *project.Grant); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (in *imported) checkPaths(of string, grant config.Grant) error {
	for _, path := range slices.Concat(grant.Read, grant.Write) {
		if err := sandbox.CheckPath(path, in.home.Dir()); err != nil {
			return fmt.Errorf("the grant of %s: %q cannot be granted: %w", of, path, err)
		}
	}
	return nil
}

func sameSettings(a, b config.Config) bool {
	first, firstErr := json.Marshal(a, json.Deterministic(true))
	second, secondErr := json.Marshal(b, json.Deterministic(true))
	return firstErr == nil && secondErr == nil && string(first) == string(second)
}

// apply writes all of the import, or nothing of it.
func (in *imported) apply(ctx context.Context, changed bool) error {
	var servers []string
	for _, entry := range in.changes {
		if entry.Kind == transfer.KindServer {
			servers = append(servers, entry.Name)
		}
	}
	// The saved tool lists are of the declarations before.
	lists := savedFiles(os.Stdout, in.home, func(ref config.Ref) bool {
		return ref.Own() && slices.Contains(servers, ref.Name)
	})
	err := in.home.Import(ctx, store.Import{
		Seen: in.sources, Candidates: in.candidates, Follow: in.follow, Servers: servers,
		Then: func() error {
			if !changed {
				return config.Replace(in.home, in.before, nil)
			}
			return config.Replace(in.home, in.before, &in.next)
		},
	})
	// Also after a failure, because it removes only what state.json does not name.
	cleanup(ctx, in.home)
	if err != nil {
		return err
	}
	if err := upstream.RemoveFiles(lists); err != nil {
		return fmt.Errorf("the file is imported, but old saved tool lists are not removed: %w", err)
	}
	return nil
}
