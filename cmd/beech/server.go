package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

// shownDescription is how much of the description of a tool a person sees in a list.
const shownDescription = 200

func runServer(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	// Its words after "--" belong to the server, so it reads them itself.
	if args[0] == "add" {
		return addServer(ctx, args[1:])
	}
	flags := flag.NewFlagSet("server "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var asJSON bool
	var role *string
	var options loginOptions
	want := 1
	switch args[0] {
	case "list":
		flags.BoolVar(&asJSON, "json", false, "")
		want = 0
	case "check":
		flags.Func("role", "", func(value string) error {
			role = &value
			return nil
		})
	case "login":
		flags.BoolVar(&options.noBrowser, "no-browser", false, "")
		flags.StringVar(&options.clientID, "client-id", "", "")
		flags.BoolVar(&options.askSecret, "client-secret", false, "")
		repeated(flags, "scope", &options.scopes)
	case "approve", "remove", "logout":
	default:
		return errors.New("unknown command\n" + usage)
	}
	values, err := parseWant(flags, args[1:], want)
	if err != nil {
		return err
	}
	// A closed terminal sends SIGHUP, and a server in its own process group does not get it.
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer stop()
	switch args[0] {
	case "list":
		return listServers(os.Stdout, asJSON)
	case "check":
		return checkServer(ctx, values[0], role)
	case "remove":
		return removeServer(ctx, values[0])
	case "login":
		return loginServer(ctx, values[0], options)
	case "logout":
		return logoutServer(ctx, values[0])
	}
	return approveServer(ctx, values[0])
}

// storedEntries reads which values are stored. It needs no key.
func storedEntries(home string) ([]secrets.Entry, error) {
	if home == "" {
		return nil, nil
	}
	opened, err := store.Open()
	if err != nil {
		return nil, err
	}
	return secrets.Open(opened, "").Entries()
}

type listedServer struct {
	Name      string `json:"name"`
	Package   string `json:"package"`
	Server    string `json:"server"`
	Transport string `json:"transport,omitempty"`
	// Problem says why the server cannot be used at all.
	Problem string   `json:"problem,omitempty"`
	Missing []string `json:"missing"`
	// Tools and Saved are of the saved list. Saved is not set without one.
	Tools int       `json:"tools"`
	Saved time.Time `json:"saved,omitzero"`
	// Waiting are the tools that mark themselves as read-only, and that no person approved.
	Waiting []string     `json:"waiting_marks"`
	Login   *serverLogin `json:"login,omitempty"`
}

type serverLogin struct {
	Service string    `json:"service"`
	Set     time.Time `json:"set"`
	// Used means that the server still gets the login.
	Used bool `json:"used"`
}

// loginOf is the stored login of a server, the one of its origin if there is one.
func loginOf(entries []secrets.Entry, server catalog.Server) *serverLogin {
	var found *serverLogin
	for _, entry := range loginsOf(entries, server) {
		used := entry.Origin == server.Definition.Origin() && server.Definition.Transport == servers.HTTP &&
			!server.Definition.DeclaresAuthorization()
		if found == nil || used {
			found = &serverLogin{Service: entry.Service, Set: entry.Set.Truncate(time.Second), Used: used}
		}
	}
	return found
}

type serverList struct {
	Servers  []listedServer `json:"servers"`
	Problems []string       `json:"problems"`
}

// listServers contacts nothing.
func listServers(out io.Writer, asJSON bool) error {
	view := catalog.Resolve(callerFrom(nil))
	list := serverList{Servers: []listedServer{}, Problems: append([]string{}, view.Problems...)}
	problem := func(err error) {
		if err != nil {
			list.Problems = append(list.Problems, err.Error())
		}
	}
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	entries, err := storedEntries(view.Home)
	problem(err)
	for _, server := range view.Servers {
		listed := listedServer{
			Name: server.Name, Package: server.PackageName(), Server: server.Declared,
			Transport: server.Definition.Transport, Problem: server.Broken,
			Missing: append([]string{}, upstream.Missing(server, entries)...), Waiting: []string{},
			Login: loginOf(entries, server),
		}
		if server.Definition.Transport == servers.SSE {
			listed.Problem = "SSE is not supported yet"
		}
		saved, found, err := upstream.Saved(view.Home, server)
		problem(err)
		if found {
			listed.Tools, listed.Saved = len(saved.Tools), saved.Time
			_, waiting, _ := upstream.Marks(saved.Tools, settings.Approved(server.Ref(), server.Source))
			listed.Waiting = append(listed.Waiting, waiting...)
		}
		list.Servers = append(list.Servers, listed)
	}
	if asJSON {
		return printJSON(out, list)
	}
	printServers(out, list)
	return nil
}

func printServers(out io.Writer, list serverList) {
	for _, problem := range list.Problems {
		line(out, "problem: %s", problem)
	}
	if len(list.Servers) == 0 {
		line(out, "No installed package has an MCP server, and you added none.")
	}
	for _, server := range list.Servers {
		transport := ""
		if server.Transport != "" {
			transport = ", " + server.Transport
		}
		line(out, "%s (%s%s)", server.Name, serverFrom(server.Package, server.Server), transport)
		if server.Problem != "" {
			line(out, "  problem: %s", server.Problem)
		}
		if len(server.Missing) > 0 {
			line(out, "  missing: %s", strings.Join(server.Missing, ", "))
		}
		printServerLogin(out, server.Login)
		if server.Saved.IsZero() {
			line(out, "  tools: no saved list")
		} else {
			line(out, "  tools: %d, saved %s", server.Tools, server.Saved.Format(time.RFC3339))
		}
		if len(server.Waiting) > 0 {
			line(out, "  read-only marks that wait for approval: %s. To approve them: beech server approve %s",
				strings.Join(server.Waiting, ", "), server.Name)
		}
	}
}

func printServerLogin(out io.Writer, found *serverLogin) {
	if found == nil {
		return
	}
	unused := ""
	if !found.Used {
		unused = ", not used by the server now"
	}
	line(out, "  login: at %s, made %s%s", found.Service, found.Set.Format(time.DateOnly), unused)
}

// Without a terminal, only an offered server starts, so an agent cannot get around a rule or a role.
func checkServer(ctx context.Context, name string, role *string) error {
	person := requireTerminal() == nil
	view := catalog.Resolve(callerFrom(role))
	for _, problem := range view.Problems {
		line(os.Stdout, "problem: %s", problem)
	}
	server, err := view.Server(name, person)
	if err != nil {
		return err
	}
	_, err = report(ctx, os.Stdout, view, server, person)
	return err
}

// report connects to the server, shows what it has, and ends the connection. Standard error is for a person only.
func report(
	ctx context.Context, out io.Writer, view catalog.View, server catalog.Server, person bool,
) (_ []*mcp.Tool, err error) {
	session, err := upstream.Connect(ctx, view, server)
	if err != nil {
		var failed *upstream.Error
		if person && errors.As(err, &failed) {
			printStderr(out, failed.Stderr)
		}
		return nil, err
	}
	defer func() { err = errors.Join(err, session.Close()) }()

	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	approved := settings.Approved(server.Ref(), server.Source)
	line(out, "server %s (%s)", server.Name, serverFrom(server.PackageName(), server.Declared))
	line(out, "  says that it is %s, version %s", session.Name, session.Version)
	for _, warning := range session.Warnings {
		line(out, "problem: %s", warning)
	}
	tools := session.Tools()
	line(out, "tools: %d", len(tools))
	counted, waiting, _ := upstream.Marks(tools, approved)
	for _, tool := range tools {
		mark := ""
		switch {
		case slices.Contains(counted, tool.Name):
			mark = " [read-only]"
		case slices.Contains(waiting, tool.Name):
			mark = " [marks itself read-only, not approved]"
		}
		line(out, "  %s%s: %s", tool.Name, mark, short(tool.Description, shownDescription))
	}
	// The end of the program writes more to standard error.
	err = session.Close()
	if person {
		printStderr(out, session.Stderr())
	}
	return tools, err
}

// serverFrom says in a line where a server is from. pkg is empty for one that a person added.
func serverFrom(pkg, declared string) string {
	if pkg == "" {
		return "that you added"
	}
	return pkg + ":" + declared
}

func printStderr(out io.Writer, text string) {
	if text == "" {
		return
	}
	line(out, "standard error:")
	for part := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		line(out, "  %s", part)
	}
}

func named(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// short is one line of at most that many characters.
func short(text string, width int) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) <= width {
		return string(runes)
	}
	return string(runes[:width]) + "..."
}

func approveServer(ctx context.Context, name string) error {
	// Before the server starts, so that nothing runs for a change that cannot be made.
	if err := requireTerminal(); err != nil {
		return err
	}
	view := catalog.Resolve(callerFrom(nil))
	server, err := view.Server(name, true)
	if err != nil {
		return err
	}
	tools, err := report(ctx, os.Stdout, view, server, true)
	if err != nil {
		return err
	}
	settings, err := current()
	if err != nil {
		return err
	}
	if _, waiting, lost := upstream.Marks(tools, settings.Approved(server.Ref(), server.Source)); len(waiting)+len(lost) == 0 {
		line(os.Stdout, "No read-only mark waits for approval, and no approved one is gone: nothing to change.")
		return nil
	}
	return apply(ctx, func(settings *config.Config) (change, error) {
		ref := server.Ref()
		old, exists := settings.Servers[ref]
		counted, waiting, lost := upstream.Marks(tools, settings.Approved(ref, server.Source))
		result := change{title: "read-only marks of " + ref}
		if exists {
			result.old = old
		}
		result.notes = []string{fmt.Sprintf("New read-only marks: %s. Lost ones: %s.", named(waiting), named(lost))}
		next := config.Server{
			Source: server.Source, ReadOnly: slices.Compact(slices.Sorted(slices.Values(append(counted, waiting...)))),
		}
		if len(next.ReadOnly) == 0 {
			delete(settings.Servers, ref)
			return result, nil
		}
		if settings.Servers == nil {
			settings.Servers = map[string]config.Server{}
		}
		settings.Servers[ref], result.new = next, next
		return result, nil
	}, nil)
}
