package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/server"
	sessions "github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

type shown struct {
	Directory     string      `json:"directory"`
	MainDirectory string      `json:"main_directory"`
	Role          string      `json:"role"`
	Rules         []string    `json:"rules"`
	Problems      []string    `json:"problems"`
	Offered       []shownItem `json:"offered"`
	NotOffered    []shownItem `json:"not_offered"`
	// NotRun are the components of each installed package and marketplace that Beech does not run.
	NotRun []catalog.NotRun `json:"not_run"`
	// NotChosen are the packages whose repositories were not read.
	NotChosen []shownNotChosen `json:"not_chosen"`
	// Servers are the offered MCP servers, and those that a matching rule names.
	Servers []shownServer `json:"servers"`
	// Programs are those that a person declared as read-only.
	Programs []shownProgram `json:"programs"`
	// Hooks are those of each installed package, and the required ones that are not there.
	Hooks []shownHook `json:"hooks"`
	// ProjectHooks are those that the project itself declares for Claude Code.
	ProjectHooks []shownProjectHook `json:"project_hooks"`
	// FixedPaths are the packages, and "project", that may need a mirrored home.
	FixedPaths []string `json:"fixed_paths"`
	// CanSendData are packages that keep items from agents, and whose hooks and tools can send data.
	CanSendData []string `json:"can_send_data"`
	// Sandbox are the packages whose programs run in the sandbox here.
	Sandbox []shownSandbox `json:"sandbox"`
	// Values are what the rules give the programs of packages and servers.
	Values []shownValue `json:"values"`
	// Profiles are the connected client profiles. They do not depend on the directory.
	Profiles []connect.State `json:"profiles"`
	// Catalog is what "beech host" gives for "catalog", and OpenSessions counts the sessions of hosts.
	Catalog      []server.Entry `json:"catalog"`
	OpenSessions int            `json:"open_sessions"`
}

type shownItem struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Package     string `json:"package"`
	Description string `json:"description"`
	Reason      string `json:"reason,omitempty"`
}

type shownServer struct {
	Name      string   `json:"name"`
	Package   string   `json:"package"`
	Server    string   `json:"server"`
	Transport string   `json:"transport,omitempty"`
	Missing   []string `json:"missing"`
	Reason    string   `json:"reason,omitempty"`
}

type shownProgram struct {
	Name      string   `json:"name"`
	Package   string   `json:"package"`
	Command   []string `json:"command"`
	Arguments bool     `json:"arguments"`
	Reason    string   `json:"reason,omitempty"`
}

type shownValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Rule  string `json:"rule"`
	// Package is set for the programs of a package, and Server for a server.
	Package string `json:"package,omitempty"`
	Server  string `json:"server,omitempty"`
}

// runShow needs no terminal, because it changes no configuration.
func runShow(args []string) error {
	flags := flag.NewFlagSet("show", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	role := flags.String("role", "", "")
	asJSON := flags.Bool("json", false, "")
	values, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(values) > 1 {
		return fmt.Errorf("show takes one directory, not %d\n%s", len(values), usage)
	}
	var given *string
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "role" {
			given = role
		}
	})
	// The flag asks about that role, so the environment of this shell must not make it a conflict.
	caller := callerWith(given, nil)
	if given == nil {
		caller = callerFrom(nil)
	}
	if len(values) == 1 {
		if values[0] == "" {
			return errors.New("the directory is empty")
		}
		caller.Dir, caller.DirErr = values[0], nil
	}

	out := shownAll(catalog.Resolve(caller))
	if *asJSON {
		return printJSON(os.Stdout, out)
	}
	printShown(os.Stdout, out)
	return nil
}

// shownAll is all that "beech show" says about a view.
func shownAll(view catalog.View) shown {
	out := shownFrom(view)
	out.NotChosen = notChosen(view)
	out.NotRun = view.NotRun()
	addServers(&out, view)
	addPrograms(&out, view)
	addValues(&out, view)
	addProfiles(&out, view.Home)
	addHooks(&out, view)
	addProjects(&out, view)
	addCatalog(&out, view)
	addSessions(&out, view.Home)
	addSandbox(&out, view)
	return out
}

func shownFrom(view catalog.View) shown {
	out := shown{
		Directory: view.Directory, MainDirectory: view.MainDirectory, Role: view.Role,
		Rules:    append([]string{}, view.Rules...),
		Problems: append([]string{}, slices.Concat(view.Problems, view.Notes, view.RuntimeProblems)...),
		Offered:  []shownItem{}, NotOffered: []shownItem{}, Servers: []shownServer{}, Values: []shownValue{},
		Programs: []shownProgram{}, Profiles: []connect.State{}, Hooks: []shownHook{}, CanSendData: []string{},
		Sandbox: []shownSandbox{}, ProjectHooks: []shownProjectHook{}, FixedPaths: []string{},
	}
	for _, item := range view.Items {
		entry := shownItem{item.Name, item.Info.Kind, item.PackageName(), item.Info.Description, item.Reason}
		switch {
		case item.Offered():
			out.Offered = append(out.Offered, entry)
		case item.Matched:
			out.NotOffered = append(out.NotOffered, entry)
		}
	}
	return out
}

func addServers(out *shown, view catalog.View) {
	entries, err := storedEntries(view.Home)
	if err != nil {
		out.Problems = append(out.Problems, err.Error())
	}
	for _, server := range view.Servers {
		if server.Offered() || server.Matched {
			out.Servers = append(out.Servers, shownServer{
				Name: server.Name, Package: server.PackageName(), Server: server.Declared,
				Transport: server.Definition.Transport, Missing: append([]string{}, upstream.Missing(server, entries)...), Reason: server.Reason,
			})
		}
	}
}

func addCatalog(out *shown, view catalog.View) {
	entries, problems := server.Entries(view)
	out.Catalog = entries
	for _, problem := range problems {
		if !slices.Contains(out.Problems, problem) {
			out.Problems = append(out.Problems, problem)
		}
	}
}

func addSessions(out *shown, home string) {
	if home == "" {
		return
	}
	open, err := store.Open()
	if err == nil {
		out.OpenSessions, err = sessions.Open(open)
	}
	if err != nil {
		out.Problems = append(out.Problems, err.Error())
	}
}

func addPrograms(out *shown, view catalog.View) {
	for _, p := range view.Programs {
		out.Programs = append(out.Programs, shownProgram{p.Name, p.Package, p.Command, p.Arguments, p.Reason})
	}
}

// valuedPackages are the packages whose values show: of an item or a server that a matching rule names or that is
// offered, and of an offered program.
func valuedPackages(view catalog.View) []string {
	packages := map[string]bool{}
	for _, item := range view.Items {
		if item.Offered() || item.Matched {
			packages[item.PackageName()] = true
		}
	}
	for _, server := range view.Servers {
		if (server.Offered() || server.Matched) && !server.Own() {
			packages[server.PackageName()] = true
		}
	}
	for _, program := range view.Programs {
		if program.Offered() {
			packages[program.Package] = true
		}
	}
	return slices.Sorted(maps.Keys(packages))
}

// addValues lists the values for the packages and the servers that a matching rule names or that are offered.
func addValues(out *shown, view catalog.View) {
	add := func(env, from map[string]string, of shownValue) {
		for _, name := range slices.Sorted(maps.Keys(env)) {
			of.Name, of.Value, of.Rule = name, env[name], from[name]
			out.Values = append(out.Values, of)
		}
	}
	for _, key := range valuedPackages(view) {
		env, from := view.PackageValues(key)
		add(env, from, shownValue{Package: key})
	}
	for _, server := range view.Servers {
		if server.Offered() || server.Matched {
			add(server.Env, server.EnvFrom, shownValue{Server: server.Name})
		}
	}
}

func addProfiles(out *shown, home string) {
	if home == "" {
		return
	}
	// reason: the view has already reported a broken file, and the same copy applies here
	settings, _ := config.Load(home)
	for _, profile := range settings.Profiles {
		state, err := connect.InspectIn(home, profile, out.Directory)
		if err != nil {
			out.Problems = append(out.Problems, err.Error())
		}
		out.Profiles = append(out.Profiles, state)
	}
}

func printShownServers(out io.Writer, servers []shownServer) {
	line(out, "servers:")
	for _, server := range servers {
		text := fmt.Sprintf("  %s (%s", server.Name, serverFrom(server.Package, server.Server))
		if server.Transport != "" {
			text += ", " + server.Transport
		}
		text += ")"
		if len(server.Missing) > 0 {
			text += ", missing " + strings.Join(server.Missing, ", ")
		}
		if server.Reason != "" {
			text += ", not offered: " + server.Reason
		}
		line(out, "%s", text)
	}
}

func printShownPrograms(out io.Writer, programs []shownProgram) {
	if len(programs) > 0 {
		line(out, "programs:")
	}
	for _, p := range programs {
		text := fmt.Sprintf("  %s (%s): %s", p.Name, p.Package, commandText(p.Command, p.Arguments))
		if p.Reason != "" {
			text += ", not offered: " + p.Reason
		}
		line(out, "%s", text)
	}
}

func printShown(out io.Writer, view shown) {
	line(out, "directory: %s", view.Directory)
	if view.MainDirectory != "" {
		line(out, "main checkout: %s", view.MainDirectory)
	}
	line(out, "role: %s", view.Role)
	rules := strings.Join(view.Rules, ", ")
	if rules == "" {
		rules = "none"
	}
	line(out, "matching rules: %s", rules)
	for _, problem := range view.Problems {
		line(out, "problem: %s", problem)
	}
	line(out, "offered:")
	for _, item := range view.Offered {
		line(out, "  %s %s (%s): %s", item.Kind, item.Name, item.Package, item.Description)
	}
	line(out, "not offered:")
	for _, item := range view.NotOffered {
		line(out, "  %s %s (%s): %s", item.Kind, item.Name, item.Package, item.Reason)
	}
	printShownNotChosen(out, view.NotChosen)
	printShownServers(out, view.Servers)
	printShownPrograms(out, view.Programs)
	printShownHooks(out, view)
	printShownProjectHooks(out, view.ProjectHooks)
	printShownFixedPaths(out, view.FixedPaths)
	if view.OpenSessions > 0 {
		line(out, "open sessions of hosts: %d", view.OpenSessions)
	}
	printShownSandbox(out, view.Sandbox)
	if len(view.Values) > 0 {
		line(out, "values from rules:")
	}
	for _, value := range view.Values {
		target := "the programs of " + value.Package
		if value.Server != "" {
			target = "the server " + value.Server
		}
		line(out, "  %s=%s for %s, from the rule %s", value.Name, value.Value, target, value.Rule)
	}
	line(out, "profiles:")
	for _, profile := range view.Profiles {
		status := profile.Status
		if profile.Detail != "" {
			status += ": " + profile.Detail
		}
		line(out, "  %s %s (%s): %s", profile.Client, profile.Folder, profile.ID, status)
		line(out, "    file: %s", profile.File)
		if start := profile.LastStart; start != nil {
			line(out, "    last start: %s, %s %s", start.Time.Format(time.RFC3339), start.Client, start.Version)
		} else {
			line(out, "    last start: never seen")
		}
		printHookProfile(out, profile)
	}
}
