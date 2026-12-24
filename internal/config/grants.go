package config

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// EachPackage in "sandbox" of a rule means all packages that the rule turns on.
const EachPackage = "*"

const allNetwork = "all"

// Grant is what a person approved for the sandboxed programs of one package, beyond what is always open.
type Grant struct {
	// Source is the address of the marketplace. Another source with the same name gets nothing of this.
	Source   string   `json:"source,omitzero"`
	Git      bool     `json:"git,omitzero"`
	Read     []string `json:"read,omitzero"`
	Write    []string `json:"write,omitzero"`
	Programs []string `json:"programs,omitzero"`
	Network  Network  `json:"network,omitzero"`
	Decide   bool     `json:"decide,omitzero"`
	// HereDocuments opens the files of the shell of macOS for here-documents in /tmp.
	HereDocuments bool `json:"here_documents,omitzero"`
}

// Network is "all", or a list of origins.
type Network struct {
	All     bool
	Origins []string
}

// MarshalJSON writes "all" or the list.
func (n Network) MarshalJSON() ([]byte, error) {
	if n.All {
		return json.Marshal(allNetwork)
	}
	return json.Marshal(n.Origins)
}

// UnmarshalJSON refuses all but "all" and a list of texts.
func (n *Network) UnmarshalJSON(data []byte) error {
	var text string
	if json.Unmarshal(data, &text) == nil && text == allNetwork {
		*n = Network{All: true}
		return nil
	}
	var origins []string
	if len(data) == 0 || data[0] != '[' || json.Unmarshal(data, &origins) != nil {
		return fmt.Errorf("\"network\" is %q or a list of origins", allNetwork)
	}
	*n = Network{Origins: origins}
	return nil
}

// ParseNetwork reads the values of the flag that names the network.
func ParseNetwork(values []string) (Network, error) {
	switch {
	case !slices.Contains(values, allNetwork):
		return Network{Origins: values}, nil
	case len(values) > 1:
		return Network{}, errors.New("--network takes \"all\", or origins, and not both")
	}
	return Network{All: true}, nil
}

// CheckGrantPath checks how a granted path is written. What it names is checked when a program starts.
func CheckGrantPath(path string) error {
	switch {
	case strings.ContainsFunc(path, unicode.IsControl):
		return fmt.Errorf("the path %q has a control character", path)
	case filepath.IsAbs(path), strings.HasPrefix(path, "~/"), strings.HasPrefix(path, "./"):
		return nil
	}
	return fmt.Errorf("the path %q is not absolute and does not start with \"~/\" or \"./\"", path)
}

func checkGrants(grants map[string]Grant) error {
	for _, key := range slices.Sorted(maps.Keys(grants)) {
		at, grant := "grants."+key, grants[key]
		if ref, err := ParseRef(key); err != nil || ref.Own() || ref.Kind != "" {
			return fmt.Errorf("%q: %q is not <package>@<marketplace>", at, key)
		}
		if grant.Source == "" {
			return fmt.Errorf("%q is missing", at+".source")
		}
		if err := CheckGrant(at, grant); err != nil {
			return err
		}
	}
	return nil
}

// CheckGrant checks how the paths, programs and origins of a grant are written. at names it in an error.
func CheckGrant(at string, grant Grant) error {
	for _, path := range slices.Concat(grant.Read, grant.Write) {
		if err := CheckGrantPath(path); err != nil {
			return fmt.Errorf("%q: %w", at, err)
		}
	}
	for _, program := range grant.Programs {
		if program == "" || strings.ContainsRune(program, '/') {
			return fmt.Errorf("%q: %q is not the name of a program", at+".programs", program)
		}
	}
	for _, origin := range grant.Network.Origins {
		if _, err := ParseOrigin(origin); err != nil {
			return fmt.Errorf("%q: %w", at+".network", err)
		}
	}
	return nil
}

// Flags are the grant as the flags that give it, and empty for one that gives nothing.
func (g Grant) Flags() string {
	var parts []string
	add := func(flag string, values ...string) {
		for _, value := range values {
			parts = append(parts, flag+" "+value)
		}
	}
	if g.Git {
		parts = append(parts, "--git")
	}
	add("--read", g.Read...)
	add("--write", g.Write...)
	add("--program", g.Programs...)
	add("--network", g.Network.Origins...)
	if g.Network.All {
		add("--network", allNetwork)
	}
	if g.Decide {
		parts = append(parts, "--decide")
	}
	if g.HereDocuments {
		parts = append(parts, "--here-documents")
	}
	return strings.Join(parts, " ")
}

func checkSandbox(key string, packages []string) error {
	if slices.Contains(packages, EachPackage) {
		if len(packages) > 1 {
			return fmt.Errorf("%q: %q stands alone", key, EachPackage)
		}
		return nil
	}
	return checkRefs(key, packages, false, true)
}
