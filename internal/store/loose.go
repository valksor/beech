package store

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

// Naming gives the name of a source that has no marketplace file. proposal is that of its repository.
type Naming func(proposal string) (string, error)

var badInName = regexp.MustCompile(`[^A-Za-z0-9._+-]+`)

// proposedName is the last part of the address, as far as it can be a name.
func proposedName(address string) string {
	// The scp form has a ":" before its path.
	last := path.Base(strings.TrimRight(strings.ReplaceAll(address, ":", "/"), "/"))
	name := strings.Trim(badInName.ReplaceAllString(strings.TrimSuffix(last, ".git"), "-"), "-")
	if !pkgformat.ValidName(name) {
		return "skills"
	}
	return name
}

// keptName is the name of an added source that had no marketplace file. Another source cannot lose its own.
func (s Store) keptName(name string, seen Source) Naming {
	return func(string) (string, error) {
		old, err := s.Snapshot(name, seen)
		if err != nil {
			return "", fmt.Errorf("read the active snapshot: %w", err)
		}
		if !old.Marketplace.Loose {
			return "", errors.New("the new commit has no marketplace file and no package manifest: nothing changed")
		}
		return name, nil
	}
}

// parse reads the marketplace of a stored tree. Only a folder without a manifest asks for a name.
func parse(
	dir string, fetch pkgformat.Fetch, local pkgformat.Local, name func() (string, error),
) (pkgformat.Marketplace, error) {
	market, err := pkgformat.ParseCopied(dir, fetch, local)
	if !errors.Is(err, pkgformat.ErrLoose) {
		return market, err
	}
	chosen, err := name()
	if err != nil {
		return market, err
	}
	return pkgformat.ParseLoose(dir, chosen)
}
