package manage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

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

// Runs says what a declaration starts or contacts.
func Runs(home store.Store, name string, definition servers.Definition) []string {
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
	if len(definition.Unread) > 0 {
		lines = append(lines, "Beech does not read these keys: "+strings.Join(definition.Unread, ", "))
	}
	return lines
}

// ValueNotes says which stored values the declaration gets, and which are missing here.
func ValueNotes(home store.Store, view catalog.View, name string, definition servers.Definition) ([]string, error) {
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

// notRemovable refuses a server of a package, and another spelling of a name, which some file systems would take for
// the same data folder.
func (m Manager) notRemovable(settings config.Config, name string) error {
	if server, err := catalog.Resolve(m.Caller).Server(name, true); err == nil && !server.Own() {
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

// CheckServer connects to the server, shows what it has, and ends the connection. Standard error is for a person only.
func CheckServer(
	ctx context.Context, out *Lines, view catalog.View, server catalog.Server, person bool,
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
	line(out, "server %s (%s)", server.Name, ServerFrom(server.PackageName(), server.Declared))
	line(out, "  says that it is %s, version %s", session.Name, session.Version)
	for _, warning := range session.Warnings {
		line(out, "problem: %s", warning)
	}
	tools := session.Tools()
	line(out, "tools: %d", len(tools))
	if session.HasContent() {
		line(out, "It also has resources or prompts.")
		// They are approved together, as the tools that mark themselves are.
		tools = append(slices.Clone(tools), &mcp.Tool{
			Name: upstream.ContentMark, Description: "what a role that may not write can then read",
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		})
	}
	counted, waiting, _ := upstream.Marks(tools, approved)
	for _, tool := range tools {
		mark := ""
		switch {
		case slices.Contains(counted, tool.Name):
			mark = " [read-only]"
		case slices.Contains(waiting, tool.Name):
			mark = " [marks itself read-only, not approved]"
		}
		line(out, "  %s%s: %s", tool.Name, mark, Short(tool.Description, shownDescription))
	}
	// The end of the program writes more to standard error.
	err = session.Close()
	if person {
		printStderr(out, session.Stderr())
	}
	return tools, err
}

// ServerFrom says in a line where a server is from. pkg is empty for one that a person added.
func ServerFrom(pkg, declared string) string {
	if pkg == "" {
		return "that you added"
	}
	return pkg + ":" + declared
}

func printStderr(out *Lines, text string) {
	if text == "" {
		return
	}
	line(out, "standard error:")
	for part := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		line(out, "  %s", part)
	}
}

func Named(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// Short is one line of at most that many characters.
func Short(text string, width int) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) <= width {
		return string(runes)
	}
	return string(runes[:width]) + "..."
}
