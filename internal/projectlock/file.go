// Package projectlock captures and restores a portable directory setup.
package projectlock

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
)

const (
	Version = 1
	MaxSize = 10 << 20
)

var (
	errInvalid = errors.New("invalid or unsupported project lock")
	digestForm = regexp.MustCompile(`^[0-9a-f]{64}$`)
	commitForm = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	refForm    = regexp.MustCompile(`^[0-9A-Za-z._/-]*$`)
)

type File struct {
	Version int                        `json:"version"`
	Sources map[string]Source          `json:"sources"`
	Rules   []Rule                     `json:"rules"`
	Roles   map[string]Role            `json:"roles"`
	Grants  map[string]Grant           `json:"grants"`
	Marks   map[string][]string        `json:"read_only_tools,omitempty"`
	Views   map[string]map[string]View `json:"views"`
}

type Source struct {
	Origin   string                 `json:"origin,omitempty"`
	Local    string                 `json:"local,omitempty"`
	Ref      string                 `json:"ref,omitempty"`
	Digest   string                 `json:"digest"`
	Support  int                    `json:"support"`
	Commits  []Pin                  `json:"commits"`
	Chosen   []string               `json:"chosen"`
	Fetch    []store.Destination    `json:"fetch,omitempty"`
	Archives []store.ArchiveVersion `json:"archives,omitempty"`
}

type Pin struct {
	Origin  string `json:"origin,omitempty"`
	Commit  string `json:"commit"`
	Package string `json:"package,omitempty"`
	Bundle  bool   `json:"bundle,omitempty"`
}

type Rule struct {
	Name      string     `json:"name"`
	Directory string     `json:"directory"`
	Packages  []string   `json:"packages,omitempty"`
	Items     []string   `json:"items,omitempty"`
	Off       []string   `json:"off,omitempty"`
	Sandbox   []string   `json:"sandbox,omitempty"`
	Required  []Required `json:"required,omitempty"`
}

type Required struct {
	Hook     string   `json:"hook"`
	Events   []Event  `json:"events"`
	Programs []string `json:"programs,omitempty"`
	Explicit bool     `json:"explicit,omitempty"`
}

type Event struct {
	Name    string `json:"name"`
	Matcher string `json:"matcher,omitempty"`
}

type Role struct {
	All      bool     `json:"all"`
	Packages []string `json:"packages,omitempty"`
	Items    []string `json:"items,omitempty"`
	Write    bool     `json:"write"`
}

type Grant struct {
	Git           bool     `json:"git,omitempty"`
	Read          []string `json:"read,omitempty"`
	Write         []string `json:"write,omitempty"`
	Programs      []string `json:"programs,omitempty"`
	Network       []string `json:"network,omitempty"`
	AllNetwork    bool     `json:"all_network,omitempty"`
	Decide        bool     `json:"decide,omitempty"`
	HereDocuments bool     `json:"here_documents,omitempty"`
}

type View struct {
	Packages []string `json:"packages,omitempty"`
	Items    []string `json:"items,omitempty"`
	Hooks    []string `json:"hooks,omitempty"`
	Servers  []string `json:"servers,omitempty"`
	Confined []string `json:"confined,omitempty"`
	Write    bool     `json:"write"`
}

// Decode rejects unknown and duplicate members without quoting their input.
func Decode(data []byte) (File, error) {
	var lock File
	if len(data) == 0 || len(data) > MaxSize || json.Unmarshal(data, &lock, json.RejectUnknownMembers(true)) != nil {
		return File{}, errInvalid
	}
	return lock, lock.Validate()
}

func (f File) Encode() ([]byte, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	// A null selection uses the marketplace defaults. An empty array selects no remote packages.
	data, err := json.Marshal(f, json.Deterministic(true), json.FormatNilSliceAsNull(true), jsontext.WithIndent("  "))
	if err != nil || len(data) > MaxSize {
		return nil, errInvalid
	}
	return append(data, '\n'), nil
}

func relative(name string) bool {
	return fs.ValidPath(name) && !strings.HasPrefix(name, "~") && !strings.ContainsAny(name, "\\:$") &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

func validOrigin(origin, transport string) bool {
	return strings.HasPrefix(origin, "https://") && (store.Destination{Address: origin, Transport: transport}).Validate() == nil
}

func references(values []string, items bool) bool {
	seen := map[string]bool{}
	for _, value := range values {
		ref, err := config.ParseRef(value)
		if err != nil || ref.Own() || ref.Kind == config.KindProgram || !items && ref.Kind != "" || seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

func validSource(name string, source Source) bool {
	switch {
	case !pkgformat.ValidName(name), !digestForm.MatchString(source.Digest), source.Support < 0:
		return false
	case (source.Local == "") == (source.Origin == ""):
		return false
	case source.Local != "" && source.Local != name, source.Origin != "" && !validOrigin(source.Origin, store.GitDestination):
		return false
	case !refForm.MatchString(source.Ref), source.Ref != "" && store.CheckSource("/", source.Ref) != nil:
		return false
	}
	seen := map[string]bool{}
	root := false
	for _, pin := range source.Commits {
		switch {
		case !commitForm.MatchString(pin.Commit), pin.Bundle && !digestForm.MatchString(pin.Commit):
			return false
		case pin.Package == "":
			if root || pin.Origin != "" || pin.Bundle {
				return false
			}
			root = true
		case !pkgformat.ValidName(pin.Package):
			return false
		case pin.Bundle:
			if !validOrigin(pin.Origin, store.DownloadDestination) && !relative(pin.Origin) {
				return false
			}
		case !validOrigin(pin.Origin, store.GitDestination):
			return false
		}
		key := pin.Package
		if pin.Bundle {
			key += "/" + pin.Origin
		}
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	return root && allNames(source.Chosen) && !slices.ContainsFunc(source.Fetch, func(d store.Destination) bool {
		return !validOrigin(d.Address, d.Transport)
	}) && !slices.ContainsFunc(source.Archives, func(archive store.ArchiveVersion) bool {
		return archive.Validate() != nil || !slices.Contains(source.Fetch, store.Destination{
			Address: archive.Address, Transport: store.DownloadDestination})
	})
}

func allNames(names []string) bool {
	for _, name := range names {
		if !pkgformat.ValidName(name) {
			return false
		}
	}
	return true
}

// Validate checks the schema independently of the files and paths of this computer.
func (f File) Validate() error {
	if f.Version != Version || f.Sources == nil || f.Roles == nil || f.Grants == nil || f.Views == nil || f.Rules == nil {
		return errInvalid
	}
	if _, ok := f.Roles["default"]; !ok {
		return errInvalid
	}
	seen := map[string]bool{}
	for name, source := range f.Sources {
		key := strings.ToLower(name)
		if !validSource(name, source) || seen[key] {
			return errInvalid
		}
		seen[key] = true
	}
	clear(seen)
	for _, rule := range f.Rules {
		if _, ok := f.Views[rule.Directory]; !ok || seen[rule.Name] || !validRule(rule) {
			return errInvalid
		}
		seen[rule.Name] = true
	}
	for name, role := range f.Roles {
		if !pkgformat.ValidName(name) || !references(role.Packages, false) || !references(role.Items, true) {
			return errInvalid
		}
	}
	for key, grant := range f.Grants {
		if !references([]string{key}, false) || !validGrant(grant) {
			return errInvalid
		}
	}
	for key, marks := range f.Marks {
		ref, err := config.ParseRef(key)
		if err != nil || ref.Own() || ref.Kind != config.KindServer || !allNames(marks) {
			return errInvalid
		}
	}
	for dir, views := range f.Views {
		if !relative(dir) || len(views) != len(f.Roles) {
			return errInvalid
		}
		for role, view := range views {
			if _, ok := f.Roles[role]; !ok || !references(view.Packages, false) ||
				!references(view.Items, true) || !references(view.Hooks, true) || !references(view.Servers, true) ||
				!references(view.Confined, false) || slices.ContainsFunc(view.Confined, func(key string) bool {
				return !slices.Contains(view.Packages, key)
			}) {
				return errInvalid
			}
		}
	}
	if _, ok := f.Views["."]; !ok {
		return errInvalid
	}
	return nil
}

func validRule(rule Rule) bool {
	if !pkgformat.ValidName(rule.Name) || !relative(rule.Directory) ||
		!references(rule.Packages, false) || !references(rule.Items, true) || !references(rule.Off, true) {
		return false
	}
	for _, name := range rule.Sandbox {
		if name != "*" && !references([]string{name}, false) {
			return false
		}
	}
	for _, required := range rule.Required {
		ref, err := config.ParseRef(required.Hook)
		if err != nil || ref.Kind != config.KindHook || !allNames(required.Programs) || len(required.Events) == 0 {
			return false
		}
		for _, event := range required.Events {
			if !pkgformat.ValidName(event.Name) ||
				event.Matcher != "" && event.Matcher != "*" && !pkgformat.ValidName(event.Matcher) {
				return false
			}
		}
	}
	return true
}

func validGrant(grant Grant) bool {
	if !allNames(grant.Programs) || grant.AllNetwork && len(grant.Network) != 0 ||
		slices.ContainsFunc(slices.Concat(grant.Read, grant.Write), func(name string) bool { return !relative(name) }) {
		return false
	}
	for _, origin := range grant.Network {
		if _, err := config.ParseOrigin(origin); err != nil {
			return false
		}
	}
	return true
}

// ResolvePath rejects paths that leave the selected project, including through a symlink.
func ResolvePath(root, name string) (string, error) {
	if !relative(name) {
		return "", errInvalid
	}
	target, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		return "", fmt.Errorf("%w: a project-relative path cannot be resolved", errInvalid)
	}
	if _, ok := relativeTo(root, target); !ok {
		return "", fmt.Errorf("%w: a project-relative path leaves the selected root", errInvalid)
	}
	return target, nil
}

func relativeTo(root, target string) (string, bool) {
	rel, err := filepath.Rel(root, target)
	if err != nil || !relative(filepath.ToSlash(rel)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func Root(dir string) (string, error) {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", errors.New("cannot resolve the selected project directory")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", errors.New("the selected project is not a directory")
	}
	return resolved, nil
}
