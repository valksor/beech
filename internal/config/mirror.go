package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Mirror turns on a mirrored home. It has the real home, and of its ".claude" only the named items.
type Mirror struct {
	Link []string `json:"link,omitzero"`
}

// refusedNames are the items of ".claude" that are those of Beech, or hold a login.
var refusedNames = []string{"plugins", "settings.json", ".credentials.json"}

// CheckMirrorName refuses what is not one item of ".claude" that a mirrored home can link.
func CheckMirrorName(name string) error {
	switch {
	case name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00\n"):
		return fmt.Errorf("%q is not the name of one item of \".claude\"", name)
	// Some file systems ignore letter case.
	case slices.ContainsFunc(refusedNames, func(refused string) bool { return strings.EqualFold(name, refused) }):
		return fmt.Errorf("%q cannot be linked into a mirrored home", name)
	}
	return nil
}

func (m Mirror) check(key string) error {
	for _, name := range m.Link {
		if err := CheckMirrorName(name); err != nil {
			return fmt.Errorf("%q: %w", key+".link", err)
		}
	}
	return nil
}

func checkMirrors(key string, mirrors map[string]Mirror) error {
	for _, text := range slices.Sorted(maps.Keys(mirrors)) {
		if ref, err := ParseRef(text); err != nil || ref.Own() || ref.Kind != "" {
			return fmt.Errorf("%q: %q is not <package>@<marketplace>", key, text)
		}
		if err := mirrors[text].check(key + "." + text); err != nil {
			return err
		}
	}
	return nil
}
