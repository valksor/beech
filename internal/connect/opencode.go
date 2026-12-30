package connect

import (
	"bytes"
	_ "embed"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/store"
)

// bridgeID is the name of the bridge as a plugin of OpenCode.
const bridgeID = "beech"

//go:embed opencode.js
var bridgeCode string

// BridgeFolder is the plugin folder of OpenCode that has the bridge. It is in the home folder of Beech.
func BridgeFolder(home string) string { return filepath.Join(home, "bin", "opencode") }

func bridgeFile(home string) string { return filepath.Join(BridgeFolder(home), "index.js") }

// WriteBridge writes the bridge when it differs.
func WriteBridge(home string) error {
	problem, err := bridgeProblem(home)
	if err != nil || problem == "" {
		return err
	}
	if err := os.MkdirAll(BridgeFolder(home), 0o700); err != nil {
		return fmt.Errorf("make %s: %w", BridgeFolder(home), err)
	}
	return store.WriteFile(bridgeFile(home), []byte(bridgeCode))
}

// bridgeProblem says why the file is not the bridge that Beech writes now, or nothing.
func bridgeProblem(home string) (string, error) {
	found, err := os.ReadFile(bridgeFile(home))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return `the bridge file is gone: run "beech connect opencode" again`, nil
	case err != nil:
		return "", fmt.Errorf("read %s: %w", bridgeFile(home), err)
	case string(found) != bridgeCode:
		return `the bridge file is changed: run "beech connect opencode" again`, nil
	}
	return "", nil
}

// openCodeFiles are the files of a profile of OpenCode that can have its entries. The last one counts.
func openCodeFiles(profile config.Profile) []string {
	return openCodeConfig(profile.Directory)
}

func openCodeConfig(directory string) []string {
	return []string{filepath.Join(directory, "opencode.json"), filepath.Join(directory, "opencode.jsonc")}
}

// openCodeProjectFiles follows OpenCode's two passes from the filesystem root to the working directory.
func openCodeProjectFiles(directory string) []string {
	var ancestors []string
	for dir := directory; dir != ""; dir = filepath.Dir(dir) {
		ancestors = append(ancestors, dir)
		if filepath.Dir(dir) == dir {
			break
		}
	}
	var files []string
	for _, inside := range []string{"", ".opencode"} {
		for _, dir := range slices.Backward(ancestors) {
			files = append(files, openCodeConfig(filepath.Join(dir, inside))...)
		}
	}
	return files
}

func openCodeFile(profile config.Profile) string {
	files := openCodeFiles(profile)
	for _, file := range slices.Backward(files) {
		if _, err := os.Stat(file); err == nil {
			return file
		}
	}
	return files[0]
}

// openCodeServer is the entry of Beech in OpenCode. Without "codemode": false, the agent reaches the tools of Beech
// only through code that it writes.
type openCodeServer struct {
	Type        string            `json:"type"`
	Command     []string          `json:"command"`
	Environment map[string]string `json:"environment,omitempty"`
	CodeMode    bool              `json:"codemode"`
}

func openCodeEntry(next entry) (string, error) {
	return printed(map[string]any{"mcp": map[string]any{"servers": map[string]openCodeServer{name: {
		Type: "local", Command: append([]string{next.Command}, next.Args...), Environment: next.Env,
	}}}})
}

// bridgeOptions are what the bridge gets from the entry.
type bridgeOptions struct {
	Command     []string          `json:"command"`
	Home        string            `json:"home"`
	Seconds     int               `json:"seconds"`
	Environment map[string]string `json:"environment,omitempty"`
}

type bridgePlugin struct {
	Package string        `json:"package"`
	Options bridgeOptions `json:"options"`
}

func bridgeEntry(profile config.Profile) (bridgePlugin, error) {
	words, err := hookWords(profile)
	if err != nil {
		return bridgePlugin{}, err
	}
	home, err := store.Open()
	if err != nil {
		return bridgePlugin{}, err
	}
	result := bridgePlugin{Package: BridgeFolder(home.Dir()), Options: bridgeOptions{
		Command: words, Home: home.Dir(), Seconds: int(hooks.Limits(profile.Client, "PreToolUse").Entry.Seconds()),
	}}
	if _, ok := os.LookupEnv(store.HomeEnv); ok {
		result.Options.Environment = map[string]string{store.HomeEnv: home.Dir()}
	}
	return result, nil
}

func printed(value any) (string, error) {
	data, err := json.Marshal(value, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return "", fmt.Errorf("encode the entry: %w", err)
	}
	return string(data), nil
}

// readOpenCode reads a file of OpenCode. An error has no text of the file, because it can hold secrets.
func readOpenCode(path string) (map[string]any, error) {
	return openCodeDocument(path, false)
}

func openCodeDocument(path string, strict bool) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("the file cannot be read: %w", err)
	}
	var document map[string]any
	if err := json.Unmarshal(withoutComments(data), &document, jsontext.AllowDuplicateNames(!strict),
		jsontext.AllowInvalidUTF8(!strict)); err != nil {
		if strict && errors.Is(err, jsontext.ErrDuplicateName) {
			return nil, errDuplicateMembers
		}
		return nil, errors.New("the file is not valid JSON")
	}
	return document, nil
}

// openCodeServers are the entries of all files of the profile, in the form of those of Claude Code.
func openCodeServers(profile config.Profile) (map[string]any, error) {
	result := map[string]any{}
	missing := 0
	files := openCodeFiles(profile)
	for _, file := range files {
		document, err := readOpenCode(file)
		if errors.Is(err, fs.ErrNotExist) {
			missing++
			continue
		}
		if err != nil {
			return nil, err
		}
		section, _ := document["mcp"].(map[string]any)
		servers, _ := section["servers"].(map[string]any)
		for key, value := range servers {
			server, _ := value.(map[string]any)
			words, _ := server["command"].([]any)
			if len(words) == 0 {
				delete(result, key)
				continue
			}
			result[key] = map[string]any{
				"command": words[0], "args": words[1:], "env": server["environment"],
				"enabled": server["disabled"] != true, codeMode: server["codemode"] != false,
			}
		}
	}
	if missing == len(files) {
		return nil, fs.ErrNotExist
	}
	return result, nil
}

// codeMode marks an entry of OpenCode whose tools the agent does not see.
const codeMode = "codemode"

// inspectBridge compares the plugins of the profile with the bridge. One entry has the hooks of all events.
func inspectBridge(profile config.Profile, directory string) (HookState, error) {
	state := HookState{HookFile: openCodeFile(profile), unenforced: map[string]string{}}
	want, err := bridgeEntry(profile)
	if err != nil {
		return state, err
	}
	none := func(status, detail, reason string) (HookState, error) {
		state.HookStatus, state.HookDetail = status, detail
		for _, event := range hooks.Events(profile.Client) {
			state.unenforced[event] = reason
		}
		return state, nil
	}
	var found []any
	off := false
	files := append(openCodeFiles(profile), openCodeProjectFiles(directory)...)
	for _, file := range files {
		document, err := readOpenCode(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			state.HookFile = file
			return none(Unreadable, file+": "+err.Error(), "the hook entries of the client cannot be read")
		}
		plugins, valid := document["plugins"].([]any)
		if _, present := document["plugins"]; present && !valid {
			state.HookFile = file
			return none(Unreadable, file+": plugins must be an array", "the hook entries of the client cannot be read")
		}
		for _, plugin := range plugins {
			switch entry := plugin.(type) {
			case string:
				if entry == want.Package {
					found, off = append(found, map[string]any{}), false
					state.HookFile = file
				} else if entry == bridgeID && len(found) > 0 {
					off = false
					state.HookFile = file
				}
				if pattern, ok := strings.CutPrefix(entry, "-"); ok && (pattern == "*" || pattern == bridgeID) {
					off = true
					state.HookFile = file
				}
			case map[string]any:
				if entry["package"] == want.Package {
					found, off = append(found, entry["options"]), false
					state.HookFile = file
				}
			}
		}
	}
	if len(found) == 0 {
		return none(Missing, "no plugin entry names the bridge of Beech", "no hook entry")
	}
	problem, err := bridgeProblem(want.Options.Home)
	if err != nil {
		return state, err
	}
	if problem == "" && off {
		problem = "a later entry turns the bridge off"
	}
	if problem == "" {
		// The last entry counts, and OpenCode loads the bridge once.
		differs, err := optionsDiffer(found[len(found)-1], want.Options)
		if err != nil {
			return state, err
		}
		if len(differs) > 0 {
			problem = "the entry differs in: " + listed(differs)
		}
	}
	if problem != "" {
		return none(Different, problem, problem)
	}
	state.HookStatus = Present
	return state, nil
}

// optionsDiffer names the options that are not as the profile needs them.
func optionsDiffer(found any, want bridgeOptions) ([]string, error) {
	data, err := json.Marshal(want)
	if err != nil {
		return nil, fmt.Errorf("encode the options: %w", err)
	}
	var wanted map[string]any
	if err := json.Unmarshal(data, &wanted); err != nil {
		return nil, fmt.Errorf("decode the options: %w", err)
	}
	given, _ := found.(map[string]any)
	names := map[string]string{
		"command": "the command", "home": "the home folder", "seconds": "the time limit", "environment": "the environment",
	}
	var result []string
	for option, name := range names {
		if !reflect.DeepEqual(given[option], wanted[option]) {
			result = append(result, name)
		}
	}
	return result, nil
}

// withoutComments makes JSON of a file that can have comments and a comma after the last value, as OpenCode takes it.
func withoutComments(data []byte) []byte {
	var out bytes.Buffer
	// comma is where a comma waits for the next value, or -1.
	comma := -1
	for i := 0; i < len(data); i++ {
		switch c := data[i]; {
		case c == '/' && i+1 < len(data) && data[i+1] == '/':
			for i+1 < len(data) && data[i+1] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			end := bytes.Index(data[i+2:], []byte("*/"))
			if end < 0 {
				return data
			}
			i += end + 3
		case c == '"':
			comma = -1
			start := i
			for i++; i < len(data) && data[i] != '"'; i++ {
				if data[i] == '\\' {
					i++
				}
			}
			out.Write(data[start:min(i+1, len(data))])
		case c == ',':
			comma = out.Len()
			out.WriteByte(c)
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			out.WriteByte(c)
		default:
			if (c == '}' || c == ']') && comma >= 0 {
				out.Bytes()[comma] = ' '
			}
			comma = -1
			out.WriteByte(c)
		}
	}
	return out.Bytes()
}
