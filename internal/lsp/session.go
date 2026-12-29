package lsp

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

// What a server can be asked.
const (
	Diagnostics = "diagnostics"
	Definition  = "definition"
	References  = "references"
	Hover       = "hover"
	Symbols     = "symbols"
)

const (
	// shown is how many places or symbols one answer has, and maxText how long another one is.
	shown   = 200
	maxText = 32 << 10
	// publishLimit is the most that a call waits for the diagnostics of a file.
	publishLimit = 30 * time.Second

	// stderrShown is how much of standard error a person sees.
	stderrShown = 4 << 10

	redacted = "[redacted]"
	// minSecret keeps a short value from being taken out of each text.
	minSecret = 4
)

// Query is one question about a file.
type Query struct {
	Action string
	// Line and Column count from 1. Symbol is a name on the line, in place of the column.
	Line, Column int
	Symbol       string
	// Name asks for the symbols of the project with the name, in place of those of the file.
	Name string
}

// session is one running server.
type session struct {
	*connection
	project string
	secrets []string

	// turn is taken by the call that runs, and the rest is for it.
	turn chan struct{}
	open map[string]document
	seen map[string]stamp
	// asked means that the server had time to start its work.
	asked bool
}

type document struct {
	version int
	text    string
}

// start starts the program of the server and greets it. report gets what is for a person.
func start(
	ctx context.Context, view catalog.View, server catalog.LanguageServer, report func(error),
) (_ *session, err error) {
	if server.Lacks != "" {
		return nil, fmt.Errorf("the language server %q cannot start: %s", server.Name, server.Lacks)
	}
	home, err := store.Open()
	if err != nil {
		return nil, err
	}
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	options, lists, err := launch.OptionValues(ctx, home, settings.SecretStore, server.Package)
	if err != nil {
		return nil, err
	}
	filled, err := server.Definition.Fill(server.Folders, func(name string) (string, bool) {
		if key, ok := servers.OptionName(name); ok {
			return options[key], true
		}
		value, ok := server.Package.Env[name]
		return value, ok
	})
	if err != nil {
		return nil, fmt.Errorf("the language server %q cannot start: %w: give it with \"env\" of a rule", server.Name, err)
	}
	s := &session{project: view.Directory, turn: make(chan struct{}, 1), open: map[string]document{}}
	for _, option := range server.Package.Options {
		if option.Sensitive {
			s.secrets = append(append(s.secrets, options[option.Key]), lists[option.Key]...)
		}
	}
	s.secrets = slices.DeleteFunc(s.secrets, func(text string) bool { return len(text) < minSecret })
	slices.SortFunc(s.secrets, func(a, b string) int { return cmp.Compare(len(b), len(a)) })

	values := maps.Clone(server.Package.Env)
	if values == nil {
		values = map[string]string{}
	}
	maps.Copy(values, launch.OptionEnv(options))
	command, err := launch.PrepareServer(view, os.Environ(), launch.ServerProgram{
		Package: server.Package, Command: append([]string{filled.Program.Command}, filled.Program.Args...),
		Values: values, Env: filled.Program.Env,
	})
	about := func(text string) error { return fmt.Errorf("the language server %q: %s", server.Name, s.redact(text)) }
	if err == nil {
		for _, warning := range command.Warnings {
			report(about(warning))
		}
		command.Report = func(text string) { report(about(text)) }
		var process *launch.Process
		if process, err = command.Start(); err == nil {
			s.connection = newConnection(server.Name, filled, process)
		}
	}
	switch {
	case errors.Is(err, launch.ErrNotOnPath):
		return nil, fmt.Errorf("the language server %q needs the program %q, which is not installed or not on the PATH",
			server.Name, server.Definition.Program.Command)
	case err != nil:
		return nil, about("it cannot start: " + err.Error())
	}
	if err := s.initialize(ctx); err != nil {
		closing := s.close()
		if said := s.said(); said != "" {
			report(about(said))
		}
		return nil, errors.Join(errors.New(s.redact(err.Error())), closing)
	}
	return s, nil
}

func (s *session) redact(text string) string {
	for _, secret := range s.secrets {
		text = strings.ReplaceAll(text, secret, redacted)
	}
	return text
}

// said is the end of standard error for a person, from the start of a line. The values go before the cut, which can
// split one.
func (s *session) said() string {
	text := strings.TrimSpace(s.redact(s.process.Stderr()))
	if len(text) > stderrShown {
		_, text, _ = strings.Cut(text[len(text)-stderrShown:], "\n")
	}
	return strings.ToValidUTF8(text, "")
}

// supports reports whether the server can answer the query.
func (s *session) supports(q Query) bool {
	provider := map[string]string{
		Definition: "definitionProvider", References: "referencesProvider", Hover: "hoverProvider",
		Symbols: "documentSymbolProvider",
	}[q.Action]
	if q.Action == Symbols && q.Name != "" {
		provider = "workspaceSymbolProvider"
	}
	return provider == "" || s.can(provider)
}

// ask answers a query about a file of the project.
func (s *session) ask(ctx context.Context, file File, q Query) (string, error) {
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if !s.supports(q) {
		return "", fmt.Errorf("the language server %q does not support %s", s.name, q.Action)
	}
	var at position
	if q.Action != Diagnostics && q.Action != Symbols {
		var err error
		if at, err = file.place(q); err != nil {
			return "", err
		}
	}
	if err := s.follow(ctx, file); err != nil {
		return "", err
	}
	if q.Action != Diagnostics && (!s.asked || s.busy()) {
		if _, err := s.quiet(ctx, s.requestLimit(), nil); err != nil {
			return "", err
		}
	}
	s.asked = true
	text, err := s.answered(ctx, file, q, at)
	if err != nil {
		return "", errors.New(s.redact(err.Error()))
	}
	if s.busy() {
		text += "\nThe server still reads the project, so this can be incomplete: ask again later."
	}
	return s.redact(text), nil
}

// follow tells the server what changed in the project, and opens the file.
func (s *session) follow(ctx context.Context, file File) error {
	now, err := watched(ctx, s.project)
	if err != nil {
		return err
	}
	changed := changes(s.seen, now)
	if len(changed) > 0 {
		if err := s.tell(ctx, "workspace/didChangeWatchedFiles", map[string]any{"changes": changed}); err != nil {
			return err
		}
	}
	s.seen = now
	// Some servers check a file again only when it gets a text, also when a file that it needs has changed. Without a
	// list of files, nobody knows that.
	again := now == nil || slices.ContainsFunc(changed, func(c change) bool { return c.URI != uriOf(file.Path) })
	for _, path := range slices.Sorted(maps.Keys(s.open)) {
		if path == file.Path {
			continue
		}
		next, err := Open(s.project, path)
		if err != nil || next.Path != path {
			// The file is gone, so its old text must not count any more.
			delete(s.open, path)
			s.lock.Lock()
			delete(s.published, path)
			s.lock.Unlock()
			if err := s.tell(ctx, "textDocument/didClose", map[string]any{"textDocument": map[string]string{"uri": uriOf(path)}}); err != nil {
				return err
			}
			continue
		}
		if err := s.give(ctx, next, false); err != nil {
			return err
		}
	}
	return s.give(ctx, file, again)
}

// tell sends a notification after which the server has something to do.
func (s *session) tell(ctx context.Context, method string, params any) error {
	s.lock.Lock()
	s.happened()
	s.lock.Unlock()
	if err := s.notify(ctx, method, params); err != nil {
		return cmp.Or(ctx.Err(), s.ended(err))
	}
	return nil
}

// give opens the file, or tells the server its new text. With again, it also gets a text that it has.
func (s *session) give(ctx context.Context, file File, again bool) error {
	before, open := s.open[file.Path]
	if open && before.text == file.Text && !again {
		return nil
	}
	next := document{before.version + 1, file.Text}
	s.open[file.Path] = next
	// The diagnostics of the old text do not count.
	s.lock.Lock()
	s.published[file.Path] = notes{version: next.version}
	s.lock.Unlock()
	uri := uriOf(file.Path)
	if !open {
		return s.tell(ctx, "textDocument/didOpen", map[string]any{"textDocument": map[string]any{
			"uri": uri, "languageId": s.definition.Languages[Extension(file.Path, s.definition.Languages)],
			"version": next.version, "text": file.Text,
		}})
	}
	if err := s.tell(ctx, "textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": next.version},
		"contentChanges": []map[string]string{{"text": file.Text}},
	}); err != nil {
		return err
	}
	// The text is from the disk, and some servers check only what is saved.
	return s.tell(ctx, "textDocument/didSave", map[string]any{"textDocument": map[string]string{"uri": uri}})
}

// Extension is the longest of the extensions that the path ends with, or empty.
func Extension(path string, languages map[string]string) string {
	found := ""
	for extension := range languages {
		if strings.HasSuffix(path, extension) && len(extension) > len(found) {
			found = extension
		}
	}
	return found
}

func (s *session) answered(ctx context.Context, file File, q Query, at position) (string, error) {
	document := map[string]string{"uri": uriOf(file.Path)}
	params := map[string]any{"textDocument": document, "position": at}
	request := func(method string, params, result any) error {
		return s.call(ctx, s.requestLimit(), method, params, result)
	}
	switch q.Action {
	case Diagnostics:
		return s.diagnostics(ctx, file, document)
	case Hover:
		var result struct {
			Contents jsontext.Value `json:"contents"`
		}
		if err := request("textDocument/hover", params, &result); err != nil {
			return "", err
		}
		return s.cut(cmp.Or(strings.TrimSpace(marked(result.Contents)), "The server knows nothing about this place.")), nil
	case Symbols:
		var found []symbol
		if q.Name != "" {
			if err := request("workspace/symbol", map[string]string{"query": q.Name}, &found); err != nil {
				return "", err
			}
		} else if err := request("textDocument/documentSymbol", map[string]any{"textDocument": document}, &found); err != nil {
			return "", err
		}
		return s.symbols(file, found), nil
	}
	method := "textDocument/definition"
	if q.Action == References {
		method = "textDocument/references"
		params["context"] = map[string]bool{"includeDeclaration": true}
	}
	raw := jsontext.Value("null") // reason: an answer can have no result
	if err := request(method, params, &raw); err != nil {
		return "", err
	}
	var places []location
	if raw.Kind() == '{' {
		raw = slices.Concat(jsontext.Value("["), raw, jsontext.Value("]"))
	}
	if err := json.Unmarshal(raw, &places, lenient); err != nil {
		return "", fmt.Errorf("the language server %q gave places that cannot be read: %w", s.name, err)
	}
	return s.places(places), nil
}

// diagnostics takes those that the server sends on its own and those that it gives when asked. Some do only one.
func (s *session) diagnostics(ctx context.Context, file File, document map[string]string) (string, error) {
	var found []diagnostic
	pulls := s.can("diagnosticProvider")
	if pulls {
		var report struct {
			Items []diagnostic `json:"items"`
		}
		if err := s.call(ctx, s.requestLimit(), "textDocument/diagnostic",
			map[string]any{"textDocument": document}, &report); err != nil {
			return "", err
		}
		found = report.Items
	}
	limit := min(s.requestLimit(), publishLimit)
	complete, err := s.quiet(ctx, limit, func() bool { return pulls || s.published[file.Path].items != nil })
	if err != nil {
		return "", err
	}
	s.lock.Lock()
	found = append(found, s.published[file.Path].items...)
	s.lock.Unlock()
	if len(found) == 0 && !complete {
		return fmt.Sprintf("The server sent no diagnostics for %s within %s. It can still work on it.", file.Name, limit), nil
	}
	slices.SortStableFunc(found, func(a, b diagnostic) int { return comparePlaces(a.Range.Start, b.Range.Start) })
	var lines []string
	for _, d := range found {
		// Without a severity, the client decides, and an error is what nobody overlooks.
		text := fmt.Sprintf("%s: %s: %s", placeText(file.Name, d.Range.Start), named(severities, d.Severity, "error"),
			strings.TrimSpace(d.Message))
		if of := strings.TrimSpace(d.Source + " " + codeText(d.Code)); of != "" {
			text += " (" + of + ")"
		}
		if !slices.Contains(lines, text) {
			lines = append(lines, text)
		}
	}
	if len(lines) == 0 {
		return "No problems in " + file.Name + ".", nil
	}
	return s.list(lines), nil
}
