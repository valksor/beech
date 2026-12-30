package projectlock

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
)

// State is the local config and sources as they were when this operation started.
type State struct {
	Home    store.Store
	Config  config.Config
	Before  []byte
	Sources map[string]store.Source
	Names   map[string]store.ServerName
	Staged  map[string]store.Snapshot
}

func Read(home store.Store) (State, error) {
	setup := config.ReadSetup(home)
	if setup.Err != nil {
		return State{}, errors.New("cannot read the current Beech configuration")
	}
	if setup.SourceErr != nil {
		return State{}, errors.New("cannot read the installed Beech source records")
	}
	return State{Home: home, Config: setup.Config, Before: setup.Bytes, Sources: setup.Sources, Names: setup.Names}, nil
}

func (s State) snapshot(market string) (store.Snapshot, error) {
	if staged, ok := s.Staged[market]; ok {
		return staged, nil
	}
	source, found := s.Sources[market]
	if !found {
		return store.Snapshot{}, fmt.Errorf("a project source is missing: %s", market)
	}
	snapshot, err := s.Home.CheckSnapshot(market, source)
	switch {
	case errors.Is(err, store.ErrSnapshotApprovalMissing):
		return store.Snapshot{}, fmt.Errorf("%s has no separate approval record; review it with beech source update %s", market, market)
	case err != nil:
		return store.Snapshot{}, fmt.Errorf("%s failed installed snapshot verification; review it with beech source update %s", market, market)
	}
	return snapshot, nil
}

// Capture locks only the rules rooted in the selected directory and their source dependencies.
func Capture(state State, root string, covered []string) (File, error) {
	rules, dirs, err := scopedRules(state.Config, root)
	if err != nil {
		return File{}, err
	}
	packages, snapshots, err := scopePackages(state, rules)
	if err != nil {
		return File{}, err
	}
	result := File{Version: Version, Rules: rules, Sources: map[string]Source{}, Views: map[string]map[string]View{},
		Roles: portableRoles(state.Config, packages, covered), Grants: map[string]Grant{}, Marks: map[string][]string{}}
	sources := map[string]store.Source{}
	for name, snapshot := range snapshots {
		source := state.Sources[name]
		if source.Follow {
			return File{}, fmt.Errorf("turn off following before locking the source %s", name)
		}
		locked, err := portableSource(name, source, snapshot)
		if err != nil {
			return File{}, err
		}
		sources[name], result.Sources[name] = source, locked
	}
	for _, key := range slices.Sorted(maps.Keys(packages)) {
		_, market, _ := strings.Cut(key, "@")
		address := sources[market].Address
		if len(state.Config.OptionsOf(key, address)) != 0 {
			return File{}, errors.New("a package has option values outside the project lock format")
		}
		if grant, ok := state.Config.Grants[key]; ok && grant.Source == address {
			locked, err := portableGrant(root, grant)
			if err != nil {
				return File{}, err
			}
			result.Grants[key] = locked
		}
	}
	for key, approved := range state.Config.Servers {
		ref, err := config.ParseRef(key)
		if err == nil && packages[ref.PackageRef()] && approved.Source == sources[ref.Marketplace].Address {
			result.Marks[key] = approved.ReadOnly
		}
	}
	catalogFiles := catalog.Files{Home: state.Home, Config: state.Config, Sources: sources, Names: state.Names,
		Snapshot: func(name string, _ store.Source) (store.Snapshot, error) { return snapshots[name], nil }}
	if err := captureViews(&result, dirs, catalogFiles); err != nil {
		return File{}, err
	}
	return result, result.Validate()
}

func scopedRules(settings config.Config, root string) ([]Rule, map[string]string, error) {
	dirs := map[string]string{".": root}
	result := []Rule{}
	for _, project := range settings.Projects {
		if _, ok := relativeTo(root, project.Directory); ok {
			return nil, nil, errors.New("project hook commands cannot be stored in a project lock")
		}
	}
	location, err := scope.Locate(root)
	if err != nil || location.MainDir != "" {
		return nil, nil, errors.New("select the main project directory to create or check its lock")
	}
	for _, rule := range settings.Rules {
		if rule.Global {
			return nil, nil, errors.New("a global rule applies here and cannot be stored in a project lock")
		}
		dir, inside := relativeTo(root, rule.Directory)
		if !inside {
			if catalog.Contains(rule.Directory, root) {
				return nil, nil, errors.New("an ancestor rule applies here and cannot be stored in a project lock")
			}
			continue
		}
		if len(rule.Env) != 0 || len(rule.Home) != 0 {
			return nil, nil, errors.New("rule environment or mirrored home settings cannot be stored in a project lock")
		}
		resolved, err := ResolvePath(root, dir)
		if err != nil {
			return nil, nil, err
		}
		location, err := scope.Locate(resolved)
		if err != nil || location.MainDir != "" {
			return nil, nil, errors.New("a project lock rule cannot target a linked worktree")
		}
		dirs[dir] = resolved
		next := Rule{Name: rule.Name, Directory: dir, Packages: rule.Packages, Items: rule.Items, Off: rule.Off, Sandbox: rule.Sandbox}
		for _, required := range rule.Required {
			pinned := Required{Hook: required.Hook, Programs: required.Programs, Explicit: required.Answer == config.AnswerExplicit}
			for _, event := range required.Events {
				pinned.Events = append(pinned.Events, Event{Name: event.Event, Matcher: event.Matcher})
			}
			next.Required = append(next.Required, pinned)
		}
		result = append(result, next)
	}
	return result, dirs, nil
}

func ruleReferences(rules []Rule) []string {
	var all []string
	for _, rule := range rules {
		all = append(all, rule.Packages...)
		all = append(all, rule.Items...)
		for _, required := range rule.Required {
			all = append(all, required.Hook)
		}
	}
	return all
}

func scopePackages(state State, rules []Rule) (map[string]bool, map[string]store.Snapshot, error) {
	wanted, installed := map[string]bool{}, map[string]store.Snapshot{}
	queue := ruleReferences(rules)
	for len(queue) > 0 {
		text := queue[0]
		queue = queue[1:]
		ref, err := config.ParseRef(text)
		if err != nil || ref.Own() || ref.Kind == config.KindProgram {
			return nil, nil, errors.New("custom servers and program commands cannot be stored in a project lock")
		}
		if wanted[ref.PackageRef()] {
			continue
		}
		wanted[ref.PackageRef()] = true
		snapshot, ok := installed[ref.Marketplace]
		if !ok {
			snapshot, err = state.snapshot(ref.Marketplace)
			if err != nil {
				return nil, nil, err
			}
			installed[ref.Marketplace] = snapshot
		}
		if at := slices.IndexFunc(snapshot.Marketplace.Packages, func(p pkgformat.Package) bool { return p.Name == ref.Package }); at >= 0 {
			for _, dependency := range snapshot.Marketplace.Packages[at].Dependencies {
				queue = append(queue, dependency.Name+"@"+dependency.Marketplace)
			}
		}
	}
	return wanted, installed, nil
}

func portableRoles(settings config.Config, packages map[string]bool, covered []string) map[string]Role {
	roles := map[string]Role{"default": {All: true, Write: true}}
	for name, role := range settings.Roles {
		if covered != nil && !slices.Contains(covered, name) {
			continue
		}
		selected := name == "default" || covered != nil || role.All
		for _, text := range slices.Concat(role.Packages, role.Items) {
			ref, err := config.ParseRef(text)
			selected = selected || err == nil && packages[ref.PackageRef()]
		}
		if selected {
			roles[name] = Role{All: role.All, Packages: role.Packages, Items: role.Items, Write: role.Write}
		}
	}
	return roles
}

func portableGrant(root string, grant config.Grant) (Grant, error) {
	convert := func(paths []string) ([]string, error) {
		var result []string
		for _, name := range paths {
			if !filepath.IsAbs(name) {
				return nil, errors.New("a directory-dependent grant path cannot be stored in a project lock")
			}
			resolved, err := filepath.EvalSymlinks(name)
			if err != nil {
				return nil, errors.New("a grant path cannot be resolved")
			}
			rel, ok := relativeTo(root, resolved)
			if !ok {
				return nil, errors.New("a grant path is outside the project")
			}
			result = append(result, rel)
		}
		return result, nil
	}
	read, err := convert(grant.Read)
	if err != nil {
		return Grant{}, err
	}
	write, err := convert(grant.Write)
	return Grant{Git: grant.Git, Read: read, Write: write, Programs: grant.Programs, Network: grant.Network.Origins,
		AllNetwork: grant.Network.All, Decide: grant.Decide, HereDocuments: grant.HereDocuments}, err
}

func portableSource(name string, source store.Source, snapshot store.Snapshot) (Source, error) {
	result := Source{Origin: source.Address, Ref: source.Ref, Chosen: source.Chosen, Digest: snapshot.Digest, Support: snapshot.Support}
	if filepath.IsAbs(source.Address) {
		result.Origin, result.Local = "", name
	}
	for _, commit := range snapshot.Commits {
		pin := Pin{Origin: commit.Source, Commit: commit.Commit, Package: commit.Package, Bundle: commit.Bundle}
		if commit.Package == "" {
			pin.Origin = ""
		} else if err := portableDestination(&result, snapshot, commit); err != nil {
			return Source{}, err
		}
		result.Commits = append(result.Commits, pin)
	}
	slices.SortFunc(result.Fetch, func(a, b store.Destination) int {
		return strings.Compare(a.Transport+" "+a.Address, b.Transport+" "+b.Address)
	})
	result.Fetch = slices.Compact(result.Fetch)
	slices.SortFunc(result.Archives, func(a, b store.ArchiveVersion) int {
		return strings.Compare(a.Registry+" "+a.Selector+" "+a.Address, b.Registry+" "+b.Selector+" "+b.Address)
	})
	result.Archives = slices.Compact(result.Archives)
	if !validSource(name, result) {
		return Source{}, errors.New("a source or pinned origin cannot be represented in a portable project lock")
	}
	return result, nil
}

func portableDestination(result *Source, snapshot store.Snapshot, commit store.Commit) error {
	use := func(address, transport string) {
		result.Fetch = append(result.Fetch, store.Destination{Address: address, Transport: transport})
	}
	if commit.Bundle {
		if strings.HasPrefix(commit.Source, "https://") {
			use(commit.Source, store.DownloadDestination)
		}
		return nil
	}
	for _, pkg := range snapshot.Marketplace.Packages {
		if pkg.Name != commit.Package || pkg.Origin == nil {
			continue
		}
		origin := pkg.Origin
		if origin.Kind != "" {
			if origin.Kind == pkgformat.KindNPM && origin.Ref != "" {
				if origin.Fetched == "" {
					return errors.New("an npm package pin lacks its reviewed tarball address")
				}
				use(origin.Fetched, store.DownloadDestination)
				result.Archives = append(result.Archives, store.ArchiveVersion{
					Registry: origin.Address, Selector: origin.Ref, Address: origin.Fetched,
				})
			} else {
				use(commit.Source, store.DownloadDestination)
			}
		} else {
			use(origin.Address, store.GitDestination)
		}
		return nil
	}
	return errors.New("a package pin lacks its approved origin")
}

func captureViews(file *File, dirs map[string]string, input catalog.Files) error {
	for dir, local := range dirs {
		union := map[string]View{}
		for role := range file.Roles {
			view := catalog.ResolveFiles(catalog.Caller{Dir: local, Role: role}, input)
			if len(view.Problems) != 0 {
				return errors.New("cannot resolve a project role from the available files")
			}
			if slices.ContainsFunc(view.Programs, catalog.Program.Offered) {
				return errors.New("custom program commands cannot be stored in a project lock")
			}
			union[role] = portableView(view)
		}
		file.Views[dir] = union
	}
	return nil
}

func portableView(view catalog.View) View {
	result := View{Write: view.Write}
	for _, pkg := range view.Listed() {
		key := pkg.Name + "@" + pkg.Marketplace
		result.Packages = append(result.Packages, key)
		if view.Confine(catalog.Package{Key: key, Source: pkg.Source}).Confined {
			result.Confined = append(result.Confined, key)
		}
	}
	for _, item := range view.Items {
		if item.Allowed {
			result.Items = append(result.Items, item.PackageName()+"/"+item.Info.Kind+"/"+item.Info.Name)
		}
	}
	for _, hook := range view.Hooks() {
		if hook.Open && hook.Reason == "" && hook.Unsupported == "" && !hooks.Withheld(hook) {
			result.Hooks = append(result.Hooks, hook.Package+"/hook/"+hook.Name)
		}
	}
	for _, server := range view.Servers {
		if server.Offered() {
			result.Servers = append(result.Servers, server.Ref())
		}
	}
	slices.Sort(result.Packages)
	slices.Sort(result.Items)
	slices.Sort(result.Hooks)
	result.Hooks = slices.Compact(result.Hooks)
	slices.Sort(result.Servers)
	slices.Sort(result.Confined)
	return result
}

// Check hashes installed sources and compares effective access for the roles covered by the lock.
func Check(state State, root string, locked File) error {
	state.Staged = maps.Clone(state.Staged)
	for _, name := range slices.Sorted(maps.Keys(locked.Sources)) {
		if state.Staged == nil {
			state.Staged = map[string]store.Snapshot{}
		}
		if _, ready := state.Staged[name]; !ready {
			verified, err := state.snapshot(name)
			if err != nil {
				return err
			}
			state.Staged[name] = verified
		}
	}
	actual, err := Capture(state, root, slices.Collect(maps.Keys(locked.Roles)))
	if err != nil {
		return err
	}
	want, err := locked.Encode()
	if err != nil {
		return err
	}
	got, err := actual.Encode()
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return errors.New("the installed project differs from the frozen lock")
	}
	return nil
}
