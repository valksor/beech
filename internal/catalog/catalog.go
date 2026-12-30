// Package catalog resolves a caller to the installed items. Each entry point asks only this package.
package catalog

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
)

// Caller is what a client passed at start. A caller with an error gets nothing.
type Caller struct {
	Dir     string
	DirErr  error
	Role    string
	RoleErr error
	// RoleGiven means that the caller named the role, and did not get the default one.
	RoleGiven bool
	// RunTool means that the caller has the tool that runs programs.
	RunTool bool
	// Direct means that each tool of a server is a tool of the caller.
	Direct bool
	// Profile is the ID of the client profile in the entry, its folder for a session of a host, or nothing. It changes
	// only which plugins of the client the Claude-shaped folder lists.
	Profile string
	// Session reads the session of a host. It is nil for a caller without a handle.
	Session func() Session
	// SessionFile is the file that Session reads, so that a change of it can be seen.
	SessionFile string
}

const personOnly = "only a person may run it"

// Item is one installed skill, command or agent, and what it is for one caller.
type Item struct {
	// Name is "<package>:<item>", with "@<marketplace>" after the package when two packages share its name.
	Name        string
	Package     string
	Marketplace string
	Info        pkgformat.Item
	// Dir is the package folder in the marketplace, Root its copy on disk and Data its data folder.
	Dir, Root, Data string
	// Allowed means that the rules and the role give the item, also one that only a person may run.
	Allowed bool
	// Matched means that a matching rule names the package, or one that depends on it.
	Matched bool
	// Reason says why an agent does not get the item. It is empty when the item is offered.
	Reason string
	// byAgent marks an item that only the agent of a child session takes away, so that its programs stay.
	byAgent bool
}

// Offered reports whether an agent gets the item.
func (i Item) Offered() bool { return i.Reason == "" }

// PackageName is "<package>@<marketplace>".
func (i Item) PackageName() string { return i.Package + "@" + i.Marketplace }

// View is what one caller gets at this moment.
type View struct {
	Directory     string
	MainDirectory string
	Role          string
	Rules         []string
	// Problems concern the caller or a file of Beech, so each answer to the caller has them.
	Problems []string
	// Notes are for the person who configures. They can name what the role hides.
	Notes []string
	Items []Item
	// Servers are the MCP servers of each installed package and those that a person added, by public name.
	Servers []Server
	// Programs are the programs that a person declared as read-only, by name.
	Programs []Program
	// Write means that the role lets the caller run programs.
	Write bool
	// Child is set in a child session with an agent, and the other two when that agent does not allow programs or
	// language servers.
	Child                   *Child
	noPrograms, noLanguages bool
	// Direct is that of the caller, and Profile too.
	Direct  bool
	Profile string
	// ClientSession is the ID that the client gives its session, or empty when it did not send one. Text fills it in.
	ClientSession string
	// Session is what the session of a host gives the caller.
	Session Session
	// Home is the Beech home folder.
	Home string
	// RuntimeProblems are wrong runtime links, and versions below their minimum.
	RuntimeProblems []string

	packages   map[string]installed
	marketOnly map[string][]pkgformat.Component
	// rules are the matching ones, so that a later one wins for a value.
	rules              []config.Rule
	roleGiven, runTool bool
	// grants are those of config.json, and blind says why the sandbox rules are not known.
	grants map[string]config.Grant
	blind  string
	// resolved is what the rules give, and role is nil when the caller has no usable role.
	resolved *resolution
	role     *config.Role
}

type installed struct {
	market, dir string
	pkg         pkgformat.Package
	// source is the address of the marketplace, and revision the commit of the package.
	source, revision string
	// use is the added marketplace, for its times.
	use     store.Source
	options []Option
}

type resolution struct {
	packages map[string]installed
	// on, off and items are the union of the matching rules. off keeps the rule that says it.
	on      map[string]bool
	off     map[string]string
	items   map[string]bool
	named   map[string]bool
	reasons map[string]string
	// programs are the declared ones, by name.
	programs map[string]config.Program
	// required names the rule that requires each hook reference.
	required map[string]string
}

// Resolve reads the files again on each call, so a change applies at once.
func Resolve(caller Caller) View {
	return resolveWithFiles(caller, nil)
}

// Files supplies a fixed set of config and source inputs for offline inspection.
type Files struct {
	Home     store.Store
	Config   config.Config
	Sources  map[string]store.Source
	Names    map[string]store.ServerName
	Snapshot func(string, store.Source) (store.Snapshot, error)
}

// ResolveFiles applies the normal catalog rules without loading or caching config.json.
func ResolveFiles(caller Caller, files Files) View {
	names := make(map[string]store.ServerName, len(files.Names))
	maps.Copy(names, files.Names)
	files.Names = names
	return resolveWithFiles(caller, &files)
}

func resolveWithFiles(caller Caller, files *Files) View {
	var session Session
	if caller.Session != nil {
		session = caller.Session()
		caller = session.limit(caller)
	}
	view := View{
		Directory: caller.Dir, Role: caller.Role, Direct: caller.Direct, Profile: caller.Profile, Session: session,
		roleGiven: caller.RoleGiven, runTool: caller.RunTool,
	}
	problem := func(err error) {
		if err != nil {
			view.Problems = append(view.Problems, err.Error())
		}
	}
	problem(caller.DirErr)
	problem(caller.RoleErr)
	problem(session.Err)
	var location scope.Location
	if caller.DirErr == nil {
		var err error
		location, err = scope.Locate(caller.Dir)
		problem(err)
		if err == nil {
			view.Directory, view.MainDirectory = location.Dir, location.MainDir
		}
	}
	if files == nil {
		home, err := store.Open()
		if err != nil {
			problem(err)
			return view
		}
		setup := config.ReadSetup(home)
		settings, err := setup.Effective(true)
		problem(err)
		problem(setup.SourceErr)
		files = &Files{Home: home, Config: settings, Sources: setup.Sources, Names: setup.Names}
	}
	return projectView(view, caller, location, *files)
}

func projectView(view View, caller Caller, location scope.Location, files Files) View {
	problem := func(err error) {
		if err != nil {
			view.Problems = append(view.Problems, err.Error())
		}
	}
	session := view.Session
	blocked := caller.RoleErr != nil || location.Dir == "" || session.Err != nil
	home, settings, sources, kept := files.Home, files.Config, files.Sources, files.Names
	view.Home = home.Dir()
	view.RuntimeProblems = settings.RuntimeProblems(home.Dir())
	snapshot := files.Snapshot
	if snapshot == nil {
		snapshot = home.Snapshot
	}
	packages, order, marketOnly, waits := installedPackages(snapshot, sources, problem)
	view.marketOnly = marketOnly
	readOptions(packages, settings, home, problem)
	r := newResolution(packages)
	r.programs = settings.Programs

	role, known := settings.Roles[view.Role]
	if !known && view.Role == scope.DefaultRole {
		role, known = config.Role{All: true, Write: true}, true
	}
	view.Write = role.Write && caller.RoleErr == nil && session.Err == nil && !session.ReadOnly
	view.packages = r.packages
	if caller.RoleErr == nil && known {
		view.role = &role
	}
	view.resolved = &r
	if caller.RoleErr == nil && !known {
		problem(fmt.Errorf("no role has the name %q, so it gets nothing", view.Role))
	}

	var matching []config.Rule
	if location.Dir != "" {
		for _, rule := range settings.Rules {
			if matchesRule(rule, location) {
				matching = append(matching, rule)
				view.Rules = append(view.Rules, rule.Name)
			}
		}
	}
	// Before the rules turn anything on, so that what needs it is off too.
	for _, ref := range session.Off {
		r.off[ref] = bySession
	}
	r.apply(matching)
	view.rules, view.grants = byDepth(matching), settings.Grants
	// Version 0 is a config.json that cannot be read and has no valid copy.
	if settings.Version == 0 || location.Dir == "" {
		view.blind = "Beech cannot tell which sandbox rules apply here: run \"beech show\""
	}
	view.Notes = r.notes(matching, role, settings.OwnServers)
	for _, market := range slices.Sorted(maps.Keys(sources)) {
		view.Notes = append(view.Notes, SourceNotes(market, sources[market], waits[market])...)
	}

	// refusal says why the caller does not get what the reference names in the package, or nothing.
	refusal := func(key, ref, broken string) string {
		switch {
		case broken != "":
			return "it is broken: " + broken
		case blocked:
			return "the caller gets nothing"
		}
		reason := r.byRules(key, ref)
		if reason == "" && !role.All && !slices.Contains(role.Packages, key) && !slices.Contains(role.Items, ref) {
			reason = fmt.Sprintf("the role %q does not allow it", view.Role)
		}
		return reason
	}
	for _, key := range slices.Sorted(maps.Keys(r.packages)) {
		entry := r.packages[key]
		if entry.pkg.Unavailable != "" {
			continue
		}
		for _, info := range entry.pkg.Items {
			item := Item{
				Name: entry.pkg.Name + ":" + info.Name, Package: entry.pkg.Name, Marketplace: entry.market, Info: info,
				Dir:     entry.pkg.Dir,
				Root:    store.PackageDir(entry.dir, entry.market, entry.pkg.Name, entry.pkg.Version),
				Data:    filepath.Join(home.Dir(), "data", entry.market, entry.pkg.Name),
				Matched: r.named[key],
			}
			item.Info.AllowedTools = item.filledTools(view.Directory)
			item.Reason = cmp.Or(refusal(key, key+"/"+info.Kind+"/"+info.Name, info.Broken), entry.lacks(key, info.Options))
			if item.Reason == "" {
				item.Allowed = true
				if info.PersonOnly {
					item.Reason = personOnly
				}
			}
			view.Items = append(view.Items, item)
		}
	}
	view.Programs = view.programs(&r, refusal)
	view.Servers = r.servers(order, home, view.Directory, refusal)
	own := r.own(settings, kept, home, view.Directory, refusal)
	nameServers(view.Servers, kept)
	view.Servers = append(view.Servers, own...)
	slices.SortFunc(view.Servers, func(a, b Server) int { return strings.Compare(a.Name, b.Name) })
	for i := range view.Servers {
		view.Servers[i].Env, view.Servers[i].EnvFrom = view.ServerValues(view.Servers[i])
	}
	qualify(view.Items)
	slices.SortFunc(view.Items, func(a, b Item) int {
		if byName := strings.Compare(a.Name, b.Name); byName != 0 {
			return byName
		}
		return strings.Compare(a.Info.Kind+a.Marketplace, b.Info.Kind+b.Marketplace)
	})
	// After the names, so that a child calls each item as its parent does.
	view.limitToAgents(session.Agents)
	return view
}

// byRules says why the rules and the dependencies do not give an item, or nothing.
func (r *resolution) byRules(key, ref string) string {
	switch {
	case r.off[key] != "":
		return offBy(r.off[key]) + " turns its package off"
	case r.off[ref] != "":
		return offBy(r.off[ref]) + " turns it off"
	case !r.on[key] && !r.items[ref]:
		return "no matching rule turns it on"
	case r.broken(key) != "":
		return "the package is off: " + r.broken(key)
	}
	return ""
}

func matchesRule(rule config.Rule, location scope.Location) bool {
	return rule.Global || location.Dir != "" && Contains(rule.Directory, location.Dir) ||
		location.MainDir != "" && Contains(rule.Directory, location.MainDir)
}

// Contains compares each parent as a folder and not as text, so links and letter case cannot mislead.
func Contains(dir, path string) bool {
	for {
		if scope.SameDir(dir, path) {
			return true
		}
		if path == filepath.Dir(path) {
			return false
		}
		path = filepath.Dir(path)
	}
}

// qualify looks only at allowed items, so that a hidden package cannot change the name of a visible one.
func qualify(items []Item) {
	markets := map[string]map[string]bool{}
	for _, item := range items {
		if !item.Allowed {
			continue
		}
		if markets[item.Package] == nil {
			markets[item.Package] = map[string]bool{}
		}
		markets[item.Package][item.Marketplace] = true
	}
	for i, item := range items {
		if len(markets[item.Package]) > 1 {
			items[i].Name = item.PackageName() + ":" + item.Info.Name
		}
	}
}

// apply turns on what the rules name, with the dependencies.
func (r *resolution) apply(rules []config.Rule) {
	var whole, items []config.Ref
	for _, rule := range rules {
		for _, text := range rule.Off {
			r.off[text] = rule.Name
		}
		for _, text := range slices.Concat(rule.Packages, rule.Items, rule.Off) {
			ref, err := config.ParseRef(text)
			if err != nil {
				continue // reason: the configuration was validated
			}
			r.name(ref.PackageRef())
			switch {
			case slices.Contains(rule.Off, text):
			case ref.Kind == "":
				whole = append(whole, ref)
			default:
				r.items[text] = true
				items = append(items, ref)
			}
		}
	}
	items = append(items, r.require(rules)...)
	for _, ref := range whole {
		r.turnOn(ref.PackageRef())
	}
	// One item turns on only the dependencies of its package, not the whole package.
	for _, ref := range items {
		r.turnOnDependencies(ref)
	}
}

// require notes the required hooks of the rules, and returns their references.
func (r *resolution) require(rules []config.Rule) []config.Ref {
	var result []config.Ref
	for _, rule := range rules {
		for _, text := range rule.RequiredHooks() {
			ref, err := config.ParseRef(text)
			if err != nil {
				continue // reason: the configuration was validated
			}
			r.name(ref.PackageRef())
			r.required[text] = rule.Name
			result = append(result, ref)
		}
	}
	return result
}

func (r *resolution) turnOnDependencies(ref config.Ref) {
	key := ref.PackageRef()
	if r.wantsItem(ref) && r.broken(key) == "" {
		for _, dependency := range r.packages[key].pkg.Dependencies {
			r.turnOn(dependencyKey(dependency))
		}
	}
}

// wantsItem applies the same hook reference matching used to decide whether a handler runs.
func (r *resolution) wantsItem(ref config.Ref) bool {
	key := ref.PackageRef()
	if ref.Kind == config.KindHook {
		for _, handler := range pkgformat.Handlers(r.packages[key].pkg) {
			if handler.Fits(ref.Name) {
				named, reason := r.hook(key, handler)
				if named && reason == "" {
					return true
				}
			}
		}
		return false
	}
	text := key + "/" + ref.Kind + "/" + ref.Name
	return r.off[key] == "" && r.off[text] == "" && r.has(ref)
}

func (r *resolution) name(key string) {
	if r.named[key] {
		return
	}
	r.named[key] = true
	for _, dependency := range r.packages[key].pkg.Dependencies {
		r.name(dependencyKey(dependency))
	}
}

func (r *resolution) turnOn(key string) {
	if r.on[key] || r.off[key] != "" {
		return
	}
	// A package that is named and broken stays "on", so that its items can say why they are off.
	r.on[key] = true
	if r.broken(key) != "" {
		return
	}
	for _, dependency := range r.packages[key].pkg.Dependencies {
		r.turnOn(dependencyKey(dependency))
	}
}

func dependencyKey(d pkgformat.Dependency) string { return d.Name + "@" + d.Marketplace }

// broken says why the dependencies of a package keep it off, or nothing.
func (r *resolution) broken(key string) string {
	if reason, ok := r.reasons[key]; ok {
		return reason
	}
	reason := ""
	if r.dependsOn(key, key) {
		reason = "it is part of a dependency cycle"
	} else {
		for _, dependency := range r.packages[key].pkg.Dependencies {
			other := dependencyKey(dependency)
			target, ok := r.packages[other]
			switch {
			case !ok || target.pkg.Unavailable != "":
				reason = fmt.Sprintf("its dependency %s is not installed", other)
			case r.off[other] != "":
				reason = fmt.Sprintf("its dependency %s is off", other)
			case r.broken(other) != "":
				reason = fmt.Sprintf("its dependency %s is off: %s", other, r.broken(other))
			case dependency.Version != "" && unfit(target.pkg, dependency.Version) != "":
				reason = fmt.Sprintf("its dependency %s %s", other, unfit(target.pkg, dependency.Version))
			default:
				continue
			}
			break
		}
	}
	r.reasons[key] = reason
	return reason
}

// dependsOn follows the dependencies, also indirect ones. A package that depends on itself is in a cycle.
func (r *resolution) dependsOn(key, target string) bool {
	seen := map[string]bool{}
	next := slices.Clone(r.packages[key].pkg.Dependencies)
	for len(next) > 0 {
		other := dependencyKey(next[0])
		next = next[1:]
		if other == target {
			return true
		}
		if !seen[other] {
			seen[other] = true
			next = append(next, r.packages[other].pkg.Dependencies...)
		}
	}
	return false
}

// notes reports what the items cannot show: references to nothing, and packages that are off.
func (r *resolution) notes(rules []config.Rule, role config.Role, own map[string]jsontext.Value) []string {
	var notes []string
	check := func(where string, refs []string) {
		for _, text := range refs {
			ref, err := config.ParseRef(text)
			if err != nil {
				continue // reason: the configuration was validated
			}
			if state := r.absent(ref, own); state != "" {
				notes = append(notes, fmt.Sprintf("%s names %s, which %s", where, text, state))
			}
		}
	}
	for _, rule := range rules {
		check(fmt.Sprintf("the rule %q", rule.Name), slices.Concat(rule.Packages, rule.Items, rule.Off,
			rule.RequiredHooks(), slices.DeleteFunc(slices.Clone(rule.Sandbox), func(text string) bool {
				return text == config.EachPackage
			})))
		notes = append(notes, r.requiredNotes(rule)...)
	}
	check("the role", slices.Concat(role.Packages, role.Items))
	for _, key := range slices.Sorted(maps.Keys(r.named)) {
		entry, ok := r.packages[key]
		switch {
		case !ok:
			continue
		case entry.pkg.NotChosen:
			notes = append(notes, fmt.Sprintf("the package %s is %s", key, entry.pkg.Unavailable))
		case entry.pkg.Unavailable != "":
			notes = append(notes, fmt.Sprintf("the package %s is not available: %s", key, entry.pkg.Unavailable))
		case r.broken(key) != "":
			notes = append(notes, fmt.Sprintf("the package %s is off: %s", key, r.broken(key)))
		}
		notes = append(notes, partNotes(key, entry)...)
	}
	return notes
}

// partNotes reports what a package misses, also while it is on.
func partNotes(key string, entry installed) []string {
	var notes []string
	for _, option := range entry.options {
		if why := missing(key, option); why != "" {
			notes = append(notes, fmt.Sprintf("the package %s: %s", key, why))
		}
	}
	for _, dependency := range entry.pkg.Dependencies {
		if _, ok := readRange(dependency.Version); !ok && dependency.Version != "" {
			notes = append(notes, fmt.Sprintf("%s asks for the version %q of %s: Beech cannot read this range, "+
				"so it does not check it", key, dependency.Version, dependencyKey(dependency)))
		}
	}
	return notes
}

// absent says why a reference names nothing, or is empty.
func (r *resolution) absent(ref config.Ref, own map[string]jsontext.Value) string {
	if ref.Own() {
		if _, ok := own[ref.Name]; !ok {
			return "you have not added"
		}
		return ""
	}
	if pkg, ok := r.packages[ref.PackageRef()]; !ok || !Has(pkg.pkg, ref) {
		return "is not installed"
	}
	if ref.Kind == config.KindProgram && !r.has(ref) {
		return "is not a program that you declared for this source of the package"
	}
	return ""
}

// Find returns the one item that the name means for this caller. kind can be empty.
func (v View) Find(name, kind string) (Item, error) {
	return v.find(name, Item.Offered, func(item Item) bool { return kind == "" || item.Info.Kind == kind })
}

// Invocable reports whether a person can start the item by name, also one that only a person may run.
func (i Item) Invocable() bool {
	return i.Allowed && i.Info.UserInvocable && i.Info.Kind != "agent" && (i.Reason == "" || i.Reason == personOnly)
}

// ForPerson is Find for a command or a skill that a person starts.
func (v View) ForPerson(name string) (Item, error) {
	return v.find(name, Item.Invocable, Item.Invocable)
}

// find takes of the allowed items that wanted accepts the one that the name means and that usable accepts.
func (v View) find(name string, usable, wanted func(Item) bool) (Item, error) {
	var full, bare []Item
	for _, item := range v.Items {
		if !item.Allowed || !wanted(item) {
			continue
		}
		switch name {
		case item.Name, item.Package + ":" + item.Info.Name, item.PackageName() + ":" + item.Info.Name:
			full = append(full, item)
		case item.Info.Name:
			bare = append(bare, item)
		}
	}
	if len(full) == 0 {
		full = bare
	}
	offered := slices.DeleteFunc(slices.Clone(full), func(i Item) bool { return !usable(i) })
	switch {
	case len(offered) == 1:
		return offered[0], nil
	case len(offered) > 1:
		var names []string
		for _, item := range offered {
			names = append(names, fmt.Sprintf("%s (%s)", item.Name, item.Info.Kind))
		}
		return Item{}, fmt.Errorf("%q fits more than one item: %s. Give the full name, and the kind if two names are equal",
			name, strings.Join(names, ", "))
	case len(full) > 0:
		return Item{}, fmt.Errorf("you cannot load %q: %s", full[0].Name, full[0].Reason)
	}
	return Item{}, v.Unavailable(name)
}

// Unavailable is the one answer for a name that is hidden and for one that does not exist.
func (v View) Unavailable(name string) error {
	return fmt.Errorf("%q is not available %s. To see why, run: %s", name, v.Where(), v.ShowCommand())
}

// Where is the directory and the role of the caller, for an error.
func (v View) Where() string {
	if v.Role == "" {
		return fmt.Sprintf("in %q", v.Directory)
	}
	return fmt.Sprintf("in %q for the role %q", v.Directory, v.Role)
}

// ShowCommand is the command that tells a person what this caller gets.
func (v View) ShowCommand() string {
	command := "beech show"
	if v.Directory != "" {
		command += " " + ShellWord(v.Directory)
	}
	if v.Role != "" {
		command += " --role " + ShellWord(v.Role)
	}
	return command
}

// ShellLine writes the words as a shell command.
func ShellLine(words []string) string {
	quoted := make([]string, len(words))
	for i, word := range words {
		quoted[i] = ShellWord(word)
	}
	return strings.Join(quoted, " ")
}

// ShellWord writes text as one word of a shell command.
func ShellWord(text string) string {
	safe := func(c rune) bool {
		return c == '/' || c == '.' || c == '_' || c == '-' ||
			(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	if text != "" && strings.IndexFunc(text, func(c rune) bool { return !safe(c) }) < 0 {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}
