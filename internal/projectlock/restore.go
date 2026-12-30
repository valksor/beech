package projectlock

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
)

type RoleChange struct {
	Directory string   `json:"directory"`
	Role      string   `json:"role"`
	Enable    []string `json:"enable,omitempty"`
	Disable   []string `json:"disable,omitempty"`
	Write     string   `json:"write,omitempty"`
	Confine   []string `json:"confine,omitempty"`
	Unconfine []string `json:"unconfine,omitempty"`
	Pending   bool     `json:"pending,omitempty"`
}

type Preview struct {
	Destinations []store.Destination `json:"destinations"`
	Changes      []string            `json:"changes"`
	Conflicts    []string            `json:"conflicts"`
	Roles        []RoleChange        `json:"roles"`
	Grants       []GrantChange       `json:"grants,omitempty"`
}

type GrantChange struct {
	Package               string `json:"package"`
	Before                *Grant `json:"before,omitempty"`
	After                 *Grant `json:"after,omitempty"`
	BeforeUnrepresentable bool   `json:"before_unrepresentable,omitempty"`
}

type Restore struct {
	Preview
	state     State
	root      string
	lock      File
	next      config.Config
	addresses map[string]string
	fetch     []string
	follow    map[string]bool
	staged    []*store.Candidate
	ready     bool
}

// PlanRestore computes a restore without fetching sources or writing either store file.
func PlanRestore(state State, root string, locked File, mappings map[string]string) (*Restore, error) {
	if err := locked.Validate(); err != nil {
		return nil, err
	}
	r := &Restore{state: state, root: root, lock: locked, next: state.Config,
		addresses: map[string]string{}, follow: map[string]bool{}}
	r.next.Roles = maps.Clone(state.Config.Roles)
	if r.next.Roles == nil {
		r.next.Roles = map[string]config.Role{}
	}
	r.next.Grants = maps.Clone(state.Config.Grants)
	if r.next.Grants == nil {
		r.next.Grants = map[string]config.Grant{}
	}
	r.next.Servers = maps.Clone(state.Config.Servers)
	if r.next.Servers == nil {
		r.next.Servers = map[string]config.Server{}
	}
	if _, _, err := scopedRules(state.Config, root); err != nil {
		r.Conflicts = append(r.Conflicts, err.Error())
	}
	if err := r.planSources(mappings); err != nil {
		return nil, err
	}
	outside := outsideConsumers(state, root)
	r.sharedSources(outside)
	if err := r.planRules(); err != nil {
		return nil, err
	}
	r.planRoles(outside)
	if err := r.planGrants(outside); err != nil {
		return nil, err
	}
	r.planMarks(outside)
	if len(r.Changes) != 0 && linkedProjects(root) {
		r.Conflicts = append(r.Conflicts, "a linked worktree can inherit changes to the selected project")
	}
	if err := r.next.Validate(); err != nil {
		r.Conflicts = append(r.Conflicts, "the proposed configuration cannot be represented here")
	}
	var after *catalog.Files
	if len(r.fetch) == 0 {
		after = &catalog.Files{Home: state.Home, Config: r.next, Sources: state.Sources, Names: state.Names}
	}
	if err := r.rolePreview(after); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Restore) planSources(mappings map[string]string) error {
	for label := range mappings {
		if source, ok := r.lock.Sources[label]; !ok || source.Local != label {
			return errors.New("a source mapping does not name a local source in the lock")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.lock.Sources)) {
		locked := r.lock.Sources[name]
		address := locked.Origin
		if locked.Local != "" {
			value, set := mappings[locked.Local]
			if !set {
				r.Conflicts = append(r.Conflicts, "give an explicit local source mapping for "+locked.Local)
				continue
			}
			var err error
			address, err = Root(value)
			if err != nil {
				return errors.New("a local source mapping does not identify a directory")
			}
		}
		r.addresses[name] = address
		if r.planSource(name, address, locked) {
			r.Destinations = append(r.Destinations, store.Destination{Address: address, Transport: store.GitDestination})
			r.Destinations = append(r.Destinations, locked.Fetch...)
		}
	}
	slices.SortFunc(r.Destinations, func(a, b store.Destination) int {
		return strings.Compare(a.Transport+" "+a.Address, b.Transport+" "+b.Address)
	})
	r.Destinations = slices.Compact(r.Destinations)
	return nil
}

func (r *Restore) planSource(name, address string, want Source) bool {
	existing := r.state.Sources[name]
	sameAddress := existing.Address == address ||
		want.Local != "" && filepath.IsAbs(existing.Address) && scope.SameDir(existing.Address, address)
	if sameAddress {
		if snapshot, err := r.state.snapshot(name); err == nil {
			if have, err := portableSource(name, existing, snapshot); err == nil && reflect.DeepEqual(want, have) {
				r.addresses[name] = existing.Address
				if existing.Follow {
					r.follow[name] = false
					r.Changes = append(r.Changes, "stop following the shared source "+name)
				}
				return false
			}
		}
	}
	r.fetch = append(r.fetch, name)
	r.follow[name] = false
	r.Changes = append(r.Changes, "activate the locked revision of the shared source "+name)
	return true
}

type consumers struct {
	rules     []config.Rule
	packages  map[string]bool
	uncertain bool
}

func outsideConsumers(state State, root string) consumers {
	result := consumers{packages: map[string]bool{}}
	var queue []string
	for _, rule := range state.Config.Rules {
		if _, ok := relativeTo(root, rule.Directory); ok && !rule.Global {
			continue
		}
		result.rules = append(result.rules, rule)
		queue = append(queue, slices.Concat(rule.Items, rule.Packages, rule.RequiredHooks())...)
	}
	installed := map[string]store.Snapshot{}
	for len(queue) != 0 {
		ref, err := config.ParseRef(queue[0])
		queue = queue[1:]
		if err != nil || ref.Own() || result.packages[ref.PackageRef()] {
			continue
		}
		result.packages[ref.PackageRef()] = true
		if _, ok := state.Sources[ref.Marketplace]; !ok {
			continue
		}
		snapshot, ok := installed[ref.Marketplace]
		if !ok {
			snapshot, err = state.snapshot(ref.Marketplace)
			if err != nil {
				result.uncertain = true
				continue
			}
			installed[ref.Marketplace] = snapshot
		}
		if at := slices.IndexFunc(snapshot.Marketplace.Packages, func(p pkgformat.Package) bool { return p.Name == ref.Package }); at >= 0 {
			for _, dependency := range snapshot.Marketplace.Packages[at].Dependencies {
				queue = append(queue, dependency.Name+"@"+dependency.Marketplace)
			}
		}
	}
	return result
}

func (r *Restore) sharedSources(outside consumers) {
	for _, market := range slices.Sorted(maps.Keys(r.follow)) {
		shared := outside.uncertain
		for key := range outside.packages {
			_, from, _ := strings.Cut(key, "@")
			shared = shared || from == market
		}
		if shared {
			r.Conflicts = append(r.Conflicts, "the source "+market+" also affects rules outside this project")
		}
	}
}

func (r *Restore) planRules() error {
	result := make([]config.Rule, 0, len(r.state.Config.Rules)+len(r.lock.Rules))
	old := map[string]config.Rule{}
	outside := map[string]bool{}
	for _, rule := range r.state.Config.Rules {
		if _, ok := relativeTo(r.root, rule.Directory); ok && !rule.Global {
			old[rule.Name] = rule
		} else {
			outside[rule.Name] = true
			result = append(result, rule)
		}
	}
	for _, rule := range r.lock.Rules {
		if outside[rule.Name] {
			r.Conflicts = append(r.Conflicts, "the rule "+rule.Name+" already belongs to a different scope")
			continue
		}
		next, err := restoreRule(r.root, rule)
		if err != nil {
			return err
		}
		if before, ok := old[rule.Name]; !ok || !reflect.DeepEqual(before, next) {
			r.Changes = append(r.Changes, "set rule "+rule.Name+" in "+rule.Directory)
		}
		delete(old, rule.Name)
		result = append(result, next)
	}
	for _, name := range slices.Sorted(maps.Keys(old)) {
		r.Changes = append(r.Changes, "remove project rule "+name)
	}
	r.next.Rules = result
	return nil
}

func restoreRule(root string, rule Rule) (config.Rule, error) {
	dir, err := ResolvePath(root, rule.Directory)
	if err != nil {
		return config.Rule{}, err
	}
	location, err := scope.Locate(dir)
	if err != nil || location.MainDir != "" {
		return config.Rule{}, errors.New("a project lock rule cannot target a linked worktree")
	}
	next := config.Rule{Name: rule.Name, Directory: dir, Packages: rule.Packages, Items: rule.Items, Off: rule.Off, Sandbox: rule.Sandbox}
	for _, required := range rule.Required {
		next.Required = append(next.Required, requiredConfig(required))
	}
	return next, nil
}

func requiredConfig(required Required) config.Required {
	next := config.Required{Hook: required.Hook, Programs: required.Programs}
	if required.Explicit {
		next.Answer = config.AnswerExplicit
	}
	for _, event := range required.Events {
		next.Events = append(next.Events, config.HookEvent{Event: event.Name, Matcher: event.Matcher})
	}
	return next
}

func (r *Restore) planRoles(outside consumers) {
	for _, name := range slices.Sorted(maps.Keys(r.lock.Roles)) {
		role := r.lock.Roles[name]
		next := config.Role{All: role.All, Packages: role.Packages, Items: role.Items, Write: role.Write}
		before, known := r.state.Config.Roles[name]
		if !known && name == scope.DefaultRole {
			before, known = config.Role{All: true, Write: true}, true
		}
		if known && reflect.DeepEqual(before, next) {
			continue
		}
		if len(outside.rules) != 0 {
			r.Conflicts = append(r.Conflicts, "changing role "+name+" could affect rules outside this project")
			continue
		}
		r.Changes = append(r.Changes, "set role "+name)
		r.next.Roles[name] = next
	}
}

func (r *Restore) planGrants(outside consumers) error {
	keys := lockPackages(r.lock)
	for key := range r.lock.Grants {
		keys[key] = true
	}
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		before, exists := r.state.Config.Grants[key]
		locked, keep := r.lock.Grants[key]
		if !keep && !exists {
			continue
		}
		var next config.Grant
		if keep {
			var err error
			next, err = r.liveGrant(key, locked)
			if err != nil {
				return err
			}
			if exists && reflect.DeepEqual(before, next) {
				continue
			}
		}
		if outside.uncertain || outside.packages[key] {
			r.Conflicts = append(r.Conflicts, "the sandbox grant for "+key+" also affects rules outside this project")
			continue
		}
		change := GrantChange{Package: key}
		if exists {
			if previous, err := portableGrant(r.root, before); err == nil {
				change.Before = &previous
			} else {
				change.BeforeUnrepresentable = true
			}
		}
		if keep {
			change.After = &locked
			r.Changes = append(r.Changes, "set the sandbox grant for "+key)
			r.next.Grants[key] = next
		} else {
			r.Changes = append(r.Changes, "remove the sandbox grant for "+key)
			delete(r.next.Grants, key)
		}
		r.Grants = append(r.Grants, change)
	}
	return nil
}

func lockPackages(file File) map[string]bool {
	result := map[string]bool{}
	for _, views := range file.Views {
		for _, view := range views {
			for _, name := range view.Packages {
				result[name] = true
			}
		}
	}
	for _, text := range ruleReferences(file.Rules) {
		ref, err := config.ParseRef(text)
		if err == nil {
			result[ref.PackageRef()] = true
		}
	}
	return result
}

func (r *Restore) planMarks(outside consumers) {
	packages := lockPackages(r.lock)
	marks := map[string]bool{}
	for key := range r.lock.Marks {
		marks[key] = true
	}
	for key, before := range r.state.Config.Servers {
		ref, err := config.ParseRef(key)
		if err == nil && packages[ref.PackageRef()] && before.Source == r.state.Sources[ref.Marketplace].Address {
			marks[key] = true
		}
	}
	for _, key := range slices.Sorted(maps.Keys(marks)) {
		ref, _ := config.ParseRef(key)
		tools, keep := r.lock.Marks[key]
		next := config.Server{Source: r.addresses[ref.Marketplace], ReadOnly: tools}
		if before, ok := r.state.Config.Servers[key]; keep && ok && reflect.DeepEqual(before, next) {
			continue
		}
		if outside.uncertain || outside.packages[ref.PackageRef()] {
			r.Conflicts = append(r.Conflicts, "read-only approvals for "+key+" also affect rules outside this project")
			continue
		}
		r.Changes = append(r.Changes, "set read-only tool approvals for "+key+" to ["+strings.Join(tools, ", ")+"]")
		if keep {
			r.next.Servers[key] = next
		} else {
			delete(r.next.Servers, key)
		}
	}
}

func (r *Restore) liveGrant(key string, locked Grant) (config.Grant, error) {
	_, market, _ := strings.Cut(key, "@")
	if _, ok := r.lock.Sources[market]; !ok {
		return config.Grant{}, errors.New("a locked grant has no corresponding source pin")
	}
	next := config.Grant{Source: r.addresses[market], Git: locked.Git, Programs: locked.Programs,
		Network: config.Network{All: locked.AllNetwork, Origins: locked.Network}, Decide: locked.Decide, HereDocuments: locked.HereDocuments}
	for _, item := range locked.Read {
		resolved, err := ResolvePath(r.root, item)
		if err != nil {
			return config.Grant{}, err
		}
		next.Read = append(next.Read, resolved)
	}
	for _, item := range locked.Write {
		resolved, err := ResolvePath(r.root, item)
		if err != nil {
			return config.Grant{}, err
		}
		next.Write = append(next.Write, resolved)
	}
	return next, nil
}

func linkedProjects(root string) bool {
	hasEntry := func(dir string) bool {
		path := filepath.Join(dir, ".git", "worktrees")
		entries, err := os.ReadDir(path)
		return len(entries) != 0 || err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR)
	}
	for dir := filepath.Dir(root); ; dir = filepath.Dir(dir) {
		if hasEntry(dir) {
			return true
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	linked := false
	err := filepath.WalkDir(root, func(dir string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		if entry.Name() == ".git" {
			return fs.SkipDir
		}
		if hasEntry(dir) {
			linked = true
			return fs.SkipAll
		}
		return nil
	})
	return linked || err != nil
}

func (r *Restore) previewSubjects() ([]string, []string) {
	dirs := slices.Collect(maps.Keys(r.lock.Views))
	roles := slices.Collect(maps.Keys(r.lock.Roles))
	for _, rule := range r.state.Config.Rules {
		if dir, ok := relativeTo(r.root, rule.Directory); ok {
			dirs = append(dirs, dir)
		}
	}
	roles = append(roles, slices.Collect(maps.Keys(r.state.Config.Roles))...)
	slices.Sort(dirs)
	slices.Sort(roles)
	return slices.Compact(dirs), slices.Compact(roles)
}

func (r *Restore) rolePreview(after *catalog.Files) error {
	input := catalog.Files{Home: r.state.Home, Config: r.state.Config, Sources: r.state.Sources, Names: r.state.Names}
	dirs, roles := r.previewSubjects()
	r.Roles = nil
	for _, dir := range dirs {
		local, err := ResolvePath(r.root, dir)
		if err != nil {
			return err
		}
		for _, name := range roles {
			want, known := r.lock.Views[dir][name]
			if after != nil {
				want = portableView(catalog.ResolveFiles(catalog.Caller{Dir: local, Role: name}, *after))
			} else if !known {
				r.Roles = append(r.Roles, RoleChange{Directory: dir, Role: name, Pending: true})
				continue
			}
			view := portableView(catalog.ResolveFiles(catalog.Caller{Dir: local, Role: name}, input))
			r.Roles = append(r.Roles, compareRole(dir, name, view, want))
		}
	}
	return nil
}

func compareRole(dir, name string, before, after View) RoleChange {
	unconfined := difference(before.Confined, after.Confined)
	change := RoleChange{
		Directory: dir, Role: name, Enable: accessDiff(after, before), Disable: accessDiff(before, after),
		Confine:   difference(after.Confined, before.Confined),
		Unconfine: slices.DeleteFunc(unconfined, func(key string) bool { return !slices.Contains(after.Packages, key) }),
	}
	if after.Write != before.Write {
		change.Write = "off"
		if after.Write {
			change.Write = "on"
		}
	}
	return change
}

func accessDiff(a, b View) []string {
	list := func(view View) []string { return slices.Concat(view.Packages, view.Items, view.Servers, view.Hooks) }
	return difference(list(a), list(b))
}

func difference(values, other []string) []string {
	result := slices.DeleteFunc(slices.Clone(values), func(value string) bool { return slices.Contains(other, value) })
	slices.Sort(result)
	return slices.Compact(result)
}

// Stage is called only after the person has accepted the listed fetch destinations.
func (r *Restore) Stage(ctx context.Context) ([]store.Snapshot, error) {
	if len(r.Conflicts) != 0 {
		return nil, errors.New("the project preview has unresolved conflicts")
	}
	if r.ready || len(r.staged) != 0 {
		return nil, errors.New("close the existing staging before preparing the project again")
	}
	predicted := r.state
	predicted.Config, predicted.Sources, predicted.Staged = r.next, maps.Clone(r.state.Sources), map[string]store.Snapshot{}
	if predicted.Sources == nil {
		predicted.Sources = map[string]store.Source{}
	}
	var snapshots []store.Snapshot
	for _, market := range r.fetch {
		next, err := r.fetchSource(ctx, market)
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, next.Snapshot)
		predicted.Staged[market] = next.Snapshot
		predicted.Sources[market] = store.Source{Address: next.Snapshot.Source, Ref: next.Snapshot.Ref,
			Active: next.Snapshot.ID, Chosen: next.Chosen()}
	}
	for name := range r.follow {
		source := predicted.Sources[name]
		source.Follow = false
		predicted.Sources[name] = source
	}
	if err := Check(predicted, r.root, r.lock); err != nil {
		return nil, err
	}
	after := catalog.Files{Home: predicted.Home, Config: predicted.Config, Sources: predicted.Sources, Names: predicted.Names,
		Snapshot: func(name string, found store.Source) (store.Snapshot, error) {
			if staged, ok := predicted.Staged[name]; ok {
				return staged, nil
			}
			return predicted.Home.Snapshot(name, found)
		}}
	if err := r.rolePreview(&after); err != nil {
		return nil, err
	}
	r.ready = true
	return snapshots, nil
}

func (r *Restore) fetchSource(ctx context.Context, market string) (*store.Candidate, error) {
	source := r.lock.Sources[market]
	address := r.addresses[market]
	pin := store.Pinned{Name: market, Address: address, Ref: source.Ref, Chosen: source.Chosen, Digest: source.Digest}
	for _, recorded := range source.Commits {
		origin := recorded.Origin
		if recorded.Package == "" {
			origin = address
		}
		pin.Commits = append(pin.Commits, store.Commit{Source: origin, Commit: recorded.Commit,
			Package: recorded.Package, Bundle: recorded.Bundle})
	}
	var before *store.Source
	if found, ok := r.state.Sources[market]; ok {
		before = &found
	}
	next, err := r.state.Home.PrepareProject(ctx, pin, before, r.Destinations, source.Archives)
	if err != nil {
		return nil, fmt.Errorf("cannot stage the approved addresses and exact content for %s", market)
	}
	r.staged = append(r.staged, next)
	return next, nil
}

// Apply commits the staged changes after the final approval.
func (r *Restore) Apply(ctx context.Context) error {
	if !r.ready {
		return errors.New("project restore must complete staging before apply")
	}
	r.ready = false
	return r.state.Home.Import(ctx, store.Import{Seen: r.state.Sources, Candidates: r.staged, Follow: r.follow,
		SetupBefore: r.state.Before,
		Before: func() error {
			if len(r.Changes) != 0 && linkedProjects(r.root) {
				return errors.New("a linked worktree can inherit changes to the selected project")
			}
			return config.Replace(r.state.Home, r.state.Before, nil)
		},
		Setup: func(sources map[string]store.Source, names map[string]store.ServerName) ([]byte, error) {
			if len(r.Changes) != 0 && linkedProjects(r.root) {
				return nil, errors.New("a linked worktree can inherit changes to the selected project")
			}
			installed := State{Home: r.state.Home, Config: r.next, Sources: sources, Names: names}
			if err := Check(installed, r.root, r.lock); err != nil {
				return nil, err
			}
			data, err := json.Marshal(r.next, json.Deterministic(true), jsontext.WithIndent("  "))
			return append(data, '\n'), err
		}})
}

func (r *Restore) Close() error {
	staged := r.staged
	r.staged, r.ready = nil, false
	failed := make([]error, len(staged))
	for i, candidate := range staged {
		failed[i] = candidate.Close()
	}
	return errors.Join(failed...)
}
