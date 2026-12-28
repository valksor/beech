package host

import (
	"context"
	"encoding/json/jsontext"
	"maps"
	"slices"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

// statusAnswer is what a person may have to act on.
type statusAnswer struct {
	Sources     []sourceStatus   `json:"sources"`
	Approvals   []approvalStatus `json:"approvals"`
	Logins      []loginStatus    `json:"logins"`
	Missing     []missingStatus  `json:"missing"`
	NotEnforced []gapStatus      `json:"not_enforced"`
	Problems    []string         `json:"problems"`
}

type sourceStatus struct {
	Name      string          `json:"name"`
	Source    string          `json:"source"`
	Ref       string          `json:"ref,omitzero"`
	Commit    string          `json:"commit"`
	LastCheck time.Time       `json:"last_check,omitzero"`
	Error     string          `json:"error,omitzero"`
	Packages  []packageStatus `json:"packages"`
}

type packageStatus struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Revision string `json:"revision"`
}

// approvalStatus is a new commit of a source that waits for a person.
type approvalStatus struct {
	Source  string   `json:"source"`
	Commit  string   `json:"commit"`
	Reasons []string `json:"reasons"`
	Command string   `json:"command"`
}

type loginStatus struct {
	Server  string    `json:"server"`
	Service string    `json:"service"`
	Set     time.Time `json:"set"`
	Ended   bool      `json:"ended"`
}

// missingStatus is a value that a server needs, with the command that sets it, or a text about an option.
type missingStatus struct {
	Server   string `json:"server,omitzero"`
	Variable string `json:"variable,omitzero"`
	Command  string `json:"command,omitzero"`
	Message  string `json:"message,omitzero"`
}

// gapStatus is a hook that the rules turn on and that does not run as it should.
type gapStatus struct {
	Client  string `json:"client"`
	Profile string `json:"profile"`
	Package string `json:"package"`
	Hook    string `json:"hook"`
	Event   string `json:"event"`
	Reason  string `json:"reason"`
}

func (c *connection) status(_ context.Context, params jsontext.Value) (any, error) {
	var in struct {
		Handle string `json:"handle"`
		Key    string `json:"key"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	home, err := store.Open()
	if err != nil {
		return nil, err
	}
	result := statusAnswer{
		Sources: []sourceStatus{}, Approvals: []approvalStatus{}, Logins: []loginStatus{}, Missing: []missingStatus{},
		NotEnforced: []gapStatus{}, Problems: []string{},
	}
	problem := func(err error) {
		if err != nil {
			result.Problems = append(result.Problems, c.clean(err.Error()))
		}
	}
	var view catalog.View
	var content *session.Session
	if in.Handle != "" {
		_, found, err := c.open(home, in.Handle, in.Key)
		if err != nil {
			return nil, err
		}
		content, view = &found, viewOf(found, found.Off)
	} else {
		view = catalog.Resolve(catalog.Caller{Dir: home.Dir(), Role: scope.DefaultRole})
	}
	for _, text := range view.Problems {
		result.Problems = append(result.Problems, c.clean(text))
	}
	problem(c.sourceStatus(home, &result))
	entries, err := secrets.Open(home, "").Entries()
	problem(err)
	for _, e := range entries {
		if e.Login {
			result.Logins = append(result.Logins, loginStatus{loginName(e.Binding), e.Service, e.Set, e.Expired()})
		}
	}
	result.Missing = missing(view, entries, content != nil, result.Sources)
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(home.Dir())
	if content != nil {
		result.NotEnforced = sessionGaps(home, *content, view)
	} else {
		result.NotEnforced = profileGaps(home, settings, view, problem)
	}
	return result, nil
}

func (c *connection) sourceStatus(home store.Store, result *statusAnswer) error {
	sources, err := home.Sources()
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		source := sources[name]
		found := sourceStatus{
			Name: name, Source: source.Address, Ref: source.Ref, LastCheck: source.LastCheck,
			Error: c.clean(source.LastError), Packages: []packageStatus{},
		}
		snapshot, err := home.Snapshot(name, source)
		if err != nil {
			result.Problems = append(result.Problems, c.clean(err.Error()))
		} else {
			found.Commit = snapshot.Revision("")
			for _, pkg := range snapshot.Marketplace.Packages {
				found.Packages = append(found.Packages, packageStatus{pkg.Name, c.clean(pkg.Version), snapshot.Revision(pkg.Name)})
			}
		}
		result.Sources = append(result.Sources, found)
		result.Approvals = append(result.Approvals, c.approvals(name, source, snapshot)...)
	}
	return nil
}

// approvals are what waits for a person: more of the active commit, and a newer commit.
func (c *connection) approvals(name string, source store.Source, active store.Snapshot) (result []approvalStatus) {
	add := func(commit string, reasons []string) {
		cleaned := []string{}
		for _, reason := range reasons {
			cleaned = append(cleaned, c.clean(reason))
		}
		result = append(result, approvalStatus{name, commit, cleaned, "beech source update " + catalog.ShellWord(name)})
	}
	var more []string
	for _, what := range active.Waits() {
		more = append(more, "after a new approval, this Beech "+what)
	}
	if len(more) > 0 {
		add(active.Revision(""), more)
	}
	if source.Waiting != nil {
		add(source.Waiting.Commit, source.Waiting.Reasons)
	}
	return result
}

// missing are the values that servers and options need. With a session, only the servers that it gets count.
func missing(view catalog.View, entries []secrets.Entry, offered bool, sources []sourceStatus) []missingStatus {
	result := []missingStatus{}
	for _, server := range view.Servers {
		if offered && !server.Offered() {
			continue
		}
		target := server.Name
		if !server.Own() {
			target = server.PackageName() + ":" + server.Declared
		}
		for _, variable := range upstream.Missing(server, entries) {
			found := missingStatus{Server: target, Variable: variable}
			if secrets.CheckName(variable) == nil {
				found.Command = "beech secret set " + catalog.ShellWord(target) + " " + catalog.ShellWord(variable)
			}
			result = append(result, found)
		}
	}
	for _, source := range sources {
		for _, text := range view.MissingOptions(source.Name) {
			result = append(result, missingStatus{Message: text})
		}
	}
	return result
}

// sessionGaps are the hooks of the session that neither its host nor the entry of its client runs.
func sessionGaps(home store.Store, content session.Session, view catalog.View) []gapStatus {
	send, _, _ := reach(home, content, view)
	entry, _ := clientEntry(home, content)
	result := []gapStatus{}
	for _, hook := range view.Hooks() {
		reason := hook.Unsupported
		if reason == "" && !entry(hook.Event) && !slices.Contains(send.Events, hook.Event) {
			reason = "neither your events nor the entry of the client run it"
		}
		if hook.Reason == "" && reason != "" {
			result = append(result, gapStatus{content.Client, content.Profile, hook.Package, hook.Name, hook.Event, reason})
		}
	}
	return result
}

// profileGaps are, for each profile, the hooks that some rule turns on and that its entry does not enforce.
func profileGaps(home store.Store, settings config.Config, view catalog.View, problem func(error)) []gapStatus {
	var on []catalog.Hook
	for _, rule := range settings.Rules {
		for _, hook := range view.RuleHooks(rule) {
			if !slices.ContainsFunc(on, func(o catalog.Hook) bool {
				return o.Package == hook.Package && o.Name == hook.Name
			}) {
				on = append(on, hook)
			}
		}
	}
	result := []gapStatus{}
	for _, profile := range settings.Profiles {
		state, err := connect.Inspect(home.Dir(), profile)
		problem(err)
		for _, hook := range on {
			reason := hook.Unsupported
			switch {
			case reason != "":
			case !slices.Contains(hooks.Events(profile.Client), hook.Event):
				reason = profile.Client + " has no " + hook.Event + " event"
			default:
				reason = state.NotEnforced(hook.Event)
			}
			if reason != "" {
				result = append(result,
					gapStatus{profile.Client, state.ID, hook.Package, hook.Name, hook.Event, reason})
			}
		}
	}
	return result
}
