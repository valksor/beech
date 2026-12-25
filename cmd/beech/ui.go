package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/ui"
)

// runUI serves the page of Beech until it is not used, the page closes it, or a person stops it.
func runUI(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return errors.New("ui takes no argument\n" + usage)
	}
	// An agent with a terminal of its own gets no more than a page in the browser of the person.
	if err := requireTerminal(); err != nil {
		return err
	}
	// A closed terminal ends the page too.
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer stop()
	server, err := ui.Start(ctx, uiConfig())
	if err != nil {
		return err
	}
	defer server.Close()
	if err := server.Open("sources", ""); err != nil {
		return err
	}
	line(os.Stdout, "Beech opened in your browser.")
	<-server.Done()
	return nil
}

// uiConfig gives the page what the commands of this process show.
func uiConfig() ui.Config {
	caller := callerFrom(nil)
	return ui.Config{
		Caller: caller,
		State:  func(context.Context) (any, error) { return readState(caller) },
		Directory: func(_ context.Context, directory string, role *string) (any, error) {
			asked := callerWith(role, nil)
			asked.Dir, asked.DirErr = directory, nil
			return shownAll(catalog.Resolve(asked)), nil
		},
	}
}

// uiState is what the page reads at once. No part of it has a secret.
type uiState struct {
	// Sources have their packages, and what waits for an approval.
	Sources  []shownSource           `json:"sources"`
	Rules    []config.Rule           `json:"rules"`
	Roles    map[string]config.Role  `json:"roles"`
	Projects []config.Project        `json:"projects"`
	Grants   map[string]config.Grant `json:"grants"`
	Programs programList             `json:"programs"`
	Servers  serverList              `json:"servers"`
	Secrets  secretList              `json:"secrets"`
	Options  optionList              `json:"options"`
	Profiles []connect.State         `json:"profiles"`
	Problems []string                `json:"problems"`
}

func readState(caller catalog.Caller) (uiState, error) {
	state := uiState{
		Sources: []shownSource{}, Rules: []config.Rule{}, Roles: map[string]config.Role{}, Projects: []config.Project{},
		Grants: map[string]config.Grant{}, Problems: []string{},
	}
	home, err := store.Open()
	if err != nil {
		return state, err
	}
	// A broken file is shown, and the last valid copy applies, as for "beech show".
	settings, err := config.Load(home.Dir())
	if err != nil {
		state.Problems = append(state.Problems, err.Error())
	}
	state.Rules = append(state.Rules, settings.Rules...)
	maps.Copy(state.Roles, settings.Roles)
	state.Projects = append(state.Projects, settings.Projects...)
	maps.Copy(state.Grants, settings.Grants)

	sources, err := home.Sources()
	if err != nil {
		return state, err
	}
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		snapshot, err := home.Snapshot(name, sources[name])
		if err != nil {
			state.Problems = append(state.Problems, err.Error())
			continue
		}
		state.Sources = append(state.Sources, shownSourceOf(name, sources[name], snapshot))
	}

	view := catalog.Resolve(caller)
	state.Programs, state.Servers = readPrograms(view), readServers(view)
	if state.Secrets, err = readSecrets(home, caller); err != nil {
		return state, err
	}
	if state.Options, err = readOptions(home); err != nil {
		return state, err
	}
	profiles := shown{Profiles: []connect.State{}}
	addProfiles(&profiles, home.Dir())
	state.Profiles = profiles.Profiles
	state.Problems = append(state.Problems, profiles.Problems...)
	return state, nil
}
