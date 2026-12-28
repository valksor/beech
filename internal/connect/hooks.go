package connect

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/store"
)

const (
	// catalogFlag makes the second entry of SessionStart, which gives the list of skills.
	catalogFlag  = "--catalog"
	sessionStart = "SessionStart"
	// codexContextLimit is what Codex keeps of the list before it writes it to a file instead.
	codexContextLimit = 10000
)

// hookFiles are the files of the client that can hold the hook entries of a profile. The first is for new ones.
func hookFiles(profile config.Profile) []string {
	if profile.Client == config.ClientCodex {
		return []string{filepath.Join(profile.Directory, "config.toml"), filepath.Join(profile.Directory, "hooks.json")}
	}
	return []string{filepath.Join(profile.Directory, "settings.json")}
}

// hookWords are the program and the arguments that answer the events of a profile.
func hookWords(profile config.Profile) ([]string, error) {
	path, err := program()
	if err != nil {
		return nil, err
	}
	words := []string{path, "hook", profile.Client, "--profile", profile.ID()}
	if profile.Role != "" {
		words = append(words, "--role", profile.Role)
	}
	if profile.Ask {
		words = append(words, "--ask")
	}
	return words, nil
}

// hookCommand is the command of each hook entry of a profile, so that Codex asks only once for trust.
func hookCommand(profile config.Profile) (string, error) {
	words, err := hookWords(profile)
	if err != nil {
		return "", err
	}
	command := catalog.ShellLine(words)
	if _, ok := os.LookupEnv(store.HomeEnv); ok {
		home, err := store.Open()
		if err != nil {
			return "", err
		}
		command = store.HomeEnv + "=" + catalog.ShellWord(home.Dir()) + " " + command
	}
	return command, nil
}

type hookHandler struct {
	Type    string `json:"type" toml:"type"`
	Command string `json:"command" toml:"command"`
	Timeout int    `json:"timeout" toml:"timeout"`
	// Codex has this limit, and Claude Code has none.
	ContextLimit int `json:"-" toml:"additionalContextLimit,omitzero"`
}

type hookGroup struct {
	Hooks []hookHandler `json:"hooks"`
}

// wantedHooks are the handlers that the entry of a profile has for one event.
func wantedHooks(profile config.Profile, command, event string) []hookHandler {
	timeout := int(hooks.Limits(profile.Client, event).Entry.Seconds())
	result := []hookHandler{{Type: "command", Command: command, Timeout: timeout}}
	if event != sessionStart {
		return result
	}
	list := hookHandler{Type: "command", Command: command + " " + catalogFlag, Timeout: timeout}
	if profile.Client == config.ClientCodex {
		list.ContextLimit = codexContextLimit
	}
	return append(result, list)
}

// HookSetup is the hook entry that a person adds to a client.
type HookSetup struct{ File, Entry string }

// PrepareHooks builds the hook entry of a profile, in the form of the file of the client.
func PrepareHooks(profile config.Profile) (HookSetup, error) {
	if profile.Client == config.ClientOpenCode {
		plugin, err := bridgeEntry(profile)
		if err != nil {
			return HookSetup{}, err
		}
		entry, err := printed(map[string]any{"plugins": []bridgePlugin{plugin}})
		return HookSetup{File: openCodeFile(profile), Entry: entry}, err
	}
	command, err := hookCommand(profile)
	if err != nil {
		return HookSetup{}, err
	}
	setup := HookSetup{File: hookFiles(profile)[0]}
	if profile.Client == config.ClientCodex {
		setup.Entry, err = hookTables(profile, command)
		return setup, err
	}
	events := map[string][]hookGroup{}
	for _, event := range hooks.Events(profile.Client) {
		events[event] = []hookGroup{{wantedHooks(profile, command, event)}}
	}
	data, err := json.Marshal(map[string]any{"hooks": events}, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return HookSetup{}, fmt.Errorf("encode the hook entry: %w", err)
	}
	setup.Entry = string(data)
	return setup, nil
}

// hookTables writes each table with its own header, because a file can already have the tables of an event.
func hookTables(profile config.Profile, command string) (string, error) {
	var out bytes.Buffer
	for _, event := range hooks.Events(profile.Client) {
		fmt.Fprintf(&out, "[[hooks.%s]]\n", event)
		for _, handler := range wantedHooks(profile, command, event) {
			fmt.Fprintf(&out, "[[hooks.%s.hooks]]\n", event)
			if err := toml.NewEncoder(&out).Encode(handler); err != nil {
				return "", fmt.Errorf("encode the hook entry: %w", err)
			}
		}
	}
	return strings.TrimRight(out.String(), "\n"), nil
}
