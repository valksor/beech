package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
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
	// Servers are the offered MCP servers, and those that a matching rule names.
	Servers []shownServer `json:"servers"`
	// Profiles are the connected client profiles. They do not depend on the directory.
	Profiles []connect.State `json:"profiles"`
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

	view := catalog.Resolve(caller)
	out := shownFrom(view)
	addServers(&out, view)
	addProfiles(&out, view.Home)
	if *asJSON {
		return printJSON(os.Stdout, out)
	}
	printShown(os.Stdout, out)
	return nil
}

func shownFrom(view catalog.View) shown {
	out := shown{
		Directory: view.Directory, MainDirectory: view.MainDirectory, Role: view.Role,
		Rules:    append([]string{}, view.Rules...),
		Problems: append([]string{}, slices.Concat(view.Problems, view.Notes, view.RuntimeProblems)...),
		Offered:  []shownItem{}, NotOffered: []shownItem{}, Servers: []shownServer{}, Profiles: []connect.State{},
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

func addProfiles(out *shown, home string) {
	if home == "" {
		return
	}
	// reason: the view has already reported a broken file, and the same copy applies here
	settings, _ := config.Load(home)
	for _, profile := range settings.Profiles {
		state, err := connect.Inspect(home, profile)
		if err != nil {
			out.Problems = append(out.Problems, err.Error())
		}
		out.Profiles = append(out.Profiles, state)
	}
}

func printShownServers(out io.Writer, servers []shownServer) {
	line(out, "servers:")
	for _, server := range servers {
		text := fmt.Sprintf("  %s (%s:%s", server.Name, server.Package, server.Server)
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
	printShownServers(out, view.Servers)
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
	}
}
