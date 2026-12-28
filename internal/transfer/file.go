// Package transfer is the file that carries the choices of a person to another computer: its form, its paths and how
// it compares with what is here.
package transfer

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

const (
	version = 1
	// maxSize is the most that a file can have.
	maxSize = 10 << 20
)

// File is what one computer gives another. Its paths below the home folder start with "~/".
type File struct {
	Version int               `json:"version"`
	Sources map[string]Source `json:"sources,omitzero"`
	Rules   []Rule            `json:"rules,omitzero"`

	Roles      map[string]config.Role    `json:"roles,omitzero"`
	Projects   []config.Project          `json:"projects,omitzero"`
	Grants     map[string]config.Grant   `json:"grants,omitzero"`
	OwnServers map[string]jsontext.Value `json:"own_servers,omitzero"`
	Programs   map[string]config.Program `json:"programs,omitzero"`
	Options    map[string]config.Options `json:"options,omitzero"`
	// ReadOnly are the approved read-only marks, by the reference of the server.
	ReadOnly map[string]config.Server `json:"read_only,omitzero"`
	// Runtimes are the minimum versions of the runtimes, which can be empty, by name.
	Runtimes map[string]string `json:"runtimes,omitzero"`
}

// Source is one added marketplace with what its snapshot is made of.
type Source struct {
	Address string         `json:"source"`
	Ref     string         `json:"ref,omitempty"`
	Commits []store.Commit `json:"commits"`
	Digest  string         `json:"digest"`
	Chosen  []string       `json:"chosen,omitzero"`
	Follow  bool           `json:"follow,omitzero"`
}

// Rule is a rule without the values of "env", of which the file has only the names.
type Rule struct {
	config.Rule
	EnvNames []string `json:"env_names,omitzero"`
}

var (
	commitForm = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	digestForm = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Read reads a file of an export, and refuses all that it cannot apply as it is.
func Read(name string) (_ File, err error) {
	info, err := os.Stat(name)
	if err != nil {
		return File{}, fmt.Errorf("read the file: %w", err)
	}
	// Opening a pipe would wait for a writer.
	if !info.Mode().IsRegular() {
		return File{}, fmt.Errorf("%s is not a file", name)
	}
	opened, err := os.Open(name)
	if err != nil {
		return File{}, fmt.Errorf("read the file: %w", err)
	}
	defer func() { err = errors.Join(err, opened.Close()) }()
	data, err := io.ReadAll(io.LimitReader(opened, maxSize+1))
	if err != nil {
		return File{}, fmt.Errorf("read %s: %w", name, err)
	}
	if len(data) > maxSize {
		return File{}, fmt.Errorf("%s is larger than %d MB", name, maxSize>>20)
	}
	var file File
	if err := store.DecodeJSON(name, data, &file); err != nil {
		return File{}, err
	}
	if err := file.check(); err != nil {
		return File{}, fmt.Errorf("%s: %w", name, err)
	}
	return file, nil
}

func (f File) check() error {
	if f.Version != version {
		return fmt.Errorf("\"version\" is %d, and this Beech reads %d", f.Version, version)
	}
	if err := f.checkSources(); err != nil {
		return err
	}
	if err := f.checkPaths(); err != nil {
		return err
	}
	for _, rule := range f.Rules {
		key := "rules." + rule.Name
		if len(rule.Env) > 0 {
			return fmt.Errorf("%q: a file has only the names of \"env\", in \"env_names\"", key)
		}
		if len(rule.EnvNames) != len(slices.Compact(slices.Sorted(slices.Values(rule.EnvNames)))) {
			return fmt.Errorf("%q: \"env_names\" has a name twice", key)
		}
	}
	if err := f.asConfig().Validate(); err != nil {
		return err
	}
	if err := f.checkOwnServers(); err != nil {
		return err
	}
	return f.checkBound()
}

// asConfig is the configuration that the file would be alone, so that the checks of config.json apply to it.
func (f File) asConfig() config.Config {
	local := f.local(homeFolder())
	result := config.Config{
		Version: 1, Roles: f.Roles, Projects: local.Projects, Grants: local.Grants, OwnServers: local.OwnServers,
		Programs: local.Programs, Options: local.Options, Servers: local.ReadOnly, Runtimes: map[string]config.Runtime{},
	}
	for _, rule := range local.Rules {
		plain := rule.Rule
		plain.Env = map[string]string{}
		for _, name := range rule.EnvNames {
			plain.Env[name] = ""
		}
		result.Rules = append(result.Rules, plain)
	}
	// A file has no path of a runtime, so these two stand in for the checks of the name and the version.
	for name, minimum := range f.Runtimes {
		version := minimum
		if version == "" {
			version = "0"
		}
		result.Runtimes[name] = config.Runtime{Path: "/", Version: version, Minimum: minimum}
	}
	return result
}

func (f File) checkSources() error {
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(f.Sources)) {
		key, source := "sources."+name, f.Sources[name]
		if !pkgformat.ValidName(name) || seen[strings.ToLower(name)] {
			return fmt.Errorf("%q: not a valid or unique marketplace name", key)
		}
		seen[strings.ToLower(name)] = true
		address := source.Address
		if strings.HasPrefix(address, "~/") {
			address = "/"
		}
		if err := store.CheckSource(address, source.Ref); err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
		if !digestForm.MatchString(source.Digest) {
			return fmt.Errorf("%q: not a digest", key+".digest")
		}
		if err := checkCommits(source.Commits); err != nil {
			return fmt.Errorf("%q: %w", key+".commits", err)
		}
		if slices.ContainsFunc(source.Chosen, func(pkg string) bool { return !pkgformat.ValidName(pkg) }) {
			return fmt.Errorf("%q: not a package name", key+".chosen")
		}
	}
	return nil
}

func checkCommits(commits []store.Commit) error {
	seen := map[string]bool{}
	for _, commit := range commits {
		if commit.Bundle {
			if !digestForm.MatchString(commit.Commit) || !pkgformat.ValidName(commit.Package) || commit.Source == "" {
				return fmt.Errorf("the MCP bundle %q of %q is not valid", commit.Source, commit.Package)
			}
			continue
		}
		switch {
		case !commitForm.MatchString(commit.Commit):
			return fmt.Errorf("%q is not a commit", commit.Commit)
		case commit.Package != "" && !pkgformat.ValidName(commit.Package):
			return fmt.Errorf("%q is not a package name", commit.Package)
		case seen[commit.Package]:
			return fmt.Errorf("there are two commits of %q", commit.Package)
		}
		seen[commit.Package] = true
	}
	if !seen[""] {
		return errors.New("the commit of the source is missing")
	}
	return nil
}

// A declaration with another content could not be checked by the person at the preview, so all of it must be read.
func (f File) checkOwnServers() error {
	local := f.local(homeFolder())
	for _, name := range slices.Sorted(maps.Keys(local.OwnServers)) {
		definition, err := servers.ReadOwn(catalog.OwnComponent(name, local.OwnServers[name]))
		if err != nil {
			return err
		}
		if len(definition.Unread) > 0 {
			return fmt.Errorf("the server %q has keys that Beech does not read: %s", name,
				strings.Join(definition.Unread, ", "))
		}
	}
	return nil
}

// checkBound refuses an approval for a source that is not the one of the file.
func (f File) checkBound() error {
	of := func(what, reference, source string) error {
		ref, err := config.ParseRef(reference)
		if err != nil {
			return fmt.Errorf("%q: %w", what, err)
		}
		if found, ok := f.Sources[ref.Marketplace]; !ok || found.Address != source {
			return fmt.Errorf("%q: the file has no marketplace %q with the source %q", what, ref.Marketplace, source)
		}
		return nil
	}
	var failed []error
	for key, grant := range f.Grants {
		failed = append(failed, of("grants."+key, key, grant.Source))
	}
	for key, options := range f.Options {
		failed = append(failed, of("options."+key, key, options.Source))
	}
	for name, program := range f.Programs {
		failed = append(failed, of("programs."+name, program.Package, program.Source))
	}
	for key, marks := range f.ReadOnly {
		ref, err := config.ParseRef(key)
		switch {
		case err != nil:
			failed = append(failed, fmt.Errorf("read_only: %w", err))
		case !ref.Own():
			failed = append(failed, of("read_only."+key, key, marks.Source))
		case f.OwnServers[ref.Name] == nil:
			failed = append(failed, fmt.Errorf("%q: the file has no server %q", "read_only."+key, ref.Name))
		}
	}
	return errors.Join(failed...)
}

// Encode is the file as it is written.
func (f File) Encode() ([]byte, error) {
	data, err := json.Marshal(f, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return nil, fmt.Errorf("encode the file: %w", err)
	}
	return append(data, '\n'), nil
}
