package hooks

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// stored makes a session of the project of the world, and returns its handle and folder.
func (w *world) stored(content session.Session) (handle, folder string) {
	w.t.Helper()
	home, err := store.Open()
	if err != nil {
		w.t.Fatal(err)
	}
	content.Directory = w.dir
	handle, _, folder, err = session.New(home, content)
	if err != nil {
		w.t.Fatal(err)
	}
	return handle, folder
}

// holding is a caller of the project with the handle.
func (w *world) holding(handle string) catalog.Caller {
	return catalog.Caller{Dir: w.dir, Role: scope.DefaultRole, Session: func() catalog.Session {
		return session.Read(handle, w.dir)
	}}
}

// sends is what a host sends for the event, with the members of Claude Code.
func (w *world) sends(ctx context.Context, handle, name string, members map[string]any) (HostAnswer, error) {
	w.t.Helper()
	encoded := map[string]jsontext.Value{}
	for field, value := range members {
		data, err := json.Marshal(value, json.Deterministic(true))
		if err != nil {
			w.t.Fatal(err)
		}
		encoded[field] = data
	}
	return RunHost(ctx, HostEvent{
		Name: name, Directory: w.dir, Caller: w.holding(handle), Env: w.env, Members: encoded,
		Clean: func(text string) string { return strings.ReplaceAll(text, "\x1b", "?") },
	})
}

// host is sends for a call that must work.
func (w *world) host(handle, name string, members map[string]any) HostAnswer {
	w.t.Helper()
	answer, err := w.sends(context.Background(), handle, name, members)
	if err != nil {
		w.t.Fatal(err)
	}
	return answer
}

// client runs "beech hook" with the handle, and gives its answer.
func (w *world) client(ctx context.Context, handle, name string, members map[string]any) (reply, error) {
	w.t.Helper()
	input, err := json.Marshal(w.event(name, members), json.Deterministic(true))
	if err != nil {
		w.t.Fatal(err)
	}
	out, err := Run(ctx, Request{
		Client: ClaudeCode, Caller: w.holding(handle), Env: w.env, Input: input,
		Clean: func(text string) string { return text },
	})
	result := reply{raw: string(out)}
	if err == nil && strings.HasPrefix(result.raw, "{") {
		if err := json.Unmarshal(out, &result); err != nil {
			w.t.Fatalf("%q: %v", result.raw, err)
		}
	}
	return result, err
}

// all is one hook for each event that a host can send.
func all(t *testing.T) plugin {
	t.Helper()
	events := map[string][]group{}
	for name := range hostEvents {
		events[name] = []group{on("", strings.ToLower(name))}
	}
	return hooked(t, events)
}

// prints is a snippet with the JSON answer of a hook.
func prints(text string) string { return "printf '%s' '" + text + "'" }

func specific(event, members string) string {
	return prints(`{"hookSpecificOutput":{"hookEventName":"` + event + `",` + members + `}}`)
}

func TestEachEventOfAHost(t *testing.T) {
	w := newWorld(t, map[string]plugin{"beds": all(t)})
	handle, _ := w.stored(session.Session{Person: true, ID: "spring"})
	careless, _ := w.stored(session.Session{})
	call := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}}
	mcpCall := map[string]any{"tool_name": "mcp__soil__read", "tool_input": map[string]any{}}
	block := prints(`{"decision":"block","reason":"no"}`)
	stop := prints(`{"continue":false,"stopReason":"enough"}`)
	for name, test := range map[string]struct {
		event, does, handle string
		members             map[string]any
		want                HostAnswer
	}{
		"allow": {event: "PreToolUse", does: says("allow", "fine"), members: call,
			want: HostAnswer{Decision: allow, Reason: "fine"}},
		"deny": {event: "PreToolUse", does: says("deny", "no"), members: call,
			want: HostAnswer{Decision: deny, Reason: "no"}},
		"no opinion": {event: "PreToolUse", members: call, want: HostAnswer{Decision: noResult}},
		"changed input": {event: "PreToolUse", does: changes("ls -a"), members: call,
			want: HostAnswer{Decision: allow, Input: jsontext.Value(`{"command":"ls -a"}`)}},
		"ask": {event: "PreToolUse", does: says("ask", "really?"), members: call, want: HostAnswer{
			Decision: ask, Reason: AskText, Input: jsontext.Value(`{"command":"ls"}`),
			Message: "Beech: PreToolUse:pretooluse.sh of beds@garden asked for a person: really?",
		}},
		"ask with no person": {event: "PreToolUse", does: says("ask", "really?"), members: call, handle: careless,
			want: HostAnswer{Decision: deny}},
		"stops the agent": {event: "PreToolUse", does: stop, members: call,
			want: HostAnswer{Decision: deny, Reason: "enough", EndTurn: true}},
		"after the call": {event: "PostToolUse", does: block, members: call,
			want: HostAnswer{Decision: noResult, Context: "no"}},
		"replaced result": {event: "PostToolUse", does: specific("PostToolUse", `"updatedToolOutput":"less"`),
			members: call, want: HostAnswer{Decision: noResult, Result: jsontext.Value(`"less"`)}},
		"replaced result of a server": {event: "PostToolUse", members: mcpCall,
			does: specific("PostToolUse", `"updatedMCPToolOutput":"less"`),
			want: HostAnswer{Decision: noResult, Result: jsontext.Value(`"less"`)}},
		"after a failure": {event: "PostToolUseFailure", does: specific("PostToolUseFailure", `"additionalContext":"dry"`),
			members: call, want: HostAnswer{Decision: noResult, Context: "dry"}},
		"permission": {event: "PermissionRequest", members: call,
			does: specific("PermissionRequest", `"decision":{"behavior":"allow"}`), want: HostAnswer{Decision: allow}},
		"no permission": {event: "PermissionRequest", members: call,
			does: specific("PermissionRequest", `"decision":{"behavior":"deny","message":"no"}`),
			want: HostAnswer{Decision: deny, Reason: "no"}},
		"prompt": {event: "UserPromptSubmit", does: block, members: map[string]any{"prompt": "dig"},
			want: HostAnswer{Decision: deny, Reason: "no"}},
		"text for a prompt": {event: "UserPromptSubmit", does: "echo dry", members: map[string]any{"prompt": "dig"},
			want: HostAnswer{Decision: noResult, Context: "dry"}},
		"start": {event: "SessionStart", does: "echo dry", members: map[string]any{"source": "startup"},
			want: HostAnswer{Decision: noResult, Context: "dry"}},
		"silent stop":   {event: "Stop", want: HostAnswer{Decision: noResult}},
		"stop":          {event: "Stop", does: block, want: HostAnswer{Decision: noResult, Reason: "no", Continue: true}},
		"stop of all":   {event: "Stop", does: stop, want: HostAnswer{Decision: noResult, EndTurn: true, Message: "enough"}},
		"subagent stop": {event: "SubagentStop", does: block, want: HostAnswer{Decision: noResult, Reason: "no", Continue: true}},
		"subagent start": {event: "SubagentStart", does: specific("SubagentStart", `"additionalContext":"dry"`),
			members: map[string]any{"agent_type": "sower"}, want: HostAnswer{Decision: noResult, Context: "dry"}},
		"compact": {event: "PreCompact", does: block, members: map[string]any{"trigger": "manual"},
			want: HostAnswer{Decision: deny, Reason: "no"}},
		"model": {event: "PostModelSwitch", does: specific("PostModelSwitch", `"additionalContext":"dry"`),
			members: map[string]any{"from_model": "a", "to_model": "b"},
			want:    HostAnswer{Decision: noResult, Context: "dry"}},
		"denied": {event: "PermissionDenied", does: block, members: call, want: HostAnswer{Decision: noResult}},
		"new task": {event: "TaskCreated", does: block, members: map[string]any{"task_id": "1", "task_subject": "dig"},
			want: HostAnswer{Decision: deny, Reason: "no"}},
		"done task": {event: "TaskCompleted", does: "echo no >&2; exit 2", members: map[string]any{"task_id": "1"},
			want: HostAnswer{Decision: deny, Reason: "no"}},
		"interrupt": {event: "Interrupt", does: block, members: map[string]any{"source": "user"},
			want: HostAnswer{Decision: noResult}},
		"other model": {event: "PreModelSwitch", members: map[string]any{"from_model": "a", "to_model": "b"},
			does: specific("PreModelSwitch", `"permissionDecision":"deny","permissionDecisionReason":"no"`),
			want: HostAnswer{Decision: deny, Reason: "no"}},
		"notification": {event: "Notification", does: block, members: map[string]any{"message": "m"},
			want: HostAnswer{Decision: noResult}},
		"end":       {event: "SessionEnd", members: map[string]any{"reason": "other"}, want: HostAnswer{Decision: noResult}},
		"folder":    {event: "CwdChanged", members: map[string]any{"old_cwd": "/a"}, want: HostAnswer{Decision: noResult}},
		"new place": {event: "DirectoryAdded", members: map[string]any{"directory": "/a"}, want: HostAnswer{Decision: noResult}},
	} {
		t.Run(name, func(t *testing.T) {
			hook := strings.ToLower(test.event)
			w.t = t
			w.does(hook, test.does)
			used := handle
			if test.handle != "" {
				used = test.handle
			}
			got := w.host(used, test.event, test.members)
			if test.handle != "" {
				got.Reason, got.Message = "", ""
			}
			want := test.want
			if got.Decision != want.Decision || got.Reason != want.Reason || got.Message != want.Message ||
				got.Context != want.Context || got.EndTurn != want.EndTurn || got.Continue != want.Continue ||
				string(got.Input) != string(want.Input) || string(got.Result) != string(want.Result) {
				t.Errorf("got %+v\nwant %+v", got, want)
			}
			if w.count(hook) != 1 || len(got.Hooks) != 1 || got.Hooks[0].Package != "beds@garden" ||
				got.Hooks[0].Revision == "" {
				t.Errorf("runs %d, list %+v", w.count(hook), got.Hooks)
			}
			input := w.got(hook)
			for field := range test.members {
				if _, ok := input[field]; !ok {
					t.Errorf("the hook did not get %q: %v", field, slices.Sorted(maps.Keys(input)))
				}
			}
			if id := input["session_id"]; used == handle && id != "spring" {
				t.Errorf("session_id: %v", id)
			}
			if _, ok := input["session_id"]; used == careless && ok {
				t.Errorf("an invented ID: %v", input["session_id"])
			}
		})
	}
}

func TestListOfHooksThatRan(t *testing.T) {
	w := newWorld(t, map[string]plugin{"beds": hooked(t, map[string][]group{
		"PreToolUse": {on("Bash", "guard", "broken")},
	})})
	handle, _ := w.stored(session.Session{})
	w.does("guard", says("deny", "no"))
	w.does("broken", "exit 1")
	got := w.host(handle, "PreToolUse", bash("ls"))
	var found []string
	for _, ran := range got.Hooks {
		found = append(found, fmt.Sprintf("%s %s %t", ran.Hook, ran.Result, ran.Decided))
	}
	want := []string{"PreToolUse:guard.sh deny true", "PreToolUse:broken.sh failed false"}
	if !slices.Equal(found, want) {
		t.Errorf("%q", found)
	}
	// The calls of Beech's own tools are run by "beech mcp".
	w.does("guard", says("deny", "no"))
	own := w.host(handle, "PreToolUse", map[string]any{
		"tool_name": "mcp__beech__search", "tool_input": map[string]any{}, "tool_use_id": "t-2",
	})
	if own.Decision != noResult || len(own.Hooks) != 0 || w.count("guard") != 0 {
		t.Errorf("%+v", own)
	}
}

func TestStrictFailureOfAHook(t *testing.T) {
	w := newWorld(t, map[string]plugin{"beds": hooked(t, map[string][]group{"PreToolUse": {on("Bash", "guard")}})})
	easy, _ := w.stored(session.Session{})
	strict, _ := w.stored(session.Session{HookFailure: session.DenyFailures})
	off, _ := w.stored(session.Session{HookFailure: session.DenyFailures, Off: []string{"beds@garden/hook/guard.sh"}})
	w.does("guard", "exit 1")
	for handle, want := range map[string]string{easy: noResult, strict: deny, off: noResult} {
		if got := w.host(handle, "PreToolUse", bash("ls")); got.Decision != want {
			t.Errorf("host: %+v, want %s", got, want)
		}
		if want == noResult {
			want = ""
		}
		got, err := w.client(context.Background(), handle, "PreToolUse", map[string]any{
			"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}, "tool_use_id": "other",
		})
		if err != nil || got.decided() != want {
			t.Errorf("entry: %v %q, want %q", err, got.raw, want)
		}
	}
	// The session has ended, and stays strict.
	w.end(strict)
	got, err := w.client(context.Background(), strict, "PreToolUse", bash("ls"))
	if err != nil || got.decided() != deny {
		t.Errorf("ended: %v %q", err, got.raw)
	}
}

func (w *world) end(handle string) {
	w.t.Helper()
	home, err := store.Open()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := session.End(context.Background(), session.Folder(home, handle)); err != nil {
		w.t.Fatal(err)
	}
}

func TestSessionIDOfTheHost(t *testing.T) {
	w := newWorld(t, map[string]plugin{"beds": hooked(t, map[string][]group{"PreToolUse": {on("Bash", "guard")}})})
	handle, folder := w.stored(session.Session{ID: "spring"})
	seen := func(handle string) any {
		w.t.Helper()
		w.does("guard", "")
		if _, err := w.client(context.Background(), handle, "PreToolUse", bash("ls")); err != nil {
			t.Fatal(err)
		}
		if w.count("guard") != 1 {
			t.Fatalf("runs: %d", w.count("guard"))
		}
		return w.got("guard")["session_id"]
	}
	if got := seen(handle); got != "spring" {
		t.Errorf("the ID of the host: %v", got)
	}
	err := session.Change(context.Background(), folder, func(s *session.Session) error { s.ID = "summer"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got := seen(handle); got != "summer" {
		t.Errorf("after a change: %v", got)
	}
	// Without an ID, that of the client stays, and a handle that does not work gives none.
	plain, _ := w.stored(session.Session{})
	if got := seen(plain); got != "s-1" {
		t.Errorf("the ID of the client: %v", got)
	}
	if got := seen("bs_unknown"); got != nil {
		t.Errorf("an unknown handle: %v", got)
	}
	w.end(handle)
	if got := seen(handle); got != nil {
		t.Errorf("an ended handle: %v", got)
	}
}

// A handle that does not work takes no guard away: a required hook still denies, and still only when it says so.
func TestRequiredHookWithAHandleThatDoesNotWork(t *testing.T) {
	w := newWorld(t, map[string]plugin{"beds": pre(t, "guard")})
	rule := w.rule("beds")
	rule.Required = []config.Required{required(key("beds") + "/hook/guard.sh")}
	w.rules(rule)
	ended, _ := w.stored(session.Session{ID: "spring"})
	w.end(ended)
	// As one that is copied into the settings of another project.
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, _, _, err := session.New(home, session.Session{Directory: testrepo.Dir(t), ID: "autumn"})
	if err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(w.event("PreToolUse", bash("ls")), json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	for name, handle := range map[string]string{
		"ended": ended, "unknown": "bs_unknown", "empty": "", "of another directory": elsewhere,
	} {
		for do, want := range map[string]string{says(deny, "frost"): deny, "": ""} {
			w.does("guard", do)
			caller := session.Bind(catalog.Caller{Dir: w.dir, Role: scope.DefaultRole}, nil, &handle)
			out, err := Run(t.Context(), Request{
				Client: ClaudeCode, Caller: caller, Env: w.env, Input: input,
				Clean: func(text string) string { return text },
			})
			if err != nil {
				t.Fatal(err)
			}
			denied := strings.Contains(string(out), `"permissionDecision":"deny"`)
			if denied != (want == deny) || w.count("guard") != 1 {
				t.Errorf("%s: denied %v after %d runs: %q", name, denied, w.count("guard"), out)
			}
		}
	}
}

func TestQueuedHookOfAHostEvent(t *testing.T) {
	later := with(command("later"), map[string]any{"async": true})
	w := newWorld(t, map[string]plugin{"beds": hooked(t, map[string][]group{"PostToolUse": {{Hooks: []map[string]any{later}}}})})
	handle, folder := w.stored(session.Session{ID: "spring"})
	got := w.host(handle, "PostToolUse", bash("ls"))
	if len(got.Hooks) != 1 || got.Hooks[0].Result != "queued" {
		t.Errorf("%+v", got.Hooks)
	}
	w.settle()
	if w.count("later") != 1 || w.got("later")["session_id"] != "spring" {
		t.Errorf("runs %d, got %v", w.count("later"), w.got("later"))
	}
	err := session.Change(context.Background(), folder, func(s *session.Session) error {
		s.Off = []string{"beds@garden/hook/later.sh"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	other := bash("ls")
	other["tool_use_id"] = "t-2"
	w.host(handle, "PostToolUse", other)
	w.settle()
	if w.count("later") != 1 {
		t.Error("a hook that is off was queued")
	}
}
