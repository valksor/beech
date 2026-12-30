package connect

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
)

// HookState is what the files of a client say about the hook entry of a profile.
type HookState struct {
	HookFile   string `json:"hook_file"`
	HookStatus string `json:"hook_status"`
	HookDetail string `json:"hook_detail,omitempty"`
	// unenforced has the reason for each event whose hooks do not run as the profile says.
	unenforced map[string]string
}

// NotEnforced says why the hooks of the event do not run as they should in the profile, or nothing.
func (s HookState) NotEnforced(event string) string {
	if reason, ok := s.unenforced[event]; ok {
		return reason
	}
	return ""
}

// userHandler is one hook handler of a file of the client, with the matcher of its group.
type userHandler struct {
	event, matcher string
	members        map[string]any
}

// readHooks reads one file of a client. off says what turns all hooks off there. An error has no text of the file.
func readHooks(path string) (handlers []userHandler, off string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("the file cannot be read: %w", err)
	}
	var document map[string]any
	isTOML := filepath.Ext(path) == ".toml"
	if isTOML {
		err = toml.Unmarshal(data, &document)
	} else {
		err = json.Unmarshal(data, &document, jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	}
	if err != nil {
		return nil, "", errors.New("the file cannot be parsed")
	}
	switch features, _ := document["features"].(map[string]any); {
	case isTOML && (features["hooks"] == false || features["codex_hooks"] == false):
		off = "[features] turns hooks off"
	case !isTOML && document["disableAllHooks"] == true:
		off = "disableAllHooks is true"
	}
	events, ok := document["hooks"].(map[string]any)
	if !ok && document["hooks"] != nil {
		return nil, "", errors.New(`"hooks" in the file is not a table`)
	}
	for _, event := range slices.Sorted(maps.Keys(events)) {
		for _, group := range tables(events[event]) {
			matcher, _ := group["matcher"].(string)
			for _, members := range tables(group["hooks"]) {
				handlers = append(handlers, userHandler{event, matcher, members})
			}
		}
	}
	return handlers, off, nil
}

// tables are the objects of a list, which TOML and JSON give different types.
func tables(value any) []map[string]any {
	if list, ok := value.([]map[string]any); ok {
		return list
	}
	var result []map[string]any
	list, _ := value.([]any)
	for _, entry := range list {
		if table, ok := entry.(map[string]any); ok {
			result = append(result, table)
		}
	}
	return result
}

// words are those of a handler that starts this Beech program with "hook", or nil for any other one.
func (h userHandler) words(own string) []string {
	command, _ := h.members["command"].(string)
	words := pkgformat.ShellWords(command)
	if args, ok := h.members["args"].([]any); ok {
		words = []string{command}
		for _, arg := range args {
			text, _ := arg.(string)
			words = append(words, text)
		}
	}
	for i := range len(words) - 1 {
		if filepath.Base(words[i]) == filepath.Base(own) && words[i+1] == "hook" {
			return words
		}
	}
	return nil
}

// differs names what the handler does not have as the wanted one.
func (h userHandler) differs(words []string, want hookHandler, profile config.Profile, own string) []string {
	var result []string
	if h.matcher != "" && h.matcher != "*" {
		result = append(result, "the matcher")
	}
	if kind, _ := h.members["type"].(string); kind != want.Type {
		result = append(result, "the type")
	}
	if h.members["async"] == true || h.members["asyncRewake"] == true {
		result = append(result, "it is async")
	}
	if seconds(h.members["timeout"]) != want.Timeout {
		result = append(result, "the timeout")
	}
	command, _ := h.members["command"].(string)
	if _, ok := h.members["args"]; command != want.Command || ok {
		found := commandDiffers(words, profile, own)
		if len(found) == 0 {
			found = []string{"the command"}
		}
		result = append(result, found...)
	}
	return result
}

// seconds is a number of a JSON or TOML file, or 0.
func seconds(value any) int {
	switch number := value.(type) {
	case float64:
		return int(number)
	case int64:
		return int(number)
	}
	return 0
}

func commandDiffers(words []string, profile config.Profile, own string) []string {
	var result []string
	start := 0
	for start < len(words)-1 && (filepath.Base(words[start]) != filepath.Base(own) || words[start+1] != "hook") {
		start++
	}
	env := map[string]string{}
	for _, word := range words[:start] {
		name, value, ok := strings.Cut(word, "=")
		if !ok {
			return []string{"the command"}
		}
		env[name] = value
	}
	home, homeSet := os.LookupEnv(store.HomeEnv)
	if value, ok := env[store.HomeEnv]; ok != homeSet || ok && value != home {
		result = append(result, store.HomeEnv+" in the command")
	}
	if _, ok := env[scope.RoleEnv]; ok {
		result = append(result, scope.RoleEnv+" in the command")
	}
	if words[start] != own {
		result = append(result, "the program path")
	}
	rest := words[start+2:]
	if len(rest) == 0 || rest[0] != profile.Client {
		return append(result, "the client")
	}
	flags := flag.NewFlagSet("hook", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	id := flags.String("profile", "", "")
	ask := flags.Bool("ask", false, "")
	flags.Bool("catalog", false, "")
	var role *string
	flags.Func("role", "", func(value string) error {
		role = &value
		return nil
	})
	if err := flags.Parse(rest[1:]); err != nil || flags.NArg() > 0 {
		return append(result, "the arguments")
	}
	if *id != profile.ID() {
		result = append(result, "the profile ID")
	}
	if (role == nil) != (profile.Role == "") || role != nil && *role != profile.Role {
		result = append(result, "the role")
	}
	if *ask != profile.Ask {
		result = append(result, "the --ask option")
	}
	return result
}

// inspectHooks reads the files of the client and compares their hook entries with that of the profile.
func inspectHooks(profile config.Profile, directory string) (HookState, error) {
	if profile.Client == config.ClientOpenCode {
		return inspectBridge(profile, directory)
	}
	files := hookFiles(profile)
	state := HookState{HookFile: files[0], unenforced: map[string]string{}}
	own, err := program()
	if err != nil {
		return state, err
	}
	command, err := hookCommand(profile)
	if err != nil {
		return state, err
	}
	events := hooks.Events(profile.Client)
	var handlers []userHandler
	var off []string
	for _, file := range files {
		found, turnedOff, err := readHooks(file)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			state.HookStatus, state.HookDetail = Unreadable, file+": "+err.Error()
			for _, event := range events {
				state.unenforced[event] = "the hook entries of the client cannot be read"
			}
			return state, nil
		}
		handlers = append(handlers, found...)
		if turnedOff != "" {
			off = append(off, turnedOff)
		}
	}

	var absent, twice, differing []string
	entries := 0
	for _, event := range events {
		wanted := wantedHooks(profile, command, event)
		seen := make([]int, len(wanted))
		var found []string
		for _, handler := range handlers {
			words := handler.words(own)
			if handler.event != event || words == nil {
				continue
			}
			entries++
			index := 0
			if len(wanted) > 1 && slices.Contains(words, catalogFlag) {
				index = 1
			}
			seen[index]++
			// The list of skills is no hook, so only the first entry decides what is enforced.
			differs := handler.differs(words, wanted[index], profile, own)
			differing = append(differing, differs...)
			if index == 0 {
				found = append(found, differs...)
			}
		}
		switch {
		case seen[0] == 0:
			absent = append(absent, event)
			state.unenforced[event] = "no hook entry"
		case len(off) > 0:
			state.unenforced[event] = "hooks are turned off: " + off[0]
		case len(found) > 0:
			state.unenforced[event] = "the hook entry differs in: " + listed(found)
		}
		if len(wanted) > 1 && seen[0] > 0 && seen[1] == 0 {
			differing = append(differing, "the second entry of "+event+" with "+catalogFlag)
		}
		if slices.ContainsFunc(seen, func(n int) bool { return n > 1 }) {
			twice = append(twice, event)
		}
	}

	var details []string
	if len(off) > 0 {
		details = append(details, "hooks are turned off: "+listed(off))
	}
	if len(absent) > 0 {
		details = append(details, "no entry for: "+strings.Join(absent, ", "))
	}
	if len(twice) > 0 {
		details = append(details, "more than one entry for: "+strings.Join(twice, ", "))
	}
	if len(differing) > 0 {
		details = append(details, "the entry differs in: "+listed(differing))
	}
	switch {
	case entries == 0:
		state.HookStatus, state.HookDetail = Missing, "no user-level entry starts this Beech program with hook"
	case len(details) > 0:
		state.HookStatus, state.HookDetail = Different, strings.Join(details, "; ")
	default:
		state.HookStatus = Present
	}
	return state, nil
}

// listed joins the names, each one once.
func listed(names []string) string {
	sorted := slices.Sorted(slices.Values(names))
	return strings.Join(slices.Compact(sorted), ", ")
}
