package store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/valksor/beech/internal/pkgformat"
)

// parallelFetches is how many other repositories are read at the same time.
const parallelFetches = 8

// fetchLimit is how long one other repository can take. A test shortens this.
var fetchLimit = 2 * time.Minute

type progressKey struct{}

// WithProgress makes each read of other repositories report how many of them are done.
func WithProgress(ctx context.Context, report func(done, total int)) context.Context {
	return context.WithValue(ctx, progressKey{}, report)
}

// entryOrigin is one entry that names another repository.
type entryOrigin struct {
	name   string
	origin pkgformat.Origin
}

// entryOrigins are the entries of a stored tree that the parser would read from another repository. renamed gives the
// new name of a package.
func entryOrigins(dir string) (found []entryOrigin, renamed func(string) (string, bool), err error) {
	market, err := pkgformat.Parse(dir, func(name string, origin *pkgformat.Origin) (string, error) {
		found = append(found, entryOrigin{name, *origin})
		return "", errors.New("listed only")
	})
	if errors.Is(err, pkgformat.ErrLoose) {
		err = nil // reason: such a source has no entries
	}
	return found, market.Renamed, err
}

// prefetch decides which entries are read, and reads their repositories. A check reads only known addresses.
func (r *remotes) prefetch(
	ctx context.Context, entries []entryOrigin, renamed func(string) (string, bool), local bool,
) error {
	var names []string
	addresses := map[string]bool{}
	for _, entry := range entries {
		names = append(names, entry.name)
		addresses[entry.origin.Address] = true
	}
	selected := r.selection
	if r.known == nil {
		// A check leaves this to a person: the old name is gone there, and that is a reason to wait.
		selected = selected.renamed(renamed)
	}
	r.read, r.chosen = selected.apply(names, len(addresses) > maxUnchosen, r.added)

	wanted := map[repository]pkgformat.Origin{}
	for _, entry := range entries {
		origin := entry.origin
		key := repository{origin.Kind, origin.Address, origin.Ref, origin.SHA}
		if r.pins != nil {
			if r.pins[entry.name] == "" {
				continue
			}
			// Only the fetch gets the commit of the export: the snapshot keeps what the entry says.
			origin.SHA = r.pins[entry.name]
		}
		if _, done := r.clones[key]; !done && r.read[entry.name] && (r.known == nil || r.known[origin.Address]) {
			wanted[key] = origin
		}
	}
	r.fetchAll(ctx, wanted, local)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("read the other repositories: %w", err)
	}
	return nil
}

func (r *remotes) fetchAll(ctx context.Context, wanted map[repository]pkgformat.Origin, local bool) {
	report, _ := ctx.Value(progressKey{}).(func(done, total int))
	if len(wanted) == 0 {
		return
	}
	if report != nil {
		report(0, len(wanted))
	}
	// The order of the folders does not depend on which fetch ends first.
	keys := slices.SortedFunc(maps.Keys(wanted), func(a, b repository) int {
		return strings.Compare(a.kind+"\x00"+a.address+"\x00"+a.ref+"\x00"+a.sha,
			b.kind+"\x00"+b.address+"\x00"+b.ref+"\x00"+b.sha)
	})
	results := make([]clone, len(keys))
	slots := make(chan struct{}, parallelFetches)
	var all sync.WaitGroup
	var lock sync.Mutex
	done := 0
	for i, key := range keys {
		results[i].dir = filepath.Join(r.dir, fmt.Sprintf("repo-%d", len(r.clones)+i+1))
		origin := wanted[key]
		slots <- struct{}{}
		all.Go(func() {
			defer func() { <-slots }()
			found := &results[i]
			found.address, found.commit, found.err = fetchEntry(ctx, found.dir, &origin, local)
			if report != nil {
				lock.Lock()
				defer lock.Unlock()
				done++
				report(done, len(keys))
			}
		})
	}
	all.Wait()
	for i, key := range keys {
		r.clones[key] = results[i]
	}
}

// sshLock lets one SSH connection at a time ask for a passphrase, so that two questions cannot mix in the terminal.
var sshLock sync.Mutex

// limitedFetch is fetchCommit with a time limit, so that one slow server does not hold the others for ever.
func limitedFetch(ctx context.Context, dir, address, ref, sha string) (string, error) {
	if !strings.HasPrefix(address, "/") && !strings.HasPrefix(address, "https://") {
		sshLock.Lock()
		defer sshLock.Unlock()
	}
	limited, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	commit, err := fetchCommit(limited, dir, address, ref, sha)
	if err != nil && errors.Is(limited.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		err = fmt.Errorf("%q did not answer in %s, so it counts as not reachable", address, fetchLimit)
	}
	return commit, err
}
