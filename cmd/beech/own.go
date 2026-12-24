package main

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

// declaration has the keys of an entry in a .mcp.json that the flags of "server add" can give.
type declaration struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

var errAddForm = errors.New("server add takes a name, and then --url <url> with optional --header, " +
	"or \"--\" with a command and optional --env before it, or --json <declaration>\n" + usage)

// readAdd reads the name and the declaration of "server add".
func readAdd(args []string) (name string, declared jsontext.Value, err error) {
	var command []string
	if split := slices.Index(args, "--"); split >= 0 {
		args, command = args[:split], args[split+1:]
		if len(command) == 0 {
			return "", nil, errAddForm
		}
	}
	flags := flag.NewFlagSet("server add", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var headers, env []string
	address := flags.String("url", "", "")
	whole := flags.String("json", "", "")
	repeated(flags, "header", &headers)
	repeated(flags, "env", &env)
	values, err := parseWant(flags, args, 1)
	if err != nil {
		return "", nil, err
	}
	given := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })

	var next declaration
	switch {
	case given["json"] && len(given) == 1 && command == nil:
		return values[0], jsontext.Value(*whole), nil
	case given["url"] && !given["json"] && !given["env"] && command == nil:
		next.Type, next.URL = servers.HTTP, *address
		// A header name has no letter case.
		if next.Headers, err = pairs("--header", ":", headers, strings.ToLower); err != nil {
			return "", nil, err
		}
		for key, value := range next.Headers {
			next.Headers[key] = strings.TrimSpace(value)
		}
	case command != nil && !given["url"] && !given["json"] && !given["header"]:
		next.Command, next.Args = command[0], command[1:]
		if next.Env, err = pairs("--env", "=", env, nil); err != nil {
			return "", nil, err
		}
	default:
		return "", nil, errAddForm
	}
	data, err := json.Marshal(next)
	if err != nil {
		return "", nil, fmt.Errorf("encode the declaration: %w", err)
	}
	return values[0], data, nil
}

// pairs reads each "<name><separator><value>", and refuses a name that is there twice. same makes names that count
// as one equal. No values give nil, so that config.json gets no empty key.
func pairs(option, separator string, values []string, same func(string) string) (map[string]string, error) {
	var result map[string]string
	seen := map[string]bool{}
	for _, text := range values {
		name, value, found := strings.Cut(text, separator)
		if !found || name == "" {
			return nil, fmt.Errorf("%s %q is not <name>%s<value>", option, text, separator)
		}
		key := name
		if same != nil {
			key = same(name)
		}
		if seen[key] {
			return nil, fmt.Errorf("%s gives %q twice", option, name)
		}
		if result == nil {
			result = map[string]string{}
		}
		seen[key], result[name] = true, value
	}
	return result, nil
}

// addServer adds a server, or replaces the declaration of one.
func addServer(ctx context.Context, args []string) error {
	name, declared, err := readAdd(args)
	if err != nil {
		return err
	}
	if err := requireTerminal(); err != nil {
		return err
	}
	if err := declared.Canonicalize(); err != nil {
		return fmt.Errorf("the declaration is not valid JSON: %w", err)
	}
	if declared.Kind() != '{' {
		return errors.New("the declaration is not a JSON object")
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	if err := home.CheckOwnServer(name); err != nil {
		return err
	}
	definition, err := servers.ReadOwn(catalog.OwnComponent(name, declared))
	if err != nil {
		return err
	}
	view := catalog.Resolve(callerFrom(nil))
	ref := store.OwnRef(name)
	// gone are the saved tool lists of another declaration.
	var gone map[string]string
	err = apply(ctx, func(settings *config.Config) (change, error) {
		result := change{title: "server " + name + " that you added", new: servers.Shown(declared)}
		var old jsontext.Value
		if _, exists := settings.OwnServers[name]; exists {
			var err error
			if old, err = settings.Declaration(name); err != nil {
				return result, err
			}
			result.old = servers.Shown(old)
		}
		result.notes = runs(home, name, definition)
		if !bytes.Equal(old, declared) {
			gone = savedFiles(os.Stdout, home, func(other config.Ref) bool { return other.Own() && other.Name == name })
			if marks, ok := settings.Servers[ref]; ok {
				result.notes = append(result.notes, "Its approved read-only marks go, because the declaration is another one: "+
					named(marks.ReadOnly))
				delete(settings.Servers, ref)
			}
			if len(gone) > 0 {
				result.notes = append(result.notes, "Its saved tool list goes, because the declaration is another one.")
			}
		}
		values, err := valueNotes(home, view, name, definition)
		if err != nil {
			return result, err
		}
		result.notes = append(result.notes, values...)
		if !slices.ContainsFunc(settings.Rules, func(r config.Rule) bool { return slices.Contains(r.Items, ref) }) {
			result.notes = append(result.notes, "No rule names it, so no agent gets it. To turn it on: "+
				"beech rule set <rule> (--dir <path> | --global) --item "+ref)
		}
		if settings.OwnServers == nil {
			settings.OwnServers = map[string]jsontext.Value{}
		}
		settings.OwnServers[name] = declared
		return result, nil
	}, func(*config.Config) error { return home.ReserveName(ctx, name) })
	if err != nil {
		return err
	}
	if err := upstream.RemoveFiles(gone); err != nil {
		return fmt.Errorf("the server is changed, but its saved tool list is not removed: %w", err)
	}
	return nil
}

// runs says what a declaration starts or contacts.
func runs(home store.Store, name string, definition servers.Definition) []string {
	var lines []string
	if definition.Transport == servers.Stdio {
		words := []string{catalog.ShellWord(definition.Command)}
		for _, argument := range definition.Args {
			words = append(words, catalog.ShellWord(argument))
		}
		folder := definition.Dir
		if folder == "" {
			folder = home.ServerDir(name)
		}
		lines = append(lines, "It starts: "+strings.Join(words, " "), "  in: "+folder)
	} else {
		lines = append(lines, "It contacts: "+definition.Origin())
		if definition.HeadersHelper != "" {
			lines = append(lines, "  and its headersHelper runs: "+definition.HeadersHelper)
		}
	}
	if definition.Transport == servers.SSE {
		lines = append(lines, "SSE is not supported yet, so Beech does not offer it.")
	}
	if len(definition.Unread) > 0 {
		lines = append(lines, "Beech does not read these keys: "+strings.Join(definition.Unread, ", "))
	}
	return lines
}

// valueNotes says which stored values the declaration gets, and which are missing here.
func valueNotes(home store.Store, view catalog.View, name string, definition servers.Definition) ([]string, error) {
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		return nil, err
	}
	server := catalog.Server{Name: name, Declared: name, Definition: definition}
	server.Env, _ = view.ServerValues(server)
	var stored []string
	var lines []string
	for _, entry := range entries {
		switch {
		case !entry.Own() || entry.Server != name || entry.Origin != definition.Origin():
		case !entry.Login:
			stored = append(stored, entry.Variable)
		case definition.Transport == servers.HTTP && !definition.DeclaresAuthorization():
			lines = append(lines, "It gets the stored login of "+entry.Service)
		}
	}
	if len(stored) > 0 {
		slices.Sort(stored)
		lines = append(lines, "It gets the stored values of: "+strings.Join(stored, ", "))
	}
	if missing := upstream.Missing(server, entries); len(missing) > 0 {
		lines = append(lines, upstream.MissingError(server, missing).Error())
	}
	return lines, nil
}

// removeServer takes a server that a person added out of everything. Its name stays reserved.
func removeServer(ctx context.Context, name string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	settings, before, err := config.Read(home.Dir())
	if err != nil {
		return err
	}
	_, declared := settings.OwnServers[name]
	if !declared {
		if err := notRemovable(settings, name); err != nil {
			return err
		}
	}
	ref := store.OwnRef(name)
	fits := func(other config.Ref) bool { return other.Own() && other.Name == name }
	mentions := settings.Mentions(fits)
	approved := approvedServers(settings, fits)
	lists := savedFiles(os.Stdout, home, fits)
	data, err := home.ServerData(name)
	if err != nil {
		line(os.Stdout, "problem: %v", err)
	}
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		line(os.Stdout, "problem: its stored values cannot be listed, and they stay: %v", err)
	}
	values := slices.DeleteFunc(entries, func(e secrets.Entry) bool { return !e.Own() || e.Server != name })
	if !declared && len(mentions)+len(approved)+len(lists)+len(data)+len(values) == 0 {
		return fmt.Errorf("no server that you added has the name %q: \"beech server list\" shows the servers", name)
	}

	line(os.Stdout, "Server %s that you added", name)
	if declared {
		line(os.Stdout, "  its declaration in config.json")
	}
	for _, mention := range mentions {
		line(os.Stdout, "  %s loses %s", mention.Where(), strings.Join(mention.Refs, ", "))
	}
	printApproved(os.Stdout, approved)
	printData(os.Stdout, data)
	printValues(os.Stdout, values)
	printLists(os.Stdout, lists)
	line(os.Stdout, "The name stays reserved, so no other server gets it.")
	if err := confirm(ctx, "Type yes to remove the server, its data and its stored values: "); err != nil {
		return err
	}
	if declared || len(mentions)+len(approved) > 0 {
		next := settings.Without(fits)
		next.OwnServers = maps.Clone(next.OwnServers)
		delete(next.OwnServers, name)
		if err := config.Write(ctx, home, before, next); err != nil {
			return err
		}
	}
	var removal error
	if len(data) > 0 {
		removal = home.RemoveServerData(ctx, name)
	}
	if err := upstream.RemoveFiles(lists); err != nil {
		return fmt.Errorf("%s is changed, but the saved tool list is not removed: %w", ref, err)
	}
	if removal != nil {
		return fmt.Errorf("%s is changed, but its data is not removed: %w", ref, removal)
	}
	if err := removeValues(ctx, home, values); err != nil {
		return fmt.Errorf("%s is removed, but its stored values are not: %w", ref, err)
	}
	line(os.Stdout, "Removed %s.", ref)
	return nil
}

// notRemovable refuses a server of a package, and another spelling of a name, which some file systems would take for
// the same data folder.
func notRemovable(settings config.Config, name string) error {
	if server, err := catalog.Resolve(callerFrom(nil)).Server(name, true); err == nil && !server.Own() {
		return fmt.Errorf("%q is a server of %s, not one that you added. To turn it off, give it to a rule with --off: "+
			"beech rule set <rule> (--dir <path> | --global) --off %s",
			name, server.PackageName(), catalog.ShellWord(server.Ref()))
	}
	for other := range settings.OwnServers {
		if strings.EqualFold(other, name) {
			return fmt.Errorf("%q is written %s", name, other)
		}
	}
	return store.CheckOwnName(name)
}
