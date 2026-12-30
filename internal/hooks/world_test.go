package hooks

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

type group struct {
	Matcher string           `json:"matcher,omitzero"`
	Hooks   []map[string]any `json:"hooks"`
}

// plugin is one package of the test marketplace: its files.
type plugin map[string]string

// script is a hook that a test steers: it keeps its input, counts its runs and then does what "$HOME/<name>" says.
func script(name string) string {
	return fmt.Sprintf(`input=$(cat)
printf '%%s' "$input" >"$HOME/%[1]s.input.$$"
mv "$HOME/%[1]s.input.$$" "$HOME/%[1]s.input"
echo x >>"$HOME/%[1]s.count"
if [ -f "$HOME/%[1]s" ]; then . "$HOME/%[1]s"; fi
`, name)
}

func command(name string) map[string]any {
	return map[string]any{"type": "command", "command": `sh "${CLAUDE_PLUGIN_ROOT}/h/` + name + `.sh"`}
}

// with adds members to a handler.
func with(handler map[string]any, members map[string]any) map[string]any {
	maps.Copy(handler, members)
	return handler
}

// on is a matcher group of hooks that a test steers.
func on(matcher string, names ...string) group {
	result := group{Matcher: matcher}
	for _, name := range names {
		result.Hooks = append(result.Hooks, command(name))
	}
	return result
}

// hooked is a package with the hooks. Each name that a command gives has its script.
func hooked(t *testing.T, events map[string][]group) plugin {
	t.Helper()
	declared, err := json.Marshal(map[string]any{"hooks": events})
	if err != nil {
		t.Fatal(err)
	}
	result := plugin{"hooks/hooks.json": string(declared)}
	for _, groups := range events {
		for _, g := range groups {
			for _, handler := range g.Hooks {
				text, _ := handler["command"].(string)
				if _, after, ok := strings.Cut(text, "/h/"); ok {
					name, _, _ := strings.Cut(after, ".sh")
					result["h/"+name+".sh"] = script(name)
				}
			}
		}
	}
	return result
}

// world is an installed marketplace "garden", a project directory and the client's home.
type world struct {
	t                *testing.T
	beech, home, dir string
	env              []string
}

func newWorld(t *testing.T, plugins map[string]plugin) *world {
	t.Helper()
	beech := testrepo.Isolate(t)
	// A worker with the race detector would sleep one second after its test.
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	w := &world{t: t, beech: beech, home: os.Getenv("HOME"), dir: testrepo.Dir(t)}
	files := map[string]string{}
	var entries []map[string]string
	for _, name := range slices.Sorted(maps.Keys(plugins)) {
		entries = append(entries, map[string]string{"name": name, "source": "./" + name})
		for file, content := range plugins[name] {
			files[name+"/"+file] = content
		}
	}
	market, err := json.Marshal(map[string]any{"name": "garden", "plugins": entries})
	if err != nil {
		t.Fatal(err)
	}
	files[".claude-plugin/marketplace.json"] = string(market)
	w.install(testrepo.New(t, files))
	w.env = []string{"HOME=" + w.home, "PATH=" + os.Getenv("PATH"), "CLAUDE_PROJECT_DIR=" + w.dir}
	w.rules(w.rule(slices.Sorted(maps.Keys(plugins))...))
	// No test may leave a worker behind.
	t.Cleanup(w.settle)
	return w
}

// TestMain makes the test binary act as the worker that a hook starts.
func TestMain(m *testing.M) {
	// The sandbox of Linux starts the test binary as its relay.
	sandbox.RunRelay()
	if len(os.Args) >= 3 && os.Args[1] == WorkerCommand {
		bundleLock := len(os.Args) == 4 && os.Args[3] == WorkerBundleLock
		if err := Work(context.Background(), os.Args[2], bundleLock); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// settle waits until each worker has removed its queue, which it does at its end.
func (w *world) settle() {
	w.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Millisecond) {
		queues, err := filepath.Glob(filepath.Join(w.beech, "queue", strings.Repeat("?", 32)))
		if err != nil {
			w.t.Fatal(err)
		}
		if len(queues) == 0 {
			return
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("a worker is left: %v", queues)
		}
	}
}

func (w *world) install(repo string) {
	w.t.Helper()
	home, err := store.Open()
	if err != nil {
		w.t.Fatal(err)
	}
	found, err := home.Prepare(context.Background(), repo, "")
	if err != nil {
		w.t.Fatal(err)
	}
	if err := errors.Join(home.Activate(context.Background(), found), found.Close()); err != nil {
		w.t.Fatal(err)
	}
}

func key(name string) string { return name + "@garden" }

// rule turns the packages on in the project directory.
func (w *world) rule(names ...string) config.Rule {
	result := config.Rule{Name: "beds", Directory: w.dir}
	for _, name := range names {
		result.Packages = append(result.Packages, key(name))
	}
	return result
}

// required requires hooks on PreToolUse, or on the events that are given.
func required(ref string, events ...config.HookEvent) config.Required {
	if len(events) == 0 {
		events = []config.HookEvent{{Event: "PreToolUse"}}
	}
	return config.Required{Hook: ref, Events: events}
}

func (w *world) configure(settings config.Config) {
	w.t.Helper()
	settings.Version, settings.SecretStore = 1, "file"
	if err := settings.Validate(); err != nil {
		w.t.Fatal(err)
	}
	data, err := json.Marshal(settings, json.Deterministic(true))
	if err != nil {
		w.t.Fatal(err)
	}
	testrepo.Write(w.t, w.beech, map[string]string{"config.json": string(data)})
}

func (w *world) rules(rules ...config.Rule) { w.configure(config.Config{Rules: rules}) }

// does sets what a hook does, and forgets its earlier runs.
func (w *world) does(name, snippet string) {
	w.t.Helper()
	testrepo.Write(w.t, w.home, map[string]string{name: snippet})
	for _, old := range []string{name + ".count", name + ".input"} {
		if err := os.Remove(filepath.Join(w.home, old)); err != nil && !os.IsNotExist(err) {
			w.t.Fatal(err)
		}
	}
}

func (w *world) count(name string) int {
	return strings.Count(testrepo.Read(w.t, filepath.Join(w.home, name+".count")), "x")
}

// read is a file that a hook wrote below its home.
func (w *world) read(name string) string {
	return strings.TrimSpace(testrepo.Read(w.t, filepath.Join(w.home, name)))
}

// got is the input that the last run of a hook had.
func (w *world) got(name string) map[string]any {
	w.t.Helper()
	text := testrepo.Read(w.t, filepath.Join(w.home, name+".input"))
	if text == "" {
		return nil
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		w.t.Fatalf("%s got %q: %v", name, text, err)
	}
	return result
}

// event is an event of the project with the members.
func (w *world) event(name string, members ...map[string]any) map[string]any {
	result := map[string]any{"hook_event_name": name, "session_id": "s-1", "cwd": w.dir}
	for _, more := range members {
		maps.Copy(result, more)
	}
	return result
}

func bash(line string) map[string]any {
	return map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": line}, "tool_use_id": "t-1"}
}

// reply is what "beech hook" printed.
type reply struct {
	Continue      *bool  `json:"continue"`
	StopReason    string `json:"stopReason"`
	SystemMessage string `json:"systemMessage"`
	Decision      string `json:"decision"`
	Reason        string `json:"reason"`
	Sequence      string `json:"terminalSequence"`
	Specific      struct {
		Event        string         `json:"hookEventName"`
		Permission   string         `json:"permissionDecision"`
		Why          string         `json:"permissionDecisionReason"`
		UpdatedInput map[string]any `json:"updatedInput"`
		Context      string         `json:"additionalContext"`
		Title        string         `json:"sessionTitle"`
		Decision     struct {
			Behavior     string         `json:"behavior"`
			Message      string         `json:"message"`
			UpdatedInput map[string]any `json:"updatedInput"`
		} `json:"decision"`
	} `json:"hookSpecificOutput"`
	raw string
}

// decided is the decision of the answer in any of its forms.
func (r reply) decided() string {
	switch {
	case r.Specific.Permission != "":
		return r.Specific.Permission
	case r.Specific.Decision.Behavior != "":
		return r.Specific.Decision.Behavior
	case r.Decision == "block":
		return deny
	}
	return ""
}

// why is the reason of the decision in any of its forms.
func (r reply) why() string { return r.Specific.Why + r.Specific.Decision.Message + r.Reason }

type options struct {
	client, role, dir string
	ask               bool
}

func (w *world) ask(o options, event map[string]any) reply {
	w.t.Helper()
	input, err := json.Marshal(event, json.Deterministic(true))
	if err != nil {
		w.t.Fatal(err)
	}
	if o.client == "" {
		o.client = ClaudeCode
	}
	if o.dir == "" {
		o.dir = w.dir
	}
	caller := catalog.Caller{Dir: o.dir, Role: scope.DefaultRole}
	if o.role != "" {
		caller.Role, caller.RoleGiven = o.role, true
	}
	out, err := Run(context.Background(), Request{
		Client: o.client, Ask: o.ask, Caller: caller, Env: w.env, Input: input,
		Clean: func(text string) string { return strings.ReplaceAll(text, "\x1b", "?") },
	})
	if err != nil {
		w.t.Fatal(err)
	}
	result := reply{raw: string(out)}
	if strings.HasPrefix(result.raw, "{") {
		if err := json.Unmarshal(out, &result); err != nil {
			w.t.Fatalf("%q: %v", result.raw, err)
		}
	}
	return result
}

// claude sends an event of Claude Code.
func (w *world) claude(name string, members ...map[string]any) reply {
	w.t.Helper()
	return w.ask(options{}, w.event(name, members...))
}

// says is a snippet that prints an answer of PreToolUse.
func says(decision, reason string) string {
	return fmt.Sprintf(`printf '%%s' '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":%q,`+
		`"permissionDecisionReason":%q}}'`, decision, reason)
}

// changes is a snippet that prints a changed command.
func changes(line string) string {
	return fmt.Sprintf(`printf '%%s' '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow",`+
		`"updatedInput":{"command":%q}}}'`, line)
}
