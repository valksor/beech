package store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// maxUnchosen is how many other repositories are all read, when a source has no choice.
const maxUnchosen = 10

// selection says which packages of other repositories a candidate reads. A repository of the marketplace is always read.
type selection struct {
	// chosen is nil without a choice.
	chosen []string
	// read are those that the active snapshot read. They stay when there are too many repositories and no choice.
	read []string
	// add and remove change the choice.
	add, remove []string
}

// renamed is the selection with the new names that a marketplace gives to its packages.
func (s selection) renamed(name func(string) (string, bool)) selection {
	list := func(names []string) []string {
		if names == nil {
			return nil
		}
		result := []string{}
		for _, old := range names {
			if next, ok := name(old); ok {
				old = next
			}
			if !slices.Contains(result, old) {
				result = append(result, old)
			}
		}
		return result
	}
	s.chosen, s.read = list(s.chosen), list(s.read)
	return s
}

// apply gives the names that are read, out of those that entries name other repositories with, and the choice that
// state.json gets. many says that there are too many repositories to read all of them.
func (s selection) apply(named []string, many, added bool) (read map[string]bool, chosen []string) {
	base := s.chosen
	switch {
	case base != nil:
	case !many:
		base = named
	default:
		base = s.read
	}
	read = map[string]bool{}
	for _, name := range base {
		read[name] = true
	}
	// A package of the marketplace's own repository is always read, so it is not part of a choice.
	for _, name := range s.add {
		if slices.Contains(named, name) {
			read[name] = true
		}
	}
	for _, name := range s.remove {
		delete(read, name)
	}
	result := slices.Sorted(maps.Keys(read))
	changed := !slices.Equal(result, slices.Sorted(slices.Values(base)))
	// A new source with too many repositories has the choice of none, so that no new entry is read by itself.
	if s.chosen != nil || changed || added && many {
		chosen = append([]string{}, result...)
	}
	return read, chosen
}

// readBefore are the packages of other repositories that a snapshot read, also without success.
func readBefore(snapshot Snapshot) []string {
	var names []string
	for _, pkg := range snapshot.Marketplace.Packages {
		if pkg.Origin != nil && !pkg.NotChosen {
			names = append(names, pkg.Name)
		}
	}
	return names
}

// PrepareChoice is PrepareUpdate with another choice of packages.
func (s Store) PrepareChoice(ctx context.Context, name string, add, remove []string) (*Candidate, error) {
	for _, pkg := range add {
		if slices.Contains(remove, pkg) {
			return nil, fmt.Errorf("%q cannot be added and removed at the same time", pkg)
		}
	}
	return s.prepareSource(ctx, name, selection{add: add, remove: remove}, false)
}

// NotChosen are the packages of a snapshot that were not read.
func (s Snapshot) NotChosen() []string {
	var names []string
	for _, pkg := range s.Marketplace.Packages {
		if pkg.NotChosen {
			names = append(names, pkg.Name)
		}
	}
	return names
}

// CheckNames refuses a name of a choice that no package of the snapshot has. kept are names that the choice has.
func (s Snapshot) CheckNames(names, kept []string) error {
	var all []string
	for _, pkg := range s.Marketplace.Packages {
		all = append(all, pkg.Name)
	}
	var failed []error
	for _, name := range names {
		if slices.Contains(all, name) || slices.Contains(kept, name) {
			continue
		}
		text := fmt.Sprintf("the marketplace %s has no package %q", s.Marketplace.Name, name)
		if close := closeNames(name, all); len(close) > 0 {
			text += ". Close names: " + strings.Join(close, ", ")
		}
		failed = append(failed, errors.New(text))
	}
	return errors.Join(failed...)
}

// closeNames are at most 5 names that have the given one in them, are in it, or differ in few letters.
func closeNames(given string, all []string) []string {
	given = strings.ToLower(given)
	type found struct {
		name     string
		distance int
	}
	var near []found
	for _, name := range all {
		lower := strings.ToLower(name)
		distance := editDistance(given, lower)
		within := len(given) >= 3 && len(lower) >= 3 && (strings.Contains(lower, given) || strings.Contains(given, lower))
		if within || distance <= max(2, len(given)/4) {
			near = append(near, found{name, distance})
		}
	}
	slices.SortStableFunc(near, func(a, b found) int { return a.distance - b.distance })
	var result []string
	for _, one := range near[:min(5, len(near))] {
		result = append(result, one.name)
	}
	return result
}

// editDistance counts the letters to add, remove or change.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			changed := diagonal
			if a[i] != b[j] {
				changed++
			}
			diagonal = row[j+1]
			row[j+1] = min(changed, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}
