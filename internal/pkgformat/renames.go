package pkgformat

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"slices"
)

// readRenames reads the former names of packages. A name without a new one belongs to a package that is gone.
func readRenames(raw jsontext.Value) (map[string]string, error) {
	var given map[string]*string
	if err := json.Unmarshal(raw, &given); err != nil {
		return nil, err
	}
	result := map[string]string{}
	for old, name := range given {
		if !ValidName(old) || name != nil && !ValidName(*name) {
			return nil, fmt.Errorf("%q has no valid name", old)
		}
		if result[old] = ""; name != nil {
			result[old] = *name
		}
	}
	return result, nil
}

// Renamed is the name that a package of a former name has now. ok is false when the marketplace still has a package of
// the old name, or none of the new one.
func (m Marketplace) Renamed(old string) (name string, ok bool) {
	has := func(name string) bool {
		return slices.ContainsFunc(m.Packages, func(p Package) bool { return p.Name == name })
	}
	if has(old) {
		return "", false
	}
	// A chain cannot be longer than the map, so a circle ends too.
	name = old
	for range m.Renames {
		next, known := m.Renames[name]
		if !known || next == "" {
			return "", false
		}
		if name = next; has(name) {
			return name, true
		}
	}
	return "", false
}
