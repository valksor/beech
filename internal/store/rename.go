package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

// MoveData gives the data folder and the private folder of the sandbox to the new name of a package. It does nothing
// for a folder that has moved, so that a second run finishes a stopped one.
func (s Store) MoveData(ctx context.Context, market, from, to string) (err error) {
	for _, name := range []string{market, from, to} {
		if !pkgformat.ValidName(name) {
			return fmt.Errorf("%q is not a name", name)
		}
	}
	unlock, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	folders := slices.DeleteFunc([][2]string{
		{s.DataDir(market, from), s.DataDir(market, to)},
		{SandboxDir(s.dir, market, from), SandboxDir(s.dir, market, to)},
	}, func(folder [2]string) bool {
		_, err := os.Lstat(folder[0])
		return errors.Is(err, fs.ErrNotExist)
	})
	// Before the first move, so that a folder with data keeps both where they are.
	for _, folder := range folders {
		// Only an empty folder goes away here, because the new package could have started already.
		if err := os.Remove(folder[1]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s has data already: move or remove one of the two folders: %w", folder[1], err)
		}
	}
	for _, folder := range folders {
		if err := os.Rename(folder[0], folder[1]); err != nil {
			return fmt.Errorf("move the data of the package: %w", err)
		}
	}
	return nil
}

// KeptServers are the public names of servers, also those of servers that are gone.
func (s Store) KeptServers() (map[string]ServerName, error) {
	current, err := s.state()
	return current.Servers, err
}

// MovedServers are the public names in kept that go from the servers of a package to those with the same declared names
// that its new name has in content. source is the address of the marketplace.
func MovedServers(
	kept map[string]ServerName, from, to, source string, content pkgformat.Marketplace,
) map[string]ServerName {
	names := map[ServerName]string{}
	for name, server := range kept {
		names[server] = name
	}
	moved := map[string]ServerName{}
	for _, server := range ServersOf(content.Name, source, content) {
		declared, ok := strings.CutPrefix(server.Server, ServerRef(to, content.Name, ""))
		if !ok {
			continue
		}
		if name, had := names[ServerName{ServerRef(from, content.Name, declared), source}]; had {
			moved[name] = server
		}
	}
	return moved
}

// RenameServers writes MovedServers, because agents and clients know a tool by the public name of its server. active is
// the snapshot with the new name.
func (s Store) RenameServers(ctx context.Context, from, to string, active Snapshot, seen Source) (err error) {
	unlock, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	current, err := s.unchanged(active.Marketplace.Name, seen)
	if err != nil {
		return err
	}
	moved := MovedServers(current.Servers, from, to, seen.Address, active.Marketplace)
	if len(moved) == 0 {
		return nil
	}
	for name, server := range moved {
		// The new server got a name of its own when its snapshot became active.
		maps.DeleteFunc(current.Servers, func(_ string, other ServerName) bool { return other == server })
		current.Servers[name] = server
	}
	return WriteJSON(s.stateFile(), current)
}
